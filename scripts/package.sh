#!/usr/bin/env bash
set -euo pipefail

version=${1:?expected snapshot or a release tag}
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
commit=$(python3 -B scripts/release.py package "$version" "$stage")
out="dist/$version"
mkdir -p "$out"
# Ship only tracked setup files. Never package local operator snapshots.
git archive "$commit" -- db testdata/payout-17 testdata/stripe docs/reference.md docs/support.md docs/upgrade.md | tar -xf - -C "$stage"
source_dir=.
if [[ $version == snapshot ]]; then
  cp README.md LICENSE "$stage/"
else
  git archive "$commit" -- README.md LICENSE cmd internal go.mod go.sum | tar -xf - -C "$stage"
  source_dir=$stage
fi
for os in linux darwin; do
  for arch in amd64 arm64; do
    CGO_ENABLED=0 GOOS=$os GOARCH=$arch go -C "$source_dir" build -trimpath \
      -ldflags "-s -w -X main.version=$version -X main.commit=$commit" \
      -o "$stage/alnico" ./cmd/alnico
    tar -czf "$out/alnico_${version}_${os}_${arch}.tar.gz" -C "$stage" alnico README.md LICENSE db testdata docs/reference.md docs/support.md docs/upgrade.md
  done
done

cd "$out"
shasum -a 256 alnico_"${version}"_{linux,darwin}_{amd64,arm64}.tar.gz > checksums.txt
if [[ $version != snapshot ]]; then
  cp "$stage"/{restart,compatibility}.json .
  shasum -a 256 restart.json compatibility.json >> checksums.txt
fi
shasum -a 256 -c checksums.txt
