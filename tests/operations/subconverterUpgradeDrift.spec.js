import { chmod, mkdir, mkdtemp, readFile, rm, writeFile } from 'node:fs/promises';
import { spawnSync } from 'node:child_process';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterEach, describe, expect, it } from 'vitest';

const repositoryRoot = new URL('../../', import.meta.url);
const temporaryDirectories = [];
const imageDigest = 'sha256:e2dc3ec6de26e5a1b239157639cc0f7f208fc3db38789c46e417d04201dda698';
const image = `ghcr.io/aethersailor/subconverter-extended:v1.11.12@${imageDigest}`;
const imageTemplateDigest = 'a'.repeat(64);
const driftingVolumeDigest = 'c'.repeat(64);

const normalizeComposeSnapshot = (log) => log.replace(
  /--env-file \S*subweb-(?:env|upgrade-env)\.[^ ]+/gu,
  '--env-file <private-snapshot>',
);

const makeFixture = async ({ volumeDigest }) => {
  const root = await mkdtemp(join(tmpdir(), 'subweb-subconverter-upgrade-'));
  temporaryDirectories.push(root);
  await mkdir(join(root, 'scripts/lib'), { recursive: true });
  await mkdir(join(root, 'deploy'), { recursive: true });
  await writeFile(join(root, '.env'), 'SHORT_LINKS_ENABLED=true\n', { mode: 0o600 });
  await writeFile(
    join(root, 'deploy/versions.lock.json'),
    await readFile(new URL('deploy/versions.lock.json', repositoryRoot), 'utf8'),
  );
  await writeFile(join(root, 'scripts/subweb.sh'), await readFile(new URL('scripts/subweb.sh', repositoryRoot), 'utf8'));
  await writeFile(join(root, 'scripts/lib/path-lock.sh'), await readFile(new URL('scripts/lib/path-lock.sh', repositoryRoot), 'utf8'));
  await writeFile(
    join(root, 'scripts/lib/docker-environment.sh'),
    await readFile(new URL('scripts/lib/docker-environment.sh', repositoryRoot), 'utf8'),
  );
  await chmod(join(root, 'scripts/subweb.sh'), 0o755);
  await writeFile(
    join(root, 'scripts/runtime-image-contract.mjs'),
    await readFile(new URL('scripts/runtime-image-contract.mjs', repositoryRoot), 'utf8'),
  );
  await writeFile(
    join(root, 'scripts/verify-version-locks.mjs'),
    await readFile(new URL('scripts/verify-version-locks.mjs', repositoryRoot), 'utf8'),
  );
  await writeFile(
    join(root, 'scripts/verify-subconverter-runtime.sh'),
    await readFile(new URL('scripts/verify-subconverter-runtime.sh', repositoryRoot), 'utf8'),
  );
  await chmod(join(root, 'scripts/verify-subconverter-runtime.sh'), 0o755);
  await writeFile(
    join(root, 'scripts/validate-compose.sh'),
    '#!/bin/sh\nset -eu\nprintf "validate\\n" >> "$DOCKER_LOG"\ncp "$SUBWEB_ENV_FILE" "$DOCKER_CONFIG/upgrade.env"\n',
  );
  await chmod(join(root, 'scripts/validate-compose.sh'), 0o755);

  const bin = join(root, 'bin');
  await mkdir(bin);
  await writeFile(join(bin, 'docker'), `#!/bin/sh
set -eu
printf '%s\\n' "$*" >> "$DOCKER_CONFIG/docker.log"
  if [ "$1" = compose ] && [ "$2" = version ]; then exit 0; fi
  if [ "$1" = compose ]; then
    [ -z "\${COMPOSE_PROJECT_NAME-}" ] && [ -z "\${APP_DOMAIN-}" ] && [ -z "\${API_URL-}" ] || exit 65
  fi
  if [ "$1" = compose ] && printf '%s' "$*" | grep -q ' config --services'; then
    case "$*" in
      *compose.disabled-short-links.yaml*) printf 'gateway\nsubconverter\n' ;;
      *) printf 'gateway\nlinkvirel\nredis\nsubconverter\n' ;;
    esac
    exit 0
  fi
  if [ "$1" = run ]; then
  printf '%s\\n' '${imageTemplateDigest}'
  exit 0
fi
[ "$1" = compose ] || exit 64
shift
[ "$1" = --env-file ] || exit 64
shift 2
compose_file=common
if [ "$1" = -f ]; then
  compose_file=$2
  shift 2
fi
case "$compose_file:$*" in
  'compose.yaml:pull gateway linkvirel redis subconverter') exit 0 ;;
  'compose.yaml:up -d --no-build --pull never --remove-orphans --wait') exit 0 ;;
  'common:config --format json') [ "\${COMPOSE_FILE-}" = compose.yaml ] && printf '{"services":{"subconverter":{"image":"${image}"}}}\\n' ;;
  'common:ps -q subconverter') [ "\${COMPOSE_FILE-}" = compose.yaml ] && printf 'container-id\\n' ;;
  'common:exec -T subconverter sh -eu -c'*) [ "\${COMPOSE_FILE-}" = compose.yaml ] && printf '%s\\n' '${volumeDigest}' ;;
  *) exit 64 ;;
esac
`);
  await chmod(join(bin, 'docker'), 0o755);
  return root;
};

const runUpgrade = (root, environment = {}) => {
  const env = {
    ...process.env,
    PATH: `${join(root, 'bin')}:${process.env.PATH}`,
    DOCKER_LOG: join(root, 'docker.log'),
    DOCKER_CONFIG: root,
    ...environment,
  };
  delete env.SUBWEB_IMAGE;
  return spawnSync('sh', [join(root, 'scripts/subweb.sh'), 'upgrade'], { cwd: root, encoding: 'utf8', env });
};

afterEach(async () => {
  await Promise.all(temporaryDirectories.splice(0).map((root) => rm(root, { recursive: true, force: true })));
});

describe('SubConverter upgrade runtime volume gate', () => {
  it('pulls, starts, and then verifies the runtime volume against the resolved image', async () => {
    const root = await makeFixture({ volumeDigest: imageTemplateDigest });

    const result = runUpgrade(root);

    expect(result.status, result.stderr).toBe(0);
    const log = normalizeComposeSnapshot(await readFile(join(root, 'docker.log'), 'utf8'));
    expect(log).toContain('compose --env-file <private-snapshot> -f compose.yaml pull gateway linkvirel redis subconverter\n');
    expect(log).toContain('compose --env-file <private-snapshot> -f compose.yaml up -d --no-build --pull never --remove-orphans --wait\n');
    expect(log).toContain('compose --env-file <private-snapshot> config --format json\n');
    expect(log).toContain('compose --env-file <private-snapshot> ps -q subconverter\n');
    expect(log).toContain('compose --env-file <private-snapshot> exec -T subconverter sh -eu -c');
  }, 30_000);

  it('runs the runtime verifier inside the selected, sanitized Compose environment', async () => {
    const root = await makeFixture({ volumeDigest: imageTemplateDigest });

    const result = runUpgrade(root, {
      COMPOSE_PROJECT_NAME: 'attacker-project',
      APP_DOMAIN: 'attacker.example',
      API_URL: 'https://attacker.example/sub',
    });

    expect(result.status, `${result.stdout}\n${result.stderr}`).toBe(0);
  });

  it('writes newline-terminated locked runtime image assignments to the upgrade environment', async () => {
    const root = await makeFixture({ volumeDigest: imageTemplateDigest });

    const result = runUpgrade(root);

    expect(result.status, `${result.stdout}\n${result.stderr}`).toBe(0);
    const upgradeEnvironment = await readFile(join(root, 'upgrade.env'), 'utf8');
    expect(upgradeEnvironment).toMatch(/SUBCONVERTER_IMAGE=[^\n]+\n$/u);
    expect(upgradeEnvironment).not.toContain('\\n');
  });

  it('fails the upgrade with remediation when the volume keeps the previous image content', async () => {
    const root = await makeFixture({ volumeDigest: driftingVolumeDigest });

    const result = runUpgrade(root);

    expect(result.status).not.toBe(0);
    expect(result.stderr).toContain('SubConverter upgrade is incomplete');
    expect(result.stderr).toContain('docker volume rm subweb_subconverter-runtime');
    expect(result.stderr).toContain('./scripts/subweb.sh up');
    // The check must not modify the volume or stop the stack on its own.
    const log = await readFile(join(root, 'docker.log'), 'utf8');
    expect(log).not.toContain('compose -f compose.yaml down');
    expect(log).not.toContain('volume rm');
  });
});
