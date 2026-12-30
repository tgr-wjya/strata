package store

import (
	"os"
	"path/filepath"
	"testing"
)

func writeFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestIndexAndSearchStore(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "EIPS/eip-1559.md", `---
eip: 1559
title: Fee market change for ETH 1.0 chain
status: Final
category: Core
requires: 2718
---

## Simple Summary
Base fee per gas is burned dynamically.

## Abstract
Uses [EIP-2718](./eip-2718.md) typed transaction envelope.
`)
	writeFile(t, dir, "EIPS/eip-2718.md", `---
eip: 2718
title: Typed Transaction Envelope
status: Final
category: Core
---

## Abstract
Defines an envelope for future transaction types.
`)
	writeFile(t, dir, "EIPS/eip-9999.md", `---
eip: 9999
title: Experimental Fee Market Burn
status: Withdrawn
category: Core
---

## Abstract
Withdrawn draft proposal about base fee gas burning.
`)

	st, stats, err := OpenOrBuild(dir)
	if err != nil {
		t.Fatalf("OpenOrBuild failed: %v", err)
	}
	defer st.Close()

	if !stats.Rebuilt {
		t.Fatalf("expected initial build to set Rebuilt=true")
	}
	if stats.Docs != 3 {
		t.Fatalf("expected 3 docs, got %d", stats.Docs)
	}
	if stats.Sections < 4 {
		t.Fatalf("expected >=4 sections, got %d", stats.Sections)
	}

	// Second open without changes should hit cache
	st2, stats2, err := OpenOrBuild(dir)
	if err != nil {
		t.Fatalf("second OpenOrBuild failed: %v", err)
	}
	defer st2.Close()
	if stats2.Rebuilt {
		t.Fatalf("expected cached open Rebuilt=false")
	}

	// Resolve by ID and path
	doc, err := st.ResolveDoc("eip-1559")
	if err != nil || doc == nil || doc.ID != "eip-1559" {
		t.Fatalf("ResolveDoc(eip-1559) failed: doc=%+v err=%v", doc, err)
	}

	// Verify resolved edges
	edges, err := st.EdgesFor("eip-1559")
	if err != nil {
		t.Fatalf("EdgesFor failed: %v", err)
	}
	foundReq := false
	for _, e := range edges {
		if e.SrcID == "eip-1559" && e.DstID == "eip-2718" && e.Resolved {
			foundReq = true
		}
	}
	if !foundReq {
		t.Fatalf("expected resolved edge eip-1559 -> eip-2718; got %+v", edges)
	}

	// Verify BM25 FTS5 search
	hits, err := st.SearchSections("base fee gas burned", 10)
	if err != nil {
		t.Fatalf("SearchSections failed: %v", err)
	}
	if len(hits) < 2 {
		t.Fatalf("expected >=2 search hits, got %d", len(hits))
	}
}
