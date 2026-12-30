package parser

import (
	"path"
	"regexp"
	"strings"
)

// Section is a heading-delimited slice of a Markdown document.
type Section struct {
	Heading    string
	Breadcrumb string
	Level      int
	StartLine  int
	EndLine    int
	Body       string
	Tokens     int
}

// Edge is a typed reference from one document to another ID or relative path.
type Edge struct {
	Kind   string // related, requires, supersedes, superseded_by, wikilink, mdlink, citation
	Target string
}

// Document is the normalized representation of a Markdown file in a corpus.
type Document struct {
	Path       string
	ID         string
	Title      string
	Status     string
	Type       string
	Domain     string
	Summary    string
	Aliases    []string
	Owns       []string
	Supersedes []string
	Sections   []Section
	Edges      []Edge
	Tokens     int
}

var (
	headingRe  = regexp.MustCompile(`^(#{1,4})\s+(.*?)\s*#*$`)
	wikiLinkRe = regexp.MustCompile(`\[\[([^\]|#]+)(?:#[^\]|]*)?(?:\|[^\]]+)?\]\]`)
	mdLinkRe   = regexp.MustCompile(`\[[^\]]+\]\(([^)\s]+)\)`)
	eipCiteRe  = regexp.MustCompile(`\bEIP-(\d{1,5})\b`)
	rfcCiteRe  = regexp.MustCompile(`\bRFC[\s-]+(\d{1,5})\b`)
	pepCiteRe  = regexp.MustCompile(`\bPEP[\s-]+(\d{1,5})\b`)
	rfcFileRe  = regexp.MustCompile(`^(\d{4})-`)
	eipFileRe  = regexp.MustCompile(`^eip-(\d+)$`)
	fmKeyRe    = regexp.MustCompile(`^([A-Za-z0-9_-]+)\s*:\s*(.*)$`)
	listItemRe = regexp.MustCompile(`^\s*-\s*(.*)$`)
	multiWsRe  = regexp.MustCompile(`\s+`)
)

// EstimateTokens returns a fast deterministic token estimate (~chars/4 + punctuation margin).
func EstimateTokens(s string) int {
	if len(s) == 0 {
		return 0
	}
	n := (len(s) + 3) / 4
	if n < 1 {
		return 1
	}
	return n
}

// ParseDocument parses a Markdown file's YAML frontmatter, sections, and cross-references.
func ParseDocument(relPath, content string) Document {
	relPath = strings.ReplaceAll(relPath, "\\", "/")
	content = strings.ReplaceAll(content, "\r\n", "\n")

	fm, bodyStartLine := parseFrontmatter(content)
	doc := Document{
		Path:   relPath,
		Tokens: EstimateTokens(content),
	}

	// Derive ID
	doc.ID = deriveID(relPath, fm)
	doc.Status = strings.ToLower(strings.TrimSpace(fmScalar(fm, "status")))
	doc.Type = strings.TrimSpace(fmScalar(fm, "type"))
	doc.Domain = firstNonEmpty(fmScalar(fm, "domain"), fmScalar(fm, "category"), pathDomain(relPath))
	doc.Aliases = fmList(fm, "aliases")
	doc.Owns = fmList(fm, "owns")
	doc.Supersedes = fmList(fm, "supersedes")

	// Parse heading sections
	doc.Sections = parseSections(content, relPath, bodyStartLine)

	// Derive Title
	doc.Title = firstNonEmpty(
		fmScalar(fm, "name"),
		fmScalar(fm, "title"),
		firstH1(doc.Sections),
		strings.TrimSuffix(path.Base(relPath), path.Ext(relPath)),
	)
	doc.Summary = extractSummary(doc.Sections)

	// Collect edges (deduplicated)
	edgeSeen := make(map[string]struct{})
	addEdge := func(kind, target string) {
		target = strings.TrimSpace(target)
		if target == "" || strings.EqualFold(target, doc.ID) || target == relPath {
			return
		}
		key := kind + "\x00" + target
		if _, ok := edgeSeen[key]; ok {
			return
		}
		edgeSeen[key] = struct{}{}
		doc.Edges = append(doc.Edges, Edge{Kind: kind, Target: target})
	}

	isEIP := fmScalar(fm, "eip") != "" || eipFileRe.MatchString(strings.TrimSuffix(path.Base(relPath), ".md"))
	normRef := func(raw string) string {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return ""
		}
		if isEIP && isDigits(raw) {
			return "eip-" + raw
		}
		return raw
	}

	for _, r := range fmList(fm, "related") {
		addEdge("related", normRef(r))
	}
	for _, r := range fmCommaOrList(fm, "requires") {
		addEdge("requires", normRef(r))
	}
	for _, r := range fmCommaOrList(fm, "depends_on") {
		addEdge("requires", normRef(r))
	}
	for _, r := range fmCommaOrList(fm, "superseded-by") {
		addEdge("superseded_by", normRef(r))
	}
	for _, r := range fmCommaOrList(fm, "superseded_by") {
		addEdge("superseded_by", normRef(r))
	}

	// Body links and citations
	docDir := path.Dir(relPath)
	for _, sec := range doc.Sections {
		text := sec.Heading + "\n" + sec.Body
		for _, m := range wikiLinkRe.FindAllStringSubmatch(text, -1) {
			addEdge("wikilink", strings.TrimSpace(m[1]))
		}
		for _, m := range mdLinkRe.FindAllStringSubmatch(text, -1) {
			rawURL := strings.TrimSpace(m[1])
			if strings.HasPrefix(rawURL, "http://") || strings.HasPrefix(rawURL, "https://") ||
				strings.HasPrefix(rawURL, "mailto:") || strings.HasPrefix(rawURL, "#") {
				continue
			}
			if idx := strings.IndexByte(rawURL, '#'); idx >= 0 {
				rawURL = rawURL[:idx]
			}
			if !strings.HasSuffix(strings.ToLower(rawURL), ".md") {
				continue
			}
			resolved := path.Clean(path.Join(docDir, rawURL))
			resolved = strings.TrimPrefix(resolved, "./")
			if resolved == ".." || strings.HasPrefix(resolved, "../") {
				continue
			}
			addEdge("mdlink", resolved)
		}
		for _, m := range eipCiteRe.FindAllStringSubmatch(text, -1) {
			addEdge("citation", "eip-"+m[1])
		}
		for _, m := range rfcCiteRe.FindAllStringSubmatch(text, -1) {
			num := m[1]
			for len(num) < 4 {
				num = "0" + num
			}
			addEdge("citation", "rfc-"+num)
		}
		for _, m := range pepCiteRe.FindAllStringSubmatch(text, -1) {
			addEdge("citation", "pep-"+m[1])
		}
	}

	return doc
}

type fmValue struct {
	scalar string
	list   []string
	isList bool
}

func parseFrontmatter(content string) (map[string]fmValue, int) {
	lines := strings.Split(content, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return map[string]fmValue{}, 1
	}
	endIdx := -1
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			endIdx = i
			break
		}
	}
	if endIdx < 0 {
		return map[string]fmValue{}, 1
	}

	res := make(map[string]fmValue)
	curListKey := ""
	for _, raw := range lines[1:endIdx] {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.HasPrefix(raw, " ") || strings.HasPrefix(raw, "\t") || strings.HasPrefix(trimmed, "- ") || trimmed == "-" {
			if m := listItemRe.FindStringSubmatch(raw); m != nil && curListKey != "" {
				item := stripQuotes(m[1])
				if item != "" {
					v := res[curListKey]
					v.isList = true
					v.list = append(v.list, item)
					res[curListKey] = v
				}
				continue
			}
		}
		if m := fmKeyRe.FindStringSubmatch(raw); m != nil {
			key := strings.ToLower(m[1])
			val := strings.TrimSpace(m[2])
			curListKey = ""
			if val == "" {
				res[key] = fmValue{isList: true}
				curListKey = key
			} else if val == "[]" {
				res[key] = fmValue{isList: true}
			} else if strings.HasPrefix(val, "[") && strings.HasSuffix(val, "]") {
				inner := strings.TrimSpace(val[1 : len(val)-1])
				var items []string
				if inner != "" {
					for _, part := range strings.Split(inner, ",") {
						if s := stripQuotes(part); s != "" {
							items = append(items, s)
						}
					}
				}
				res[key] = fmValue{isList: true, list: items}
			} else {
				res[key] = fmValue{scalar: stripQuotes(val)}
			}
		}
	}

	return res, endIdx + 2
}

func parseSections(content, relPath string, bodyStartLine int) []Section {
	lines := strings.Split(content, "\n")
	if bodyStartLine < 1 {
		bodyStartLine = 1
	}

	type stackItem struct {
		level int
		title string
	}
	var stack []stackItem
	var sections []Section

	inFence := false
	curHeading := "(Root)"
	curBreadcrumb := relPath
	curLevel := 0
	curStart := bodyStartLine
	var curLines []string

	flush := func(endLine int) {
		body := strings.TrimSpace(strings.Join(curLines, "\n"))
		if body != "" || curLevel > 0 {
			if endLine < curStart {
				endLine = curStart
			}
			sections = append(sections, Section{
				Heading:    curHeading,
				Breadcrumb: curBreadcrumb,
				Level:      curLevel,
				StartLine:  curStart,
				EndLine:    endLine,
				Body:       body,
				Tokens:     EstimateTokens(curHeading + "\n" + body),
			})
		}
	}

	for i := bodyStartLine - 1; i < len(lines); i++ {
		lineno := i + 1
		line := lines[i]
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			inFence = !inFence
			curLines = append(curLines, line)
			continue
		}
		if !inFence {
			if m := headingRe.FindStringSubmatch(line); m != nil {
				flush(lineno - 1)
				level := len(m[1])
				title := strings.TrimSpace(m[2])
				for len(stack) > 0 && stack[len(stack)-1].level >= level {
					stack = stack[:len(stack)-1]
				}
				stack = append(stack, stackItem{level: level, title: title})
				parts := make([]string, len(stack))
				for idx, it := range stack {
					parts[idx] = it.title
				}
				curHeading = title
				curBreadcrumb = strings.Join(parts, " > ")
				curLevel = level
				curStart = lineno
				curLines = nil
				continue
			}
		}
		curLines = append(curLines, line)
	}
	flush(len(lines))
	return sections
}

func deriveID(relPath string, fm map[string]fmValue) string {
	if id := fmScalar(fm, "id"); id != "" {
		return id
	}
	if eip := fmScalar(fm, "eip"); eip != "" {
		return "eip-" + strings.TrimSpace(eip)
	}
	if pep := fmScalar(fm, "pep"); pep != "" {
		return "pep-" + strings.TrimSpace(pep)
	}
	if adr := fmScalar(fm, "adr"); adr != "" {
		return "adr-" + strings.TrimSpace(adr)
	}
	base := strings.TrimSuffix(path.Base(relPath), path.Ext(relPath))
	if m := rfcFileRe.FindStringSubmatch(base); m != nil {
		return "rfc-" + m[1]
	}
	if eipFileRe.MatchString(strings.ToLower(base)) {
		return strings.ToLower(base)
	}
	return strings.TrimSuffix(relPath, path.Ext(relPath))
}

func extractSummary(sections []Section) string {
	// Prefer Summary / Abstract / Canonical Definition
	var ordered []Section
	for _, s := range sections {
		low := strings.ToLower(s.Heading)
		if strings.Contains(low, "canonical definition") || strings.Contains(low, "simple summary") ||
			low == "summary" || low == "abstract" {
			ordered = append(ordered, s)
		}
	}
	ordered = append(ordered, sections...)

	for _, s := range ordered {
		for _, para := range strings.Split(s.Body, "\n\n") {
			p := strings.TrimSpace(para)
			if p == "" || strings.HasPrefix(p, "|") || strings.HasPrefix(p, "```") ||
				strings.HasPrefix(p, "-") || strings.HasPrefix(p, "*") || strings.HasPrefix(p, ">") {
				continue
			}
			p = multiWsRe.ReplaceAllString(p, " ")
			if len(p) > 200 {
				p = strings.TrimSpace(p[:197]) + "..."
			}
			return p
		}
	}
	return ""
}

func firstH1(sections []Section) string {
	for _, s := range sections {
		if s.Level == 1 && s.Heading != "" {
			return s.Heading
		}
	}
	return ""
}

func pathDomain(relPath string) string {
	dir := path.Dir(relPath)
	if dir == "." || dir == "" {
		return "root"
	}
	return path.Base(dir)
}

func fmScalar(fm map[string]fmValue, key string) string {
	if v, ok := fm[key]; ok {
		return strings.TrimSpace(v.scalar)
	}
	return ""
}

func fmList(fm map[string]fmValue, key string) []string {
	v, ok := fm[key]
	if !ok {
		return nil
	}
	if v.isList {
		return append([]string(nil), v.list...)
	}
	if v.scalar != "" {
		return []string{v.scalar}
	}
	return nil
}

func fmCommaOrList(fm map[string]fmValue, key string) []string {
	v, ok := fm[key]
	if !ok {
		return nil
	}
	var out []string
	if v.isList {
		for _, it := range v.list {
			for _, part := range strings.Split(it, ",") {
				if s := stripQuotes(part); s != "" {
					out = append(out, s)
				}
			}
		}
		return out
	}
	for _, part := range strings.Split(v.scalar, ",") {
		if s := stripQuotes(part); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func stripQuotes(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		return s[1 : len(s)-1]
	}
	return s
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
