#!/usr/bin/env bash
set -euo pipefail

version=${1:?expected snapshot or a release tag}
python3 -B scripts/release.py package "$version"

commit=$(git rev-parse HEAD)
out="dist/$version"
mkdir -p "$out"
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
# Ship only tracked setup files. Never package local operator snapshots.
git archive HEAD -- db testdata/payout-17 testdata/stripe docs/support.md docs/upgrade.md | tar -xf - -C "$stage"
cp README.md LICENSE "$stage/"
for os in linux darwin; do
  for arch in amd64 arm64; do
    CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath \
      -ldflags "-s -w -X main.version=$version -X main.commit=$commit" \
      -o "$stage/alnico" ./cmd/alnico
    tar -czf "$out/alnico_${version}_${os}_${arch}.tar.gz" -C "$stage" alnico README.md LICENSE db testdata docs/support.md docs/upgrade.md
  done
done

cd "$out"
shasum -a 256 alnico_"${version}"_*.tar.gz > checksums.txt
if [[ $version != snapshot ]]; then
  cp ../evidence/{restart,compatibility}.json .
  shasum -a 256 restart.json compatibility.json >> checksums.txt
fi
shasum -a 256 -c checksums.txt
