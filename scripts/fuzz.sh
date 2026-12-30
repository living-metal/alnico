#!/usr/bin/env bash
set -euo pipefail

fuzztime=${1:-5s}
if [[ ! $fuzztime =~ ^[1-9][0-9]*(s|m)$ ]]; then
  echo "Expected fuzz duration like 5s or 1m, got: $fuzztime" >&2
  exit 1
fi

found=0
while IFS= read -r pkg; do
  targets=$(go test -list '^Fuzz' "$pkg" | grep '^Fuzz' || true)
  for target in $targets; do
    found=$((found + 1))
    echo "==> $pkg $target ($fuzztime)"
    go test -count=1 -run='^$' -fuzz="^${target}$" -fuzztime="$fuzztime" "$pkg"
  done
done < <(go list ./...)

if [[ $found -eq 0 ]]; then
  echo "No Go fuzz targets found" >&2
  exit 1
fi
echo "PASS  $found fuzz target(s) ran for $fuzztime each"
