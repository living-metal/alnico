#!/usr/bin/env bash
set -euo pipefail
export LC_ALL=C

types='feat|fix|docs|chore|refactor|test|ci|perf|security|build|revert'
title="^($types)(\\([a-z0-9._-]+\\))?!?: [^[:space:]].*$"
branch="^($types|release|epic)/[a-z0-9]+([.-][a-z0-9]+)*$"

if [[ ! $1 =~ $title ]]; then
  echo "Use a Conventional Commit title, e.g. fix(sync): retain the last safe cursor" >&2
  exit 1
fi
if [[ ! $2 =~ $branch && ! $2 =~ ^(dependabot|renovate)/.+$ ]]; then
  echo "Use a lowercase type/slug branch, e.g. fix/12-retain-cursor" >&2
  exit 1
fi
