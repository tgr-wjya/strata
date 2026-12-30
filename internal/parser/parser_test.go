package parser

import (
	"reflect"
	"testing"
)

func TestParseAurescaDossier(t *testing.T) {
	input := `---
id: ufa.judicial.csf
type: institution
name: Cour Suprême Fédérale
aliases:
  - CSF
  - Federal Supreme Court
status: canonical
domain: judicials
owns:
  - mandate
  - judicial review
related:
  - ufa.institution.bis
  - ufa.judicial.crsf
supersedes:
  - Old Supreme Court section in Part 1
---

# Cour Suprême Fédérale

## Canonical Definition
The CSF is the apex court. See [[ufa.institution.bis|BIS]] for integrity investigations.

` + "```markdown\n## Not A Real Heading\n```" + `

## Mandate
Reviews constitutional disputes under [Loi Fondamentale](../constitution/loi-fondamentale.md).
`

	doc := ParseDocument("canon/ufa/judicials/csf.md", input)

	if doc.ID != "ufa.judicial.csf" {
		t.Fatalf("expected ID ufa.judicial.csf, got %q", doc.ID)
	}
	if doc.Title != "Cour Suprême Fédérale" {
		t.Fatalf("expected title Cour Suprême Fédérale, got %q", doc.Title)
	}
	if doc.Status != "canonical" {
		t.Fatalf("expected status canonical, got %q", doc.Status)
	}
	if doc.Domain != "judicials" {
		t.Fatalf("expected domain judicials, got %q", doc.Domain)
	}
	wantAliases := []string{"CSF", "Federal Supreme Court"}
	if !reflect.DeepEqual(doc.Aliases, wantAliases) {
		t.Fatalf("aliases mismatch: got %v, want %v", doc.Aliases, wantAliases)
	}
	wantOwns := []string{"mandate", "judicial review"}
	if !reflect.DeepEqual(doc.Owns, wantOwns) {
		t.Fatalf("owns mismatch: got %v, want %v", doc.Owns, wantOwns)
	}
	if len(doc.Sections) != 3 {
		t.Fatalf("expected 3 sections (ignoring fenced heading), got %d: %+v", len(doc.Sections), doc.Sections)
	}
	if doc.Sections[1].Heading != "Canonical Definition" {
		t.Fatalf("expected section[1] heading 'Canonical Definition', got %q", doc.Sections[1].Heading)
	}
	if doc.Sections[2].Breadcrumb != "Cour Suprême Fédérale > Mandate" {
		t.Fatalf("unexpected breadcrumb: %q", doc.Sections[2].Breadcrumb)
	}

	// Verify explicit + wikilink + markdown link edges
	hasEdge := func(kind, target string) bool {
		for _, e := range doc.Edges {
			if e.Kind == kind && e.Target == target {
				return true
			}
		}
		return false
	}
	if !hasEdge("related", "ufa.institution.bis") {
		t.Errorf("missing related edge to ufa.institution.bis; edges=%+v", doc.Edges)
	}
	if !hasEdge("wikilink", "ufa.institution.bis") {
		t.Errorf("missing wikilink edge to ufa.institution.bis; edges=%+v", doc.Edges)
	}
	if !hasEdge("mdlink", "canon/ufa/constitution/loi-fondamentale.md") {
		t.Errorf("missing resolved mdlink edge; edges=%+v", doc.Edges)
	}
}

func TestParseEthereumEIP(t *testing.T) {
	input := `---
eip: 1559
title: Fee market change for ETH 1.0 chain
status: Final
type: Standards Track
category: Core
requires: 2718, 2930
superseded-by: 9999
---

## Simple Summary
Fixed-per-block fee market.

## Abstract
Introduces [EIP-2718](./eip-2718.md) and references EIP-4844 in prose.
`

	doc := ParseDocument("EIPS/eip-1559.md", input)

	if doc.ID != "eip-1559" {
		t.Fatalf("expected ID eip-1559, got %q", doc.ID)
	}
	if doc.Title != "Fee market change for ETH 1.0 chain" {
		t.Fatalf("unexpected title: %q", doc.Title)
	}
	if doc.Status != "final" {
		t.Fatalf("expected normalized lowercase status 'final', got %q", doc.Status)
	}
	if doc.Domain != "Core" {
		t.Fatalf("expected domain 'Core' from category, got %q", doc.Domain)
	}

	hasEdge := func(kind, target string) bool {
		for _, e := range doc.Edges {
			if e.Kind == kind && e.Target == target {
				return true
			}
		}
		return false
	}
	for _, want := range []struct{ kind, target string }{
		{"requires", "eip-2718"},
		{"requires", "eip-2930"},
		{"superseded_by", "eip-9999"},
		{"mdlink", "EIPS/eip-2718.md"},
		{"citation", "eip-4844"},
	} {
		if !hasEdge(want.kind, want.target) {
			t.Errorf("missing edge (%s -> %s); got %+v", want.kind, want.target, doc.Edges)
		}
	}
}

func TestParseFrontmatterlessRustRFC(t *testing.T) {
	input := `- Start Date: 2014-03-11
- RFC PR: [rust-lang/rfcs#1](https://github.com/rust-lang/rfcs/pull/1)

## Summary
Makes struct fields private by default, refining RFC 1214.

## Motivation
Strong encapsulation boundaries.
`

	doc := ParseDocument("text/0001-private-fields.md", input)

	if doc.ID != "rfc-0001" {
		t.Fatalf("expected ID rfc-0001 from RFC filename, got %q", doc.ID)
	}
	if doc.Status != "" {
		t.Fatalf("expected empty status for frontmatterless doc, got %q", doc.Status)
	}
	if len(doc.Sections) < 2 {
		t.Fatalf("expected at least 2 sections, got %d", len(doc.Sections))
	}
	foundCitation := false
	for _, e := range doc.Edges {
		if e.Kind == "citation" && e.Target == "rfc-1214" {
			foundCitation = true
		}
	}
	if !foundCitation {
		t.Errorf("expected citation edge to rfc-1214; got %+v", doc.Edges)
	}
}

func TestParseRustRFCAtTextRootAndIgnoreOutOfRootLinks(t *testing.T) {
	input := `## Summary
Extends [RFC 2394] and links to [License](../LICENSE.md).
`
	doc := ParseDocument("3668-async-closures.md", input)
	if doc.ID != "rfc-3668" {
		t.Fatalf("expected ID rfc-3668 even without text/ prefix, got %q", doc.ID)
	}
	for _, e := range doc.Edges {
		if e.Kind == "mdlink" && e.Target == "../LICENSE.md" {
			t.Fatalf("expected out-of-root relative link ../LICENSE.md to be ignored; got %+v", doc.Edges)
		}
	}
}
