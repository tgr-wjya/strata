package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/tgr-wjya/strata/internal/engine"
	"github.com/tgr-wjya/strata/internal/mcp"
	"github.com/tgr-wjya/strata/internal/store"
)

var version = "dev"

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(1)
	}
	cmd := os.Args[1]
	args := os.Args[2:]

	var err error
	switch cmd {
	case "index":
		err = runIndex(args)
	case "atlas":
		err = runAtlas(args)
	case "pack":
		err = runPack(args)
	case "affected":
		err = runAffected(args)
	case "path":
		err = runPath(args)
	case "search":
		err = runSearch(args)
	case "diff-check":
		err = runDiffCheck(args)
	case "mcp":
		err = runMCP(args)
	case "version", "-v", "--version":
		fmt.Printf("strata %s\n", version)
		return
	case "-h", "--help", "help":
		printUsage()
		return
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n\n", cmd)
		printUsage()
		os.Exit(1)
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Print(`strata — zero-API-key canonical knowledge compiler, authority-aware context packer & MCP server

Usage:
  strata <command> [flags] [args]

Commands:
  index       Build or rebuild the local SQLite FTS5 + graph index (.strata.db)
  atlas       Print a compact domain-grouped map of the corpus
  pack        Pack an authority-aware, token-budgeted context slice for a query or doc ID
  affected    Show multi-hop graph blast radius for a document
  path        Find shortest dependency/reference path between two documents
  search      BM25 section-level full-text search with exact file:line ranges
  diff-check  Analyze git-diff blast radius & stale-reference warnings for changed Markdown
  mcp         Run stdio JSON-RPC 2.0 MCP server for Claude Code, Cursor, Codex, Antigravity
  version     Print strata version
`)
}

func runIndex(args []string) error {
	fs := flag.NewFlagSet("index", flag.ExitOnError)
	root := fs.String("root", ".", "Corpus root directory")
	asJSON := fs.Bool("json", false, "Output JSON")
	_ = fs.Parse(args)

	st, stats, err := store.Rebuild(*root)
	if err != nil {
		return err
	}
	defer st.Close()

	if *asJSON {
		return writeJSON(stats)
	}
	fmt.Printf("Indexed %d docs, %d sections, %d graph edges (~%d total tokens) in %dms\n",
		stats.Docs, stats.Sections, stats.Edges, stats.TotalTokens, stats.Duration.Milliseconds())
	return nil
}

func runAtlas(args []string) error {
	fs := flag.NewFlagSet("atlas", flag.ExitOnError)
	root := fs.String("root", ".", "Corpus root directory")
	maxPer := fs.Int("max-per-domain", 15, "Max docs displayed per domain")
	asJSON := fs.Bool("json", false, "Output JSON")
	_ = fs.Parse(args)

	st, _, err := store.OpenOrBuild(*root)
	if err != nil {
		return err
	}
	defer st.Close()

	res, err := engine.Atlas(st, *maxPer)
	if err != nil {
		return err
	}
	if *asJSON {
		return writeJSON(res)
	}

	fmt.Printf("# Strata Atlas (%d docs | ~%d tokens)\n\n", res.TotalDocs, res.TotalTokens)
	keys := make([]string, 0, len(res.StatusCounts))
	for k := range res.StatusCounts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s:%d", k, res.StatusCounts[k]))
	}
	fmt.Printf("Statuses: %s\n\n", strings.Join(parts, " | "))

	for _, dom := range res.Domains {
		fmt.Printf("## %s (%d docs)\n", dom.Domain, dom.Count)
		for _, d := range dom.Docs {
			stTag := d.Status
			if stTag == "" {
				stTag = "plain"
			}
			fmt.Printf("  - %-28s [%s] %s (%s)\n", d.ID, stTag, d.Title, d.Path)
		}
		if dom.Count > len(dom.Docs) {
			fmt.Printf("  ... +%d more in %s\n", dom.Count-len(dom.Docs), dom.Domain)
		}
		fmt.Println()
	}
	return nil
}

func runPack(args []string) error {
	fs := flag.NewFlagSet("pack", flag.ExitOnError)
	root := fs.String("root", ".", "Corpus root directory")
	budget := fs.Int("budget", 4000, "Strict token budget")
	incDep := fs.Bool("include-deprecated", false, "Include withdrawn/superseded/deprecated docs")
	maxSec := fs.Int("max-sections-per-doc", 4, "Max sections per document")
	asJSON := fs.Bool("json", false, "Output JSON")
	_ = fs.Parse(args)

	query := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if query == "" {
		return fmt.Errorf("usage: strata pack [--root DIR] [--budget 4000] <query>")
	}

	st, _, err := store.OpenOrBuild(*root)
	if err != nil {
		return err
	}
	defer st.Close()

	res, err := engine.Pack(st, engine.PackOptions{
		Query:             query,
		BudgetTokens:      *budget,
		IncludeDeprecated: *incDep,
		MaxSectionsPerDoc: *maxSec,
	})
	if err != nil {
		return err
	}
	if *asJSON {
		return writeJSON(res)
	}

	fmt.Printf("# Packed Context for %q\n", res.Query)
	fmt.Printf("Budget: %d / %d tokens | Corpus: %d tokens | Saved: %.2f%% | Sections: %d\n\n",
		res.UsedTokens, res.BudgetTokens, res.CorpusTokens, res.TokensSavedPct, len(res.Items))

	for i, it := range res.Items {
		status := it.Status
		if status == "" {
			status = "unclassified"
		}
		fmt.Printf("## [%d] %s — %s (%s:L%d-L%d)\n", i+1, it.DocID, it.Heading, it.Path, it.StartLine, it.EndLine)
		fmt.Printf("_status=%s | authority=%s | reason=%s | tokens=%d | score=%.3f_\n\n",
			status, it.Authority, it.Reason, it.Tokens, it.Score)
		fmt.Println(it.Body)
		fmt.Println()
	}

	if len(res.ExcludedDeprecated) > 0 {
		fmt.Printf("---\nExcluded %d withdrawn/superseded/deprecated match(es) (pass --include-deprecated to include):\n", len(res.ExcludedDeprecated))
		for _, ex := range res.ExcludedDeprecated {
			fmt.Printf("  - %s [%s] %s (%s)\n", ex.DocID, ex.Status, ex.Title, ex.Path)
		}
	}
	return nil
}

func runAffected(args []string) error {
	fs := flag.NewFlagSet("affected", flag.ExitOnError)
	root := fs.String("root", ".", "Corpus root directory")
	depth := fs.Int("depth", 2, "Graph traversal depth")
	asJSON := fs.Bool("json", false, "Output JSON")
	_ = fs.Parse(args)

	target := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if target == "" {
		return fmt.Errorf("usage: strata affected [--root DIR] [--depth 2] <id|title|alias>")
	}

	st, _, err := store.OpenOrBuild(*root)
	if err != nil {
		return err
	}
	defer st.Close()

	res, err := engine.Affected(st, target, *depth)
	if err != nil {
		return err
	}
	if *asJSON {
		return writeJSON(res)
	}

	fmt.Printf("Affected graph for %s [%s] (depth=%d, source=%s)\n\n", res.Target.Title, res.Target.ID, res.Depth, res.Target.Path)
	if len(res.Neighbors) == 0 {
		fmt.Println("  (no linked documents)")
		return nil
	}
	for _, n := range res.Neighbors {
		loc := n.Path
		if !n.Resolved {
			loc = "(unresolved)"
		}
		fmt.Printf("  [hop %d] %s %s %s (%s, %s) -> %s\n", n.Hop, n.Via, n.Direction, n.DocID, n.Kind, n.Status, loc)
	}
	return nil
}

func runPath(args []string) error {
	fs := flag.NewFlagSet("path", flag.ExitOnError)
	root := fs.String("root", ".", "Corpus root directory")
	asJSON := fs.Bool("json", false, "Output JSON")
	_ = fs.Parse(args)

	if fs.NArg() < 2 {
		return fmt.Errorf("usage: strata path [--root DIR] <source> <target>")
	}
	st, _, err := store.OpenOrBuild(*root)
	if err != nil {
		return err
	}
	defer st.Close()

	res, err := engine.ShortestPath(st, fs.Arg(0), fs.Arg(1))
	if err != nil {
		return err
	}
	if *asJSON {
		return writeJSON(res)
	}
	if !res.Found {
		fmt.Printf("No graph path between %s and %s.\n", res.Source, res.Target)
		return nil
	}
	if len(res.Steps) == 0 {
		fmt.Printf("%s (same document)\n", res.Source)
		return nil
	}
	var b strings.Builder
	b.WriteString(res.Source)
	for _, stp := range res.Steps {
		fmt.Fprintf(&b, " %s %s", stp.Edge, stp.To)
	}
	fmt.Printf("Shortest path (%d hops): %s\n", len(res.Steps), b.String())
	return nil
}

func runSearch(args []string) error {
	fs := flag.NewFlagSet("search", flag.ExitOnError)
	root := fs.String("root", ".", "Corpus root directory")
	limit := fs.Int("limit", 10, "Max results")
	asJSON := fs.Bool("json", false, "Output JSON")
	_ = fs.Parse(args)

	query := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if query == "" {
		return fmt.Errorf("usage: strata search [--root DIR] [--limit 10] <query>")
	}
	st, _, err := store.OpenOrBuild(*root)
	if err != nil {
		return err
	}
	defer st.Close()

	hits, err := st.SearchSections(query, *limit)
	if err != nil {
		return err
	}
	if *asJSON {
		return writeJSON(map[string]any{"query": query, "count": len(hits), "results": hits})
	}
	if len(hits) == 0 {
		fmt.Printf("No matches for %q.\n", query)
		return nil
	}
	for i, h := range hits {
		fmt.Printf("%d. %s:L%d-L%d  [%s | %s]\n", i+1, h.Path, h.StartLine, h.EndLine, h.DocID, h.Status)
		fmt.Printf("   %s\n", h.Breadcrumb)
		if h.Snippet != "" {
			fmt.Printf("   %s\n", strings.ReplaceAll(h.Snippet, "\n", " "))
		}
	}
	return nil
}

func runDiffCheck(args []string) error {
	fs := flag.NewFlagSet("diff-check", flag.ExitOnError)
	root := fs.String("root", ".", "Corpus root directory")
	base := fs.String("base", "", "Git base ref/range (e.g. main..HEAD); empty inspects working tree")
	asJSON := fs.Bool("json", false, "Output JSON")
	_ = fs.Parse(args)

	st, _, err := store.OpenOrBuild(*root)
	if err != nil {
		return err
	}
	defer st.Close()

	rep, err := engine.DiffCheck(st, *base)
	if err != nil {
		return err
	}
	if *asJSON {
		return writeJSON(rep)
	}

	fmt.Printf("Diff blast-radius check (%s): %d changed doc(s), %d impacted downstream doc(s)\n",
		rep.BaseRef, len(rep.ChangedDocs), len(rep.ImpactedDocs))
	for _, c := range rep.ChangedDocs {
		extra := ""
		if c.StatusChange != "" {
			extra += " status-flip(" + c.StatusChange + ")"
		}
		if len(c.ChangedSections) > 0 {
			extra += " sections=[" + strings.Join(c.ChangedSections, ", ") + "]"
		}
		fmt.Printf("  [CHANGED]  %s (%s) [%s]%s\n", c.DocID, c.Path, c.Status, extra)
	}
	for _, imp := range rep.ImpactedDocs {
		warn := ""
		if imp.Warning != "" {
			warn = "  WARN: " + imp.Warning
		}
		fmt.Printf("  [IMPACTED] %s (%s) <-(%s)- %s%s\n", imp.DocID, imp.Path, imp.EdgeKind, imp.DependsOn, warn)
	}
	return nil
}

func runMCP(args []string) error {
	fs := flag.NewFlagSet("mcp", flag.ExitOnError)
	root := fs.String("root", ".", "Corpus root directory")
	_ = fs.Parse(args)

	srv := mcp.NewServer(*root)
	return srv.Serve(os.Stdin, os.Stdout)
}

func writeJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
