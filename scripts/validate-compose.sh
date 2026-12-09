#!/bin/sh
set -eu

script_directory=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd -P)
project_root=$(CDPATH='' cd -- "$script_directory/.." && pwd -P)

cd "$project_root"
node "$script_directory/verify-production-readiness.mjs"
node "$script_directory/verify-production-readiness.mjs" --short-links-disabled
node "$script_directory/verify-production-readiness.mjs" --managed
printf '%s\n' 'Compose validation passed for all layered profiles.'
