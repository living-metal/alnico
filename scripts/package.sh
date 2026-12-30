#!/usr/bin/env bash
set -euo pipefail

version=${1:?expected snapshot or a vX.Y.Z release tag}
if [[ $version != snapshot && ! $version =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]]; then
  echo "Expected snapshot or a stable vX.Y.Z release tag" >&2
  exit 1
fi

commit=$(git rev-parse HEAD)
out="dist/$version"
mkdir -p "$out"
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
# Ship only tracked setup files. Never package local operator snapshots.
git archive HEAD -- db testdata/payout-17 testdata/stripe docs/support.md | tar -xf - -C "$stage"
cp README.md LICENSE "$stage/"
for os in linux darwin; do
  for arch in amd64 arm64; do
    CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath \
      -ldflags "-s -w -X main.version=$version -X main.commit=$commit" \
      -o "$stage/alnico" ./cmd/alnico
    tar -czf "$out/alnico_${version}_${os}_${arch}.tar.gz" -C "$stage" alnico README.md LICENSE db testdata docs/support.md
  done
done

cd "$out"
shasum -a 256 alnico_"${version}"_*.tar.gz > checksums.txt
shasum -a 256 -c checksums.txt
