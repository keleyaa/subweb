#!/bin/sh
set -eu

SCRIPT_DIRECTORY=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd -P)
PROJECT_DIRECTORY=$(CDPATH='' cd -- "$SCRIPT_DIRECTORY/.." && pwd -P)
cd "$PROJECT_DIRECTORY"

VERSION_LOCK_FILE=$PROJECT_DIRECTORY/deploy/versions.lock.json
export VERSION_LOCK_FILE

runtime_image_env=$(node scripts/runtime-image-contract.mjs env)
unset LINKVIREL_IMAGE REDIS_IMAGE SUBCONVERTER_IMAGE
while IFS='=' read -r name value; do
  case "$name" in
    LINKVIREL_IMAGE|REDIS_IMAGE|SUBCONVERTER_IMAGE)
      export "$name=$value"
      ;;
    *)
      printf '%s\n' "release verification error: unexpected runtime image variable: $name" >&2
      exit 1
      ;;
  esac
done <<EOF
$runtime_image_env
EOF
: "${LINKVIREL_IMAGE:?Runtime image contract did not provide LINKVIREL_IMAGE}"
: "${REDIS_IMAGE:?Runtime image contract did not provide REDIS_IMAGE}"
: "${SUBCONVERTER_IMAGE:?Runtime image contract did not provide SUBCONVERTER_IMAGE}"

stage() {
  name=$1
  shift
  printf 'release verification stage=%s\n' "$name"
  "$@"
}

stage install npm ci
stage audit npm audit --audit-level=moderate
stage go-quality sh -c 'cd services/gateway && go test -race -count=1 ./... && go vet ./... && go build ./cmd/gateway ./cmd/subwebctl && rm -f gateway subwebctl'
stage quality npm run verify:ci
stage integration npm run verify:integration
stage local npm run verify:local
stage browser npm run test:e2e
stage locks npm run verify:locks
stage runtime-image-provenance node scripts/runtime-image-contract.mjs verify --lock "$VERSION_LOCK_FILE"
stage production-readiness node scripts/verify-production-readiness.mjs
stage compose npm run verify:compose
stage documentation npm run verify:docs
stage gateway-image docker build --file Dockerfile --tag subweb:release-check .
stage subconverter-image docker build --file Dockerfile.subconverter --tag subweb-subconverter:release-check .
stage image-security ./scripts/verify-image-security.sh subweb:release-check
stage image-security-subconverter ./scripts/verify-image-security.sh --ignorefile .trivyignore.subconverter subweb-subconverter:release-check
stage image-security-linkvirel ./scripts/verify-image-security.sh "$LINKVIREL_IMAGE"
stage image-security-redis ./scripts/verify-image-security.sh --ignorefile .trivyignore.redis "$REDIS_IMAGE"
stage evidence node scripts/verify-evidence.mjs

printf '%s\n' 'release verification=passed'
