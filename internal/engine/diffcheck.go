package engine

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/tgr-wjya/strata/internal/store"
)

type ChangedDoc struct {
	DocID           string   `json:"doc_id"`
	Path            string   `json:"path"`
	Title           string   `json:"title"`
	Status          string   `json:"status"`
	StatusChange    string   `json:"status_change,omitempty"`
	ChangedSections []string `json:"changed_sections,omitempty"`
}

type ImpactedDoc struct {
	DocID     string `json:"doc_id"`
	Path      string `json:"path"`
	Title     string `json:"title"`
	Status    string `json:"status"`
	DependsOn string `json:"depends_on"`
	EdgeKind  string `json:"edge_kind"`
	Warning   string `json:"warning,omitempty"`
}

type DiffReport struct {
	BaseRef      string        `json:"base_ref"`
	ChangedDocs  []ChangedDoc  `json:"changed_docs"`
	ImpactedDocs []ImpactedDoc `json:"impacted_docs"`
}

var hunkHeaderRe = regexp.MustCompile(`^@@ -\d+(?:,\d+)? \+(\d+)(?:,(\d+))? @@`)

// DiffCheck computes hunk-aware, status-aware downstream blast radius for Markdown files changed in git.
// If baseRef is empty, it inspects working tree + staged changes against HEAD.
func DiffCheck(st *store.Store, baseRef string) (*DiffReport, error) {
	changedPaths, refLabel, err := gitChangedMarkdown(st.Root, baseRef)
	if err != nil {
		return nil, err
	}

	allDocs, err := st.AllDocs()
	if err != nil {
		return nil, err
	}
	byPath := make(map[string]store.DocRecord, len(allDocs))
	byID := make(map[string]store.DocRecord, len(allDocs))
	for _, d := range allDocs {
		byPath[strings.ToLower(d.Path)] = d
		byID[d.ID] = d
	}

	_, inAdj, err := buildAdjacency(st)
	if err != nil {
		return nil, err
	}

	changedSet := make(map[string]bool)
	changedDocs := make([]ChangedDoc, 0)
	for _, p := range changedPaths {
		if d, ok := byPath[strings.ToLower(p)]; ok {
			changedSet[d.ID] = true
			secs, statusChange := inspectFileDiff(st, d, baseRef)
			changedDocs = append(changedDocs, ChangedDoc{
				DocID:           d.ID,
				Path:            d.Path,
				Title:           d.Title,
				Status:          d.Status,
				StatusChange:    statusChange,
				ChangedSections: secs,
			})
		}
	}

	seenImpact := make(map[string]bool)
	impacted := make([]ImpactedDoc, 0)
	for _, cd := range changedDocs {
		cdAuth := ClassifyStatus(cd.Status, false)
		for _, edge := range inAdj[cd.DocID] {
			if changedSet[edge.SrcID] {
				continue
			}
			key := edge.SrcID + "\x00" + cd.DocID
			if seenImpact[key] {
				continue
			}
			seenImpact[key] = true
			depDoc, ok := byID[edge.SrcID]
			if !ok {
				continue
			}
			warn := ""
			if cdAuth.IsDeprecated && !ClassifyStatus(depDoc.Status, false).IsDeprecated {
				warn = fmt.Sprintf("active doc depends on deprecated/withdrawn %s", cd.DocID)
				if cd.StatusChange != "" {
					warn += fmt.Sprintf(" (%s)", cd.StatusChange)
				}
			}
			impacted = append(impacted, ImpactedDoc{
				DocID:     depDoc.ID,
				Path:      depDoc.Path,
				Title:     depDoc.Title,
				Status:    depDoc.Status,
				DependsOn: cd.DocID,
				EdgeKind:  edge.Kind,
				Warning:   warn,
			})
		}
	}

	sort.Slice(impacted, func(i, j int) bool {
		if impacted[i].DependsOn != impacted[j].DependsOn {
			return impacted[i].DependsOn < impacted[j].DependsOn
		}
		return impacted[i].DocID < impacted[j].DocID
	})

	return &DiffReport{
		BaseRef:      refLabel,
		ChangedDocs:  changedDocs,
		ImpactedDocs: impacted,
	}, nil
}

func inspectFileDiff(st *store.Store, doc store.DocRecord, baseRef string) ([]string, string) {
	var args []string
	if strings.TrimSpace(baseRef) != "" {
		args = []string{"diff", "-U0", baseRef, "--", doc.Path}
	} else {
		args = []string{"diff", "-U0", "HEAD", "--", doc.Path}
	}
	cmd := exec.Command("git", args...)
	cmd.Dir = st.Root
	out, err := cmd.Output()
	if err != nil || len(out) == 0 {
		return nil, ""
	}

	type lineRange struct{ start, end int }
	var ranges []lineRange
	var oldStatus, newStatus string

	for _, line := range strings.Split(string(out), "\n") {
		if m := hunkHeaderRe.FindStringSubmatch(line); m != nil {
			start, _ := strconv.Atoi(m[1])
			count := 1
			if m[2] != "" {
				count, _ = strconv.Atoi(m[2])
			}
			end := start + count - 1
			if end < start {
				end = start
			}
			ranges = append(ranges, lineRange{start: start, end: end})
			continue
		}
		if strings.HasPrefix(line, "-status:") && !strings.HasPrefix(line, "---") {
			oldStatus = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(line, "-status:")))
		} else if strings.HasPrefix(line, "+status:") && !strings.HasPrefix(line, "+++") {
			newStatus = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(line, "+status:")))
		}
	}

	statusChange := ""
	if oldStatus != "" && newStatus != "" && oldStatus != newStatus {
		statusChange = fmt.Sprintf("%s -> %s", oldStatus, newStatus)
	}

	secs, err := st.SectionsByDoc(doc.ID)
	if err != nil {
		return nil, statusChange
	}
	seenSec := make(map[string]bool)
	var changedSecs []string
	for _, s := range secs {
		for _, r := range ranges {
			if r.start <= s.EndLine && r.end >= s.StartLine {
				if !seenSec[s.Heading] {
					seenSec[s.Heading] = true
					changedSecs = append(changedSecs, s.Heading)
				}
				break
			}
		}
	}
	return changedSecs, statusChange
}

func gitChangedMarkdown(root, baseRef string) ([]string, string, error) {
	var args []string
	label := baseRef
	if strings.TrimSpace(baseRef) != "" {
		args = []string{"diff", "--name-only", baseRef}
	} else {
		label = "working-tree"
		args = []string{"status", "--porcelain"}
	}

	cmd := exec.Command("git", args...)
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, label, fmt.Errorf("git %v failed: %w (%s)", args, err, strings.TrimSpace(string(out)))
	}

	seen := make(map[string]bool)
	var paths []string
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		var rel string
		if baseRef == "" {
			if len(line) < 4 {
				continue
			}
			rel = strings.TrimSpace(line[3:])
			if idx := strings.Index(rel, " -> "); idx >= 0 {
				rel = rel[idx+4:]
			}
		} else {
			rel = strings.TrimSpace(line)
		}
		rel = filepath.ToSlash(strings.Trim(rel, `"`))
		if !strings.HasSuffix(strings.ToLower(rel), ".md") {
			continue
		}
		if !seen[rel] {
			seen[rel] = true
			paths = append(paths, rel)
		}
	}
	sort.Strings(paths)
	return paths, label, nil
}
