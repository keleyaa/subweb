#!/usr/bin/env bash
set -euo pipefail
if [[ $# != 2 || ! $1 =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z][0-9A-Za-z.-]*)?$ || ! $2 =~ ^[a-z0-9][a-z0-9._/-]*$ ]]; then
  echo 'usage: release-tags.sh VERSION LOWERCASE_REPOSITORY' >&2
  exit 2
fi
version=$1
repository=$2
prerelease=false
if [[ $version == *-* ]]; then prerelease=true; fi
printf 'prerelease=%s\n' "$prerelease"
printf 'tags<<SUBWEB_TAGS\n'
printf 'ghcr.io/%s:%s\n' "$repository" "$version"
if [[ $prerelease == false ]]; then printf 'ghcr.io/%s:latest\n' "$repository"; fi
printf 'SUBWEB_TAGS\n'
