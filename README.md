[![CI](https://github.com/tgr-wjya/strata/actions/workflows/ci.yml/badge.svg)](https://github.com/tgr-wjya/strata/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/tgr-wjya/strata?sort=semver)](https://github.com/tgr-wjya/strata/releases)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

# strata

Zero-API-key **canonical knowledge compiler**, **authority-aware context packer**, **hunk-aware git-diff blast-radius checker**, and **local MCP server** for dense, interconnected Markdown corpora.

Built in pure Go (`CGO_ENABLED=0`) with embedded SQLite FTS5 (`modernc.org/sqlite`) — single static binary, zero external runtimes, zero LLM indexing costs.

---

## This Tool Is NOT For You If...

Be clear about the tradeoff up front. `strata` uses deterministic lexical search (BM25/FTS5) + explicit structural graphs (frontmatter, links, citations). It is **not** a drop-in replacement for dense vector search everywhere:

- **You need fuzzy semantic / pure-synonym search over unstructured prose.** If a user queries `"gasless wallet UX"` and your docs only say `"sponsored transaction frames"` with no shared terms or aliases, pure lexical retrieval will miss it unless the agent inspects `strata_atlas` first or you pair it with embeddings.
- **Your corpus is PDFs, scanned images, slide decks, or chat logs.** `strata` is built specifically for Git-tracked Markdown.
- **You have 5 flat Markdown files with no cross-references or lifecycle statuses.** Just read the files directly or use `ripgrep`.

**Where `strata` wins:** large, living, versioned Markdown repositories where **authority, supersession, and explicit dependencies matter** — engineering RFCs, Ethereum EIPs, Architecture Decision Records (ADRs), internal compliance/security policies, and dense worldbuilding/lore bibles.

---

## Why `strata` Exists

Dense Markdown repositories break both standard LLM retrieval setups:

- **Naive RAG / BM25 Chunking** treats a `Withdrawn` draft identically to a `Final` specification, chops tables mid-clause, and has **0% awareness of explicit dependencies** (`requires:`, `related:`, `[[WikiLinks]]`).
- **LLM-Extracted GraphRAG** burns API keys, hits rate limits, hallucinates edges, and goes stale after every edit just to probabilistically guess relationships you already wrote explicitly in frontmatter and links.

`strata` compiles the deterministic structure already in Git (YAML frontmatter, Markdown heading AST, relative links, wikilinks, and EIP/RFC/PEP citations) into a local SQLite FTS5 + graph index in ~1.3s and exposes it via CLI and stdio **Model Context Protocol (MCP)**.

---

## Head-to-Head Benchmark (Naive BM25 vs. `strata`)

Reproducible locally on **1,659 real public Markdown specs (~4.32M tokens combined)** via `./bench/fetch.sh` and `go run ./bench/eval --budget 2000`.

- **Corpora:** `ethereum/EIPs` (CC0-1.0: 1,002 specs, 10,441 sections, 4,764 edges, ~1.96M tokens; **1.28s** cold index) + `rust-lang/rfcs` (Apache-2.0, zero frontmatter: 657 RFCs, 10,137 sections, 346 edges, ~2.37M tokens; **1.46s** cold index).
- **Eval:** 20 real developer queries ([bench/eval_cases.json](bench/eval_cases.json)) at a strict **2,000-token budget**, comparing **Naive BM25 Section Chunking** (same FTS5 engine, no authority weighting, no withdrawn filtering, no dependency pull-in) vs. **`strata` Pack**:

| Metric (20 queries, `--budget 2000`) | Naive BM25 Chunk | `strata` Pack |
|---|---:|---:|
| **Target Recall@Budget** | 20/20 (100.0%) | **20/20 (100.0%)** |
| **Top-1 Exact Authoritative Hit** | 19/20 (95.0%) | **20/20 (100.0%)** |
| **Required-Dep Coverage (`requires:`)** | 0/8 (0.0%) | **8/8 (100.0%)** |
| **Deprecated / Withdrawn Pollution** | 1.96% (708 tok) | **0.00% (0 tok)** |
| **Total Stale (`+Stagnant`) Pollution** | 3.33% (1,206 tok) | **2.31% (802 tok)** |
| **Mean Query Latency** | 13.80 ms | **20.63 ms** |

*(Example on `ethereum/EIPs`: querying `"account abstraction"` packs `Final` `eip-7702` while automatically filtering out 5 `withdrawn` traps including `eip-3074` and `eip-2938`; querying `"base fee burn gas market"` packs `Final` `eip-1559` and automatically pulls in its required parent specs `eip-2718` and `eip-2930`.)*

---

## Install & Quickstart

Via `go install`:

```bash
go install github.com/tgr-wjya/strata/cmd/strata@latest
```

Or download prebuilt static binaries (`linux`/`darwin`/`windows`, `amd64`/`arm64`) from [GitHub Releases](https://github.com/tgr-wjya/strata/releases), or build from source:

```bash
git clone https://github.com/tgr-wjya/strata.git
cd strata
go test ./...
CGO_ENABLED=0 go build -o strata ./cmd/strata

# Fetch public benchmark corpora & reproduce the eval
./bench/fetch.sh
go run ./bench/eval --budget 2000

# Index & pack authority-aware context within a strict token budget
./strata index --root .bench-corpora/EIPs/EIPS
./strata pack  --root .bench-corpora/EIPs/EIPS --budget 2000 "account abstraction EOA set code"
./strata pack  --root .bench-corpora/EIPs/EIPS --budget 2000 "base fee burn gas market"

# Traverse graph blast radius & shortest paths
./strata affected --root .bench-corpora/EIPs/EIPS --depth 1 eip-1559
./strata path     --root .bench-corpora/rust-rfcs/text rfc-3668 rfc-2394

# Hunk- & status-aware git-diff blast-radius check for PRs/CI
./strata diff-check --root /path/to/docs-repo
./strata diff-check --root /path/to/docs-repo --base main..HEAD
```

---

## MCP Server Mode (Claude Code, Cursor, Codex, Antigravity)

Run `strata mcp --root /path/to/your/markdown-repo` over stdio JSON-RPC 2.0. Exposes five tools:

- `strata_atlas` — compact authority-sorted domain map of the corpus
- `strata_pack` — authority-aware, token-budgeted context packing with 1-hop dependency pull-in and withdrawn/superseded filtering
- `strata_affected` — multi-hop bidirectional graph impact
- `strata_search` — BM25 section-level full-text search with exact `path:Lstart-Lend` ranges
- `strata_diff_check` — hunk-aware git-diff downstream impact & status-flip warnings

```json
{
  "mcpServers": {
    "strata": {
      "command": "/path/to/strata",
      "args": ["mcp", "--root", "/path/to/your/repo"]
    }
  }
}
```

---

## Architecture

```text
cmd/strata/main.go         CLI entrypoint (index, atlas, pack, affected, path, search, diff-check, mcp)
internal/parser/           Zero-dep YAML frontmatter, Markdown heading AST, wikilink/mdlink/spec citation parser
internal/store/            Pure-Go SQLite FTS5 + edge store with incremental SHA-256 fingerprint auto-refresh
internal/engine/           Authority tiers, phrase/title-boosted knapsack packer, BFS graph, hunk-aware diff-check
internal/mcp/              Stdio JSON-RPC 2.0 Model Context Protocol server
bench/fetch.sh             Reproducible shallow-clone fetcher for ethereum/EIPs & rust-lang/rfcs
bench/eval/                Head-to-head Naive BM25 vs. strata evaluation harness (20 real queries)
```
