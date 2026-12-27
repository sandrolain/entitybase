#!/usr/bin/env bash
# Checks that a tag can be released and prints the outputs of the workflow.
#   version.sh v1.0.0
# The Go tool has already checked the form of the version.
set -euo pipefail

tag="${1:?tag}"
main="${MAIN_REF:-origin/main}"
if ! git merge-base --is-ancestor "$tag^{commit}" "$main"; then
  echo "the commit of $tag is not in $main" >&2
  exit 1
fi
version="${tag#v}"
prerelease=false
latest=false
if [[ "$version" == *-* ]]; then
  prerelease=true
elif [ "$(git tag --list 'v*' | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' | sort -V | tail -n 1)" = "$tag" ]; then
  latest=true
fi
printf 'version=%s\nprerelease=%s\nlatest=%s\n' "$version" "$prerelease" "$latest"
