package engine

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/tgr-wjya/strata/internal/parser"
	"github.com/tgr-wjya/strata/internal/store"
)

type PackOptions struct {
	Query             string
	BudgetTokens      int
	IncludeDeprecated bool
	MaxSectionsPerDoc int
}

type PackedItem struct {
	DocID      string  `json:"doc_id"`
	Path       string  `json:"path"`
	Title      string  `json:"title"`
	Status     string  `json:"status"`
	Authority  string  `json:"authority"`
	Heading    string  `json:"heading"`
	Breadcrumb string  `json:"breadcrumb"`
	StartLine  int     `json:"start_line"`
	EndLine    int     `json:"end_line"`
	Tokens     int     `json:"tokens"`
	Score      float64 `json:"score"`
	Reason     string  `json:"reason"`
	Truncated  bool    `json:"truncated,omitempty"`
	Body       string  `json:"body"`
}

type ExcludedDoc struct {
	DocID  string `json:"doc_id"`
	Path   string `json:"path"`
	Title  string `json:"title"`
	Status string `json:"status"`
}

type PackResult struct {
	Query              string        `json:"query"`
	BudgetTokens       int           `json:"budget_tokens"`
	UsedTokens         int           `json:"used_tokens"`
	CorpusTokens       int           `json:"corpus_tokens"`
	TokensSavedPct     float64       `json:"tokens_saved_pct"`
	Items              []PackedItem  `json:"items"`
	ExcludedDeprecated []ExcludedDoc `json:"excluded_deprecated"`
}

// Pack builds an authority-aware, token-budgeted context slice for a query or doc ID.
func Pack(st *store.Store, opts PackOptions) (*PackResult, error) {
	if opts.BudgetTokens <= 0 {
		opts.BudgetTokens = 4000
	}
	if opts.MaxSectionsPerDoc <= 0 {
		opts.MaxSectionsPerDoc = 4
	}

	allDocs, err := st.AllDocs()
	if err != nil {
		return nil, err
	}
	docMap := make(map[string]store.DocRecord, len(allDocs))
	corpusTokens := 0
	for _, d := range allDocs {
		docMap[d.ID] = d
		corpusTokens += d.Tokens
	}

	allEdges, err := st.AllEdges()
	if err != nil {
		return nil, err
	}
	supersededSet := make(map[string]bool)
	reqAdj := make(map[string][]string)
	for _, e := range allEdges {
		if e.Kind == "superseded_by" {
			supersededSet[e.SrcID] = true
		}
		if e.Resolved && (e.Kind == "requires" || e.Kind == "related") {
			reqAdj[e.SrcID] = append(reqAdj[e.SrcID], e.DstID)
		}
	}

	type candidate struct {
		sec    store.SectionHit
		auth   AuthorityInfo
		score  float64
		reason string
	}

	var candidates []candidate
	seenSection := make(map[int64]bool)
	excludedSeen := make(map[string]bool)
	excluded := make([]ExcludedDoc, 0)

	// Check if query resolves directly to a specific doc ID / alias
	directDoc, _ := st.ResolveDoc(opts.Query)
	if directDoc != nil {
		auth := ClassifyStatus(directDoc.Status, supersededSet[directDoc.ID])
		if auth.IsDeprecated && !opts.IncludeDeprecated {
			excludedSeen[directDoc.ID] = true
			excluded = append(excluded, ExcludedDoc{
				DocID: directDoc.ID, Path: directDoc.Path, Title: directDoc.Title, Status: directDoc.Status,
			})
		} else {
			secs, err := st.SectionsByDoc(directDoc.ID)
			if err == nil {
				for idx, s := range secs {
					seenSection[s.SectionID] = true
					// Prefer early canonical/summary/abstract sections slightly
					posBonus := math.Max(0.2, 1.5-float64(idx)*0.15)
					candidates = append(candidates, candidate{
						sec:    s,
						auth:   auth,
						score:  10.0*auth.Weight + posBonus,
						reason: "direct match",
					})
				}
			}
		}
	}

	// FTS5 section search
	rawHits, err := st.SearchSections(opts.Query, 80)
	if err != nil {
		return nil, err
	}

	qLow := strings.ToLower(strings.TrimSpace(opts.Query))
	qTerms := queryTerms(qLow)

	for _, h := range rawHits {
		if seenSection[h.SectionID] {
			continue
		}
		auth := ClassifyStatus(h.Status, supersededSet[h.DocID])
		if auth.IsDeprecated && !opts.IncludeDeprecated {
			if !excludedSeen[h.DocID] {
				excludedSeen[h.DocID] = true
				excluded = append(excluded, ExcludedDoc{
					DocID: h.DocID, Path: h.Path, Title: h.Title, Status: h.Status,
				})
			}
			continue
		}
		seenSection[h.SectionID] = true
		// SQLite bm25() is negative (more negative = stronger match)
		bm25Mag := math.Abs(h.Rank)
		if bm25Mag < 0.05 {
			bm25Mag = 0.05
		}
		// Normalize with log1p so authority weight decisively breaks ties & prevents keyword-stuffed drafts from winning
		relScore := math.Log1p(bm25Mag) * auth.Weight

		titleLow := strings.ToLower(h.Title)
		secTextLow := strings.ToLower(h.Heading + "\n" + h.Body)
		combinedLow := titleLow + "\n" + secTextLow

		// Exact phrase boost (strongest in title, strong in section)
		if len(qTerms) >= 2 {
			if strings.Contains(titleLow, qLow) {
				relScore *= 1.85
			} else if strings.Contains(secTextLow, qLow) {
				relScore *= 1.45
			}
			// Penalize partial single-term hits vs. full multi-term coverage
			matchedTerms := 0
			titleMatched := 0
			for _, qt := range qTerms {
				if strings.Contains(combinedLow, qt) {
					matchedTerms++
				}
				if strings.Contains(titleLow, qt) {
					titleMatched++
				}
			}
			coverage := float64(matchedTerms) / float64(len(qTerms))
			relScore *= (0.45 + 0.55*coverage)
			if titleMatched > 0 {
				relScore *= (1.0 + 0.25*float64(titleMatched)/float64(len(qTerms)))
			}
		} else if len(qTerms) == 1 && strings.Contains(titleLow, qTerms[0]) {
			relScore *= 1.35
		}

		if isHighValueHeading(h.Heading) {
			relScore *= 1.15
		}
		candidates = append(candidates, candidate{
			sec:    h,
			auth:   auth,
			score:  relScore,
			reason: "search match",
		})
	}

	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].score != candidates[j].score {
			return candidates[i].score > candidates[j].score
		}
		if candidates[i].auth.Tier != candidates[j].auth.Tier {
			return candidates[i].auth.Tier > candidates[j].auth.Tier
		}
		return candidates[i].sec.StartLine < candidates[j].sec.StartLine
	})

	// Dependency pull-in: for the top 2 selected authoritative docs, inject their 1-hop required/related summary section
	var topAnchorIDs []string
	anchorSeen := make(map[string]bool)
	for _, c := range candidates {
		if anchorSeen[c.sec.DocID] {
			continue
		}
		anchorSeen[c.sec.DocID] = true
		topAnchorIDs = append(topAnchorIDs, c.sec.DocID)
		if len(topAnchorIDs) >= 2 {
			break
		}
	}

	var depCandidates []candidate
	for _, anchorID := range topAnchorIDs {
		for _, depID := range reqAdj[anchorID] {
			if anchorSeen[depID] {
				continue
			}
			depDoc, ok := docMap[depID]
			if !ok {
				continue
			}
			depAuth := ClassifyStatus(depDoc.Status, supersededSet[depID])
			if depAuth.IsDeprecated && !opts.IncludeDeprecated {
				continue
			}
			secs, err := st.SectionsByDoc(depID)
			if err != nil || len(secs) == 0 {
				continue
			}
			bestSec := pickSummarySection(secs)
			if seenSection[bestSec.SectionID] {
				continue
			}
			seenSection[bestSec.SectionID] = true
			depCandidates = append(depCandidates, candidate{
				sec:    bestSec,
				auth:   depAuth,
				score:  2.2 * depAuth.Weight,
				reason: fmt.Sprintf("dependency of %s", anchorID),
			})
		}
	}

	// Merge: lead with top primary sections, weave in dependencies before lower-ranked tail hits
	ordered := make([]candidate, 0, len(candidates)+len(depCandidates))
	primaryLead := 3
	if len(candidates) < primaryLead {
		primaryLead = len(candidates)
	}
	ordered = append(ordered, candidates[:primaryLead]...)
	ordered = append(ordered, depCandidates...)
	ordered = append(ordered, candidates[primaryLead:]...)

	// Greedy token-budget packing
	packed := make([]PackedItem, 0)
	usedTokens := 0
	perDocCount := make(map[string]int)

	for _, c := range ordered {
		if perDocCount[c.sec.DocID] >= opts.MaxSectionsPerDoc {
			continue
		}
		secTokens := c.sec.Tokens
		if secTokens <= 0 {
			secTokens = parser.EstimateTokens(c.sec.Heading + "\n" + c.sec.Body)
		}
		headerOverhead := 12
		totalNeed := secTokens + headerOverhead

		if usedTokens+totalNeed <= opts.BudgetTokens {
			packed = append(packed, PackedItem{
				DocID:      c.sec.DocID,
				Path:       c.sec.Path,
				Title:      c.sec.Title,
				Status:     c.sec.Status,
				Authority:  c.auth.Label,
				Heading:    c.sec.Heading,
				Breadcrumb: c.sec.Breadcrumb,
				StartLine:  c.sec.StartLine,
				EndLine:    c.sec.EndLine,
				Tokens:     totalNeed,
				Score:      math.Round(c.score*1000) / 1000,
				Reason:     c.reason,
				Body:       c.sec.Body,
			})
			usedTokens += totalNeed
			perDocCount[c.sec.DocID]++
			continue
		}

		// If nothing fits yet, cleanly truncate the #1 section to respect the strict budget
		if len(packed) == 0 {
			avail := opts.BudgetTokens - headerOverhead
			if avail < 10 {
				avail = opts.BudgetTokens
			}
			truncBody := truncateToTokens(c.sec.Body, avail)
			actual := parser.EstimateTokens(c.sec.Heading+"\n"+truncBody) + headerOverhead
			if actual > opts.BudgetTokens {
				actual = opts.BudgetTokens
			}
			packed = append(packed, PackedItem{
				DocID:      c.sec.DocID,
				Path:       c.sec.Path,
				Title:      c.sec.Title,
				Status:     c.sec.Status,
				Authority:  c.auth.Label,
				Heading:    c.sec.Heading,
				Breadcrumb: c.sec.Breadcrumb,
				StartLine:  c.sec.StartLine,
				EndLine:    c.sec.EndLine,
				Tokens:     actual,
				Score:      math.Round(c.score*1000) / 1000,
				Reason:     c.reason,
				Truncated:  true,
				Body:       truncBody,
			})
			usedTokens += actual
			break
		}
	}

	savedPct := 0.0
	if corpusTokens > 0 {
		savedPct = math.Round((1.0-float64(usedTokens)/float64(corpusTokens))*10000) / 100
		if savedPct < 0 {
			savedPct = 0
		}
	}

	return &PackResult{
		Query:              opts.Query,
		BudgetTokens:       opts.BudgetTokens,
		UsedTokens:         usedTokens,
		CorpusTokens:       corpusTokens,
		TokensSavedPct:     savedPct,
		Items:              packed,
		ExcludedDeprecated: excluded,
	}, nil
}

func queryTerms(qLow string) []string {
	raw := strings.FieldsFunc(qLow, func(r rune) bool {
		return !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_')
	})
	seen := make(map[string]bool, len(raw))
	var out []string
	for _, t := range raw {
		if len(t) <= 1 || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	return out
}

func isHighValueHeading(h string) bool {
	low := strings.ToLower(h)
	return strings.Contains(low, "summary") ||
		strings.Contains(low, "abstract") ||
		strings.Contains(low, "canonical definition") ||
		strings.Contains(low, "specification") ||
		strings.Contains(low, "mandate") ||
		strings.Contains(low, "decision")
}

func pickSummarySection(secs []store.SectionHit) store.SectionHit {
	for _, s := range secs {
		low := strings.ToLower(s.Heading)
		if strings.Contains(low, "canonical definition") || strings.Contains(low, "simple summary") ||
			low == "summary" || low == "abstract" {
			return s
		}
	}
	for _, s := range secs {
		if strings.TrimSpace(s.Body) != "" {
			return s
		}
	}
	return secs[0]
}

func truncateToTokens(body string, maxTokens int) string {
	maxChars := maxTokens * 4
	if maxChars <= 24 {
		if len(body) <= maxChars {
			return body
		}
		return body[:maxChars]
	}
	if len(body) <= maxChars {
		return body
	}
	cut := body[:maxChars-24]
	if idx := strings.LastIndexByte(cut, '\n'); idx > len(cut)/2 {
		cut = cut[:idx]
	} else if idx := strings.LastIndexByte(cut, ' '); idx > len(cut)/2 {
		cut = cut[:idx]
	}
	return strings.TrimSpace(cut) + "\n... [truncated]"
}
