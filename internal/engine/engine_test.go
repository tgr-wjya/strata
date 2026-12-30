package engine

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/tgr-wjya/strata/internal/store"
)

func seedCorpus(t *testing.T) (string, *store.Store) {
	t.Helper()
	dir := t.TempDir()
	write := func(rel, content string) {
		full := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write("EIPS/eip-1559.md", `---
eip: 1559
title: Fee market change for ETH 1.0 chain
status: Final
category: Core
requires: 2718
---

## Simple Summary
Introduces a dynamic base fee per gas that is burned per block.

## Specification
Blocks expand and contract around target gas. Uses EIP-2718 typed envelopes.
`)

	write("EIPS/eip-2718.md", `---
eip: 2718
title: Typed Transaction Envelope
status: Final
category: Core
---

## Abstract
Defines a forward-compatible transaction envelope format for Ethereum transactions.
`)

	write("EIPS/eip-9999.md", `---
eip: 9999
title: Old Fee Market Base Fee Burn Experiment
status: Withdrawn
category: Core
---

## Abstract
Base fee burn base fee burn base fee gas market experiment that was withdrawn and must not pollute active context.
`)

	write("EIPS/eip-4844.md", `---
eip: 4844
title: Shard Blob Transactions
status: Final
category: Core
requires: 1559, 2718
---

## Abstract
Adds blob-carrying transactions building on EIP-1559 fee markets and EIP-2718 envelopes.
`)

	st, _, err := store.OpenOrBuild(dir)
	if err != nil {
		t.Fatalf("OpenOrBuild failed: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return dir, st
}

func TestPackPrioritizesAuthorityExcludesWithdrawnAndPullsDeps(t *testing.T) {
	_, st := seedCorpus(t)

	res, err := Pack(st, PackOptions{
		Query:        "base fee burn",
		BudgetTokens: 600,
	})
	if err != nil {
		t.Fatalf("Pack failed: %v", err)
	}
	if len(res.Items) == 0 {
		t.Fatalf("expected packed items, got 0")
	}
	if res.Items[0].DocID != "eip-1559" {
		t.Fatalf("expected top packed doc to be Final eip-1559, got %s", res.Items[0].DocID)
	}
	if res.UsedTokens > res.BudgetTokens {
		t.Fatalf("exceeded token budget: used %d > budget %d", res.UsedTokens, res.BudgetTokens)
	}

	// Ensure withdrawn eip-9999 was filtered out and reported
	for _, it := range res.Items {
		if it.DocID == "eip-9999" {
			t.Fatalf("withdrawn eip-9999 should be excluded by default")
		}
	}
	foundExcluded := false
	for _, ex := range res.ExcludedDeprecated {
		if ex.DocID == "eip-9999" {
			foundExcluded = true
		}
	}
	if !foundExcluded {
		t.Fatalf("expected eip-9999 in ExcludedDeprecated, got %+v", res.ExcludedDeprecated)
	}

	// Ensure 1-hop required dependency eip-2718 was automatically pulled in
	foundDep := false
	for _, it := range res.Items {
		if it.DocID == "eip-2718" {
			foundDep = true
		}
	}
	if !foundDep {
		t.Fatalf("expected required dependency eip-2718 to be pulled into pack; items=%+v", res.Items)
	}
}

func TestPackEnforcesStrictTightBudget(t *testing.T) {
	_, st := seedCorpus(t)

	res, err := Pack(st, PackOptions{
		Query:        "fee market transaction envelope",
		BudgetTokens: 60,
	})
	if err != nil {
		t.Fatalf("Pack failed: %v", err)
	}
	if res.UsedTokens > 60 {
		t.Fatalf("strict token budget violated: used %d > 60", res.UsedTokens)
	}
	if len(res.Items) == 0 {
		t.Fatalf("expected at least 1 packed item under tight budget")
	}
}

func TestAffectedAndPath(t *testing.T) {
	_, st := seedCorpus(t)

	aff, err := Affected(st, "eip-2718", 2)
	if err != nil {
		t.Fatalf("Affected failed: %v", err)
	}
	if len(aff.Neighbors) < 2 {
		t.Fatalf("expected >=2 neighbors for eip-2718 (eip-1559, eip-4844), got %+v", aff.Neighbors)
	}

	pathRes, err := ShortestPath(st, "eip-4844", "eip-2718")
	if err != nil {
		t.Fatalf("ShortestPath failed: %v", err)
	}
	if !pathRes.Found || len(pathRes.Steps) != 1 {
		t.Fatalf("expected 1-hop direct path eip-4844 -> eip-2718, got %+v", pathRes)
	}
}

func TestDiffCheckDetectsDownstreamImpact(t *testing.T) {
	dir, _ := seedCorpus(t)

	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}

	run("init", "-b", "main")
	run("add", "EIPS/")
	run("commit", "--no-gpg-sign", "-m", "initial")

	// Modify eip-2718 in working tree
	p := filepath.Join(dir, "EIPS/eip-2718.md")
	b, _ := os.ReadFile(p)
	if err := os.WriteFile(p, append(b, []byte("\nUpdated envelope rule.\n")...), 0o644); err != nil {
		t.Fatal(err)
	}

	st, _, err := store.OpenOrBuild(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	report, err := DiffCheck(st, "")
	if err != nil {
		t.Fatalf("DiffCheck failed: %v", err)
	}
	if len(report.ChangedDocs) != 1 || report.ChangedDocs[0].DocID != "eip-2718" {
		t.Fatalf("expected eip-2718 in ChangedDocs, got %+v", report.ChangedDocs)
	}
	found1559 := false
	for _, imp := range report.ImpactedDocs {
		if imp.DocID == "eip-1559" {
			found1559 = true
		}
	}
	if !found1559 {
		t.Fatalf("expected eip-1559 to be flagged as impacted by eip-2718 change; got %+v", report.ImpactedDocs)
	}
	if len(report.ChangedDocs[0].ChangedSections) == 0 || report.ChangedDocs[0].ChangedSections[0] != "Abstract" {
		t.Fatalf("expected ChangedSections to include 'Abstract', got %+v", report.ChangedDocs[0].ChangedSections)
	}
}

func TestPackBoostsExactPhraseAndTitleOverSingleWordMatch(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, content string) {
		full := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write("EIPS/eip-2681.md", "---\neip: 2681\ntitle: Limit account nonce to 2^64-1\nstatus: Final\n---\n\n## Abstract\nLimit account nonce account account account.\n")
	write("EIPS/eip-7702.md", "---\neip: 7702\ntitle: Set EOA account code for account abstraction\nstatus: Final\n---\n\n## Abstract\nAllows EOAs to delegate code execution, advancing account abstraction across wallets.\n")

	st, _, err := store.OpenOrBuild(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	res, err := Pack(st, PackOptions{Query: "account abstraction", BudgetTokens: 800})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) == 0 || res.Items[0].DocID != "eip-7702" {
		t.Fatalf("expected exact phrase match eip-7702 to rank #1, got %+v", res.Items)
	}
}
