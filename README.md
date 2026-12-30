[![CI](https://github.com/tgr-wjya/strata/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/tgr-wjya/strata/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/tgr-wjya/strata?sort=semver)](https://github.com/tgr-wjya/strata/releases)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

# strata

a small, fast cli and mcp server in go that helps ai agents read large folders of markdown docs without drowning in them — and without needing an api key.

if you keep lots of interconnected markdown in git (specs, rfcs, architecture decisions, policies, or a dense worldbuilding wiki), agents usually fail in two annoying ways: they either blow up their context window reading huge files, or search pulls up outdated/withdrawn drafts that contradict your current canon.

`strata` reads the structure you already put in your markdown (frontmatter statuses, links, headings, citations), indexes it locally in about a second, and packs just the relevant, up-to-date sections into a fixed token budget.

## how it compares

| approach | api key needed? | knows `final` vs `withdrawn`? | pulls linked dependencies? | rebuild speed (1,000+ docs) |
| --- | --- | --- | --- | --- |
| raw files / `grep` | no | no | no | instant (but bloats context) |
| naive bm25 / vector rag | usually (for embeddings) | no | no (`0/8` in eval) | seconds to minutes |
| llm graphrag (e.g. graphify) | yes (burns tokens + rate limits) | guesses from prose | probabilistic | minutes |
| **strata** | **no ($0, offline)** | **yes (skips dead docs)** | **yes (`8/8` in eval)** | **~1.3s local** |

## benchmark

tested locally on **1,659 real public markdown specs** (~4.32M tokens combined): `ethereum/EIPs` (1,002 specs) and `rust-lang/rfcs` (657 rfcs with zero frontmatter), running 20 everyday developer queries ([bench/eval_cases.json](bench/eval_cases.json)) against a strict 2,000-token budget.

![strata vs naive search benchmark](assets/benchmark.svg)

reproduce the exact numbers yourself:

```sh
./bench/fetch.sh
go run ./bench/eval --budget 2000
```

## this tool is not for you if...

`strata` relies on exact keywords and explicit links/statuses. it is **not** a magic replacement for every search tool:

- **you need fuzzy synonym search over messy prose.** if you search `"gasless wallet"` and your docs only say `"sponsored frames"` with no shared words or aliases, keyword search will miss it unless the agent checks `strata atlas` first.
- **your files are pdfs, images, slides, or chat logs.** `strata` only indexes git-tracked markdown.
- **you only have 5–10 small markdown files.** just let the agent read them directly.

## install

via `go install`:

```sh
go install github.com/tgr-wjya/strata/cmd/strata@latest
```

or download prebuilt static binaries (`linux`/`darwin`/`windows`, `amd64`/`arm64`) from [github releases](https://github.com/tgr-wjya/strata/releases), or build from source:

```sh
git clone https://github.com/tgr-wjya/strata.git
cd strata
CGO_ENABLED=0 go build -o strata ./cmd/strata
```

## quickstart

```sh
# 1. see a compact map of the whole folder
strata atlas --root ./docs

# 2. pack the most authoritative sections into a strict 2,000-token budget
strata pack --root ./docs --budget 2000 "base fee burn gas market"

# 3. see what other docs break if you edit one file
strata affected --root ./docs --depth 2 eip-1559

# 4. find how two docs connect
strata path --root ./docs rfc-3668 rfc-2394

# 5. check your git diff to see which downstream docs are impacted
strata diff-check --root ./docs
```

## commands

| command | what it does |
| --- | --- |
| `strata index` | builds or rebuilds the local `.strata.db` sqlite index |
| `strata atlas` | prints a short overview of all docs grouped by folder/domain |
| `strata pack <query>` | packs up-to-date sections + required parent docs inside `--budget` tokens |
| `strata affected <doc>` | lists every doc linked to or depending on `<doc>` |
| `strata path <a> <b>` | finds the shortest link chain between two docs |
| `strata search <query>` | searches by section heading and returns exact `file:line` ranges |
| `strata diff-check` | checks `git diff` hunks, flags status flips, and lists impacted downstream docs |
| `strata mcp` | runs a local stdio mcp server for claude code, cursor, codex, or antigravity |

## using with ai agents (mcp)

point any mcp-compatible agent at the binary — no api keys or background services needed:

```json
{
  "mcpServers": {
    "strata": {
      "command": "/path/to/strata",
      "args": ["mcp", "--root", "/path/to/your/docs"]
    }
  }
}
```

this gives the agent five tools: `strata_atlas`, `strata_pack`, `strata_affected`, `strata_search`, and `strata_diff_check`.

## find me

[portfolio](https://tegarwk.dev) · [linkedin](https://linkedin.com/in/tegar-wijaya-kusuma-591a881b9) · [email](mailto:tgrwjya6371@gmail.com)

---
made with ◉‿◉
