#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OUT_DIR="${ROOT_DIR}/.bench-corpora"
mkdir -p "${OUT_DIR}"

clone_if_missing() {
  local repo="$1"
  local target="${OUT_DIR}/$2"
  if [[ -d "${target}/.git" ]]; then
    echo "Already present: ${target}"
    return
  fi
  echo "Cloning ${repo} -> ${target} (shallow)..."
  git clone --depth=1 "https://github.com/${repo}.git" "${target}"
}

clone_if_missing "ethereum/EIPs" "EIPs"
clone_if_missing "rust-lang/rfcs" "rust-rfcs"
echo "Done. Benchmark corpora ready in ${OUT_DIR}."
