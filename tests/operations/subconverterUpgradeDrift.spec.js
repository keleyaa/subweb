import { chmod, mkdir, mkdtemp, readFile, rm, stat, writeFile } from 'node:fs/promises';
import { spawnSync } from 'node:child_process';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterEach, describe, expect, it } from 'vitest';

const repositoryRoot = new URL('../../', import.meta.url);
const temporaryDirectories = [];
const imageDigest = 'sha256:e2dc3ec6de26e5a1b239157639cc0f7f208fc3db38789c46e417d04201dda698';
const image = `ghcr.io/aethersailor/subconverter-extended:v1.11.12@${imageDigest}`;
const imageTemplateDigest = 'a'.repeat(64);
const previousGateway = `ghcr.io/example/gateway@sha256:${'a'.repeat(64)}`;
const nextGateway = `ghcr.io/example/gateway@sha256:${'b'.repeat(64)}`;
const initialEnvironment = `SHORT_LINKS_ENABLED=true\nSUBWEB_IMAGE=${previousGateway}\nLOG_LEVEL=warn\n`;
const driftingVolumeDigest = 'c'.repeat(64);

const normalizeComposeSnapshot = (log) => log.replace(
  /--env-file \S*(?:subweb-env|\.env\.upgrade)\.[^ ]+/gu,
  '--env-file <private-snapshot>',
);

const makeFixture = async ({ volumeDigest, failStartup = false }) => {
  const root = await mkdtemp(join(tmpdir(), 'subweb-subconverter-upgrade-'));
  temporaryDirectories.push(root);
  await mkdir(join(root, 'scripts/lib'), { recursive: true });
  await mkdir(join(root, 'deploy'), { recursive: true });
  await writeFile(join(root, '.env'), initialEnvironment, { mode: 0o600 });
  await writeFile(
    join(root, 'deploy/versions.lock.json'),
    await readFile(new URL('deploy/versions.lock.json', repositoryRoot), 'utf8'),
  );
  await writeFile(join(root, 'scripts/subweb.sh'), await readFile(new URL('scripts/subweb.sh', repositoryRoot), 'utf8'));
  await writeFile(join(root, 'scripts/lib/path-lock.sh'), await readFile(new URL('scripts/lib/path-lock.sh', repositoryRoot), 'utf8'));
  await writeFile(join(root, 'scripts/lib/config.sh'), await readFile(new URL('scripts/lib/config.sh', repositoryRoot), 'utf8'));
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
  if [ "$1" = run ]; then
  printf '%s\\n' '${imageTemplateDigest}'
  exit 0
fi
[ "$1" = compose ] || exit 64
shift
[ "$1" = --env-file ] || exit 64
env_file=$2
shift 2
compose_file=common
if [ "$1" = -f ]; then
  compose_file=$2
  shift 2
fi
case "$compose_file:$*" in
  'compose.yaml:config --quiet'|'compose.yaml:pull') exit 0 ;;
  'compose.yaml:up -d --no-build --pull never --remove-orphans --wait')
    selected_image=$(sed -n 's/^SUBWEB_IMAGE=//p' "$env_file")
    printf 'gateway=%s\\n' "$selected_image" >> "$DOCKER_CONFIG/applied.log"
    if [ '${failStartup}' = true ] && [ "$selected_image" = '${nextGateway}' ]; then exit 1; fi
    exit 0 ;;
  'common:config --format json') [ "\${COMPOSE_FILE-}" = compose.yaml ] && printf '{"services":{"subconverter":{"image":"${image}"}}}\\n' ;;
  'common:ps -q subconverter') [ "\${COMPOSE_FILE-}" = compose.yaml ] && printf 'container-id\\n' ;;
  'common:exec -T subconverter sh -eu -c'*) [ "\${COMPOSE_FILE-}" = compose.yaml ] && printf '%s\\n' '${volumeDigest}' ;;
  *) exit 64 ;;
esac
`);
  await chmod(join(bin, 'docker'), 0o755);
  return root;
};

const runUpgrade = (root, environment = {}, args = []) => {
  const env = {
    ...process.env,
    PATH: `${join(root, 'bin')}:${process.env.PATH}`,
    DOCKER_LOG: join(root, 'docker.log'),
    DOCKER_CONFIG: root,
    ...environment,
  };
  delete env.SUBWEB_IMAGE;
  return spawnSync('sh', [join(root, 'scripts/subweb.sh'), 'upgrade', ...args], { cwd: root, encoding: 'utf8', env });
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
    expect(log).toContain('compose --env-file <private-snapshot> -f compose.yaml pull\n');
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

    const result = runUpgrade(root, {}, ['--image', nextGateway]);

    expect(result.status, `${result.stdout}\n${result.stderr}`).toBe(0);
    const upgradeEnvironment = await readFile(join(root, 'upgrade.env'), 'utf8');
    expect(upgradeEnvironment).toContain(`SUBCONVERTER_IMAGE=${image}\n`);
    expect(upgradeEnvironment).toContain(`SUBCONVERTER_RUNTIME_SUFFIX=-${imageDigest.slice(7)}\n`);
    expect(upgradeEnvironment).toContain(`SUBWEB_IMAGE=${nextGateway}\n`);
    expect(upgradeEnvironment).toContain('LOG_LEVEL=warn\n');
    expect(upgradeEnvironment).not.toContain(previousGateway);
    expect((await stat(join(root, '.env'))).mode & 0o777).toBe(0o600);
    expect(upgradeEnvironment).not.toContain('\\n');
    expect(await readFile(join(root, '.env'), 'utf8')).toBe(upgradeEnvironment);
  });

  it.each([
    ['startup failure', imageTemplateDigest, true],
    ['runtime volume drift', driftingVolumeDigest, false],
  ])('reapplies the original Compose environment after %s without deleting volumes', async (_reason, volumeDigest, failStartup) => {
    const root = await makeFixture({ volumeDigest, failStartup });

    const result = runUpgrade(root, {}, ['--image', nextGateway]);

    expect(result.status).not.toBe(0);
    expect(result.stderr).toContain('Previous Compose configuration reapplied');
    expect(await readFile(join(root, '.env'), 'utf8')).toBe(initialEnvironment);
    expect(await readFile(join(root, 'applied.log'), 'utf8')).toBe(`gateway=${nextGateway}\ngateway=${previousGateway}\n`);
    const log = await readFile(join(root, 'docker.log'), 'utf8');
    expect(log).not.toContain('volume rm');
    expect(log).not.toMatch(/ down(?: |$)/mu);
  });
});
