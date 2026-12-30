#!/usr/bin/env bash
# Verify packaged archives, checksums, binary metadata and installed Payout 17 recovery.
set -euo pipefail

dir=${1:?expected archive directory}
version=${2:?expected version or snapshot}
commit=${3:-$(git rev-parse HEAD)}

if [[ ! -d $dir ]]; then
  echo "Archive directory not found: $dir" >&2
  exit 1
fi

(
  cd "$dir"
  shasum -a 256 -c checksums.txt
)

expected_archives=(
  "alnico_${version}_linux_amd64.tar.gz"
  "alnico_${version}_linux_arm64.tar.gz"
  "alnico_${version}_darwin_amd64.tar.gz"
  "alnico_${version}_darwin_arm64.tar.gz"
)

actual_count=0
for path in "$dir"/*.tar.gz; do
  [[ -e $path ]] || continue
  actual_count=$((actual_count + 1))
done
if [[ $actual_count -ne ${#expected_archives[@]} ]]; then
  echo "Expected ${#expected_archives[@]} archives in $dir, found $actual_count" >&2
  exit 1
fi

stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT

host_os=$(go env GOOS)
host_arch=$(go env GOARCH)
host_archive=""

for archive in "${expected_archives[@]}"; do
  path="$dir/$archive"
  if [[ ! -f $path ]]; then
    echo "Missing archive: $path" >&2
    exit 1
  fi
  # Extract os and arch from alnico_<version>_<os>_<arch>.tar.gz.
  rest=${archive#"alnico_${version}_"}
  rest=${rest%.tar.gz}
  os=${rest%_*}
  arch=${rest#*_}

  listing=$(tar -tzf "$path")
  for required in alnico README.md LICENSE db/001_recovery.sql db/002_cursor_expiry.sql docs/reference.md docs/support.md docs/upgrade.md testdata/payout-17/request.json testdata/stripe/request.json; do
    if ! grep -Fxq "$required" <<<"$listing"; then
      echo "$archive: missing $required" >&2
      exit 1
    fi
  done
  if grep -Eq '(^/|^\.\./|/\.\./)' <<<"$listing"; then
    echo "$archive: unsafe archive member path" >&2
    exit 1
  fi

  work="$stage/${os}_${arch}"
  mkdir -p "$work"
  tar -xzf "$path" -C "$work" alnico

  meta=$(go version -m "$work/alnico")
  grep -Fq "path	github.com/living-metal/alnico/cmd/alnico" <<<"$meta"
  grep -Fq "GOOS=${os}" <<<"$meta"
  grep -Fq "GOARCH=${arch}" <<<"$meta"
  grep -Fq "CGO_ENABLED=0" <<<"$meta"
  grep -Fq -- "-trimpath=true" <<<"$meta"

  if [[ $os == "$host_os" && $arch == "$host_arch" ]]; then
    host_archive=$path
    got_version=$("$work/alnico" version)
    want_version="alnico ${version} (${commit})"
    if [[ $got_version != "$want_version" ]]; then
      echo "$archive: expected version '$want_version', got '$got_version'" >&2
      exit 1
    fi
    got_flag=$("$work/alnico" --version)
    if [[ $got_flag != "$want_version" ]]; then
      echo "$archive: expected --version '$want_version', got '$got_flag'" >&2
      exit 1
    fi
    help_out=$("$work/alnico" help)
    grep -Fq "Usage: alnico" <<<"$help_out"
    status=0
    "$work/alnico" --unknown >/dev/null 2>&1 || status=$?
    if [[ $status -ne 2 ]]; then
      echo "$archive: expected exit 2 for unknown flag, got $status" >&2
      exit 1
    fi
  fi
done

if [[ -z $host_archive ]]; then
  echo "No archive matches host platform ${host_os}/${host_arch}" >&2
  exit 1
fi

./scripts/demo.sh "$host_archive"
echo "PASS  Verified 4 archives, checksums, binary metadata and installed Payout 17 recovery"
