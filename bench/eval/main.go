package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tgr-wjya/strata/internal/engine"
	"github.com/tgr-wjya/strata/internal/store"
)

type evalCase struct {
	Corpus       string   `json:"corpus"`
	Query        string   `json:"query"`
	ExpectedDoc  string   `json:"expected_doc"`
	ExpectedDeps []string `json:"expected_deps"`
}

type modeStats struct {
	TotalQueries     int
	TargetHit        int
	Top1Hit          int
	DepsTotal        int
	DepsHit          int
	TotalTokens      int
	StaleTokens      int // tokens from withdrawn/deprecated/superseded/stagnant docs
	DeprecatedTokens int // tokens specifically from withdrawn/deprecated/superseded docs
	TotalDuration    time.Duration
}

func naiveBM25Pack(st *store.Store, query string, budget int) ([]store.SectionHit, int) {
	hits, err := st.SearchSections(query, 80)
	if err != nil {
		return nil, 0
	}
	var out []store.SectionHit
	used := 0
	for _, h := range hits {
		need := h.Tokens + 12
		if used+need > budget {
			if len(out) == 0 {
				out = append(out, h)
				used = budget
				break
			}
			continue
		}
		out = append(out, h)
		used += need
	}
	return out, used
}

func main() {
	budget := flag.Int("budget", 2000, "Token budget per query")
	casesPath := flag.String("cases", "bench/eval_cases.json", "Path to eval cases JSON")
	corporaRoot := flag.String("corpora", ".bench-corpora", "Root containing EIPs/ and rust-rfcs/")
	flag.Parse()

	raw, err := os.ReadFile(*casesPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "read eval cases: %v\n", err)
		os.Exit(1)
	}
	var cases []evalCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		fmt.Fprintf(os.Stderr, "parse eval cases: %v\n", err)
		os.Exit(1)
	}

	roots := map[string]string{
		"eips":      filepath.Join(*corporaRoot, "EIPs", "EIPS"),
		"rust-rfcs": filepath.Join(*corporaRoot, "rust-rfcs", "text"),
	}
	stores := make(map[string]*store.Store)
	for name, r := range roots {
		st, stats, err := store.OpenOrBuild(r)
		if err != nil {
			fmt.Fprintf(os.Stderr, "open corpus %s (%s): %v\n", name, r, err)
			os.Exit(1)
		}
		defer st.Close()
		stores[name] = st
		fmt.Printf("Loaded %-9s: %d docs, %d sections, %d edges (~%d tokens)\n",
			name, stats.Docs, stats.Sections, stats.Edges, stats.TotalTokens)
	}
	fmt.Println()

	var naive, strata modeStats
	var failures []string

	for _, tc := range cases {
		st := stores[tc.Corpus]
		naive.TotalQueries++
		strata.TotalQueries++
		naive.DepsTotal += len(tc.ExpectedDeps)
		strata.DepsTotal += len(tc.ExpectedDeps)

		// 1. Naive BM25 baseline
		t0 := time.Now()
		nHits, nUsed := naiveBM25Pack(st, tc.Query, *budget)
		naive.TotalDuration += time.Since(t0)
		naive.TotalTokens += nUsed

		nDocSet := make(map[string]bool)
		for idx, h := range nHits {
			nDocSet[h.DocID] = true
			if idx == 0 && strings.EqualFold(h.DocID, tc.ExpectedDoc) {
				naive.Top1Hit++
			}
			auth := engine.ClassifyStatus(h.Status, false)
			if auth.Tier <= 1 {
				naive.StaleTokens += h.Tokens + 12
			}
			if auth.IsDeprecated {
				naive.DeprecatedTokens += h.Tokens + 12
			}
		}
		if nDocSet[tc.ExpectedDoc] {
			naive.TargetHit++
		}
		for _, dep := range tc.ExpectedDeps {
			if nDocSet[dep] {
				naive.DepsHit++
			}
		}

		// 2. strata Authority-Aware Packing
		t1 := time.Now()
		sRes, err := engine.Pack(st, engine.PackOptions{
			Query:        tc.Query,
			BudgetTokens: *budget,
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "strata Pack failed on %q: %v\n", tc.Query, err)
			os.Exit(1)
		}
		strata.TotalDuration += time.Since(t1)
		strata.TotalTokens += sRes.UsedTokens

		sDocSet := make(map[string]bool)
		for idx, it := range sRes.Items {
			sDocSet[it.DocID] = true
			if idx == 0 && strings.EqualFold(it.DocID, tc.ExpectedDoc) {
				strata.Top1Hit++
			}
			auth := engine.ClassifyStatus(it.Status, false)
			if auth.Tier <= 1 {
				strata.StaleTokens += it.Tokens
			}
			if auth.IsDeprecated {
				strata.DeprecatedTokens += it.Tokens
			}
		}
		if sDocSet[tc.ExpectedDoc] {
			strata.TargetHit++
		} else {
			got := []string{}
			for _, it := range sRes.Items {
				got = append(got, it.DocID)
			}
			failures = append(failures, fmt.Sprintf("  MISS [%s] %q: expected %s, got %v", tc.Corpus, tc.Query, tc.ExpectedDoc, got))
		}
		for _, dep := range tc.ExpectedDeps {
			if sDocSet[dep] {
				strata.DepsHit++
			}
		}
	}

	pct := func(num, den int) float64 {
		if den == 0 {
			return 0
		}
		return 100.0 * float64(num) / float64(den)
	}

	fmt.Printf("=== Head-to-Head Eval (%d queries | budget=%d tokens) ===\n\n", len(cases), *budget)
	fmt.Printf("%-30s | %-18s | %-18s\n", "Metric", "Naive BM25 Chunk", "strata Pack")
	fmt.Println(strings.Repeat("-", 74))
	fmt.Printf("%-30s | %2d/%-2d (%5.1f%%)      | %2d/%-2d (%5.1f%%)\n",
		"Target Recall@Budget", naive.TargetHit, naive.TotalQueries, pct(naive.TargetHit, naive.TotalQueries),
		strata.TargetHit, strata.TotalQueries, pct(strata.TargetHit, strata.TotalQueries))
	fmt.Printf("%-30s | %2d/%-2d (%5.1f%%)      | %2d/%-2d (%5.1f%%)\n",
		"Top-1 Exact Authoritative Hit", naive.Top1Hit, naive.TotalQueries, pct(naive.Top1Hit, naive.TotalQueries),
		strata.Top1Hit, strata.TotalQueries, pct(strata.Top1Hit, strata.TotalQueries))
	fmt.Printf("%-30s | %2d/%-2d (%5.1f%%)      | %2d/%-2d (%5.1f%%)\n",
		"Required-Dep Coverage", naive.DepsHit, naive.DepsTotal, pct(naive.DepsHit, naive.DepsTotal),
		strata.DepsHit, strata.DepsTotal, pct(strata.DepsHit, strata.DepsTotal))
	fmt.Printf("%-30s | %5.2f%% (%d tok)  | %5.2f%% (%d tok)\n",
		"Deprecated/Withdrawn Pollution", pct(naive.DeprecatedTokens, naive.TotalTokens), naive.DeprecatedTokens,
		pct(strata.DeprecatedTokens, strata.TotalTokens), strata.DeprecatedTokens)
	fmt.Printf("%-30s | %5.2f%% (%d tok)  | %5.2f%% (%d tok)\n",
		"Total Stale (+Stagnant) Poll.", pct(naive.StaleTokens, naive.TotalTokens), naive.StaleTokens,
		pct(strata.StaleTokens, strata.TotalTokens), strata.StaleTokens)
	fmt.Printf("%-30s | %6.2f ms          | %6.2f ms\n",
		"Mean Query Latency",
		float64(naive.TotalDuration.Microseconds())/1000.0/float64(naive.TotalQueries),
		float64(strata.TotalDuration.Microseconds())/1000.0/float64(strata.TotalQueries))

	if len(failures) > 0 {
		fmt.Println("\nstrata misses:")
		for _, f := range failures {
			fmt.Println(f)
		}
	}
}
