import { spawnSync } from 'node:child_process';
import { chmod, cp, mkdir, mkdtemp, readFile, readdir, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterEach, describe, expect, it } from 'vitest';

const repositoryRoot = new URL('../../', import.meta.url);
const temporaryDirectories = [];

const lockedImages = {
  subconverter: 'ghcr.io/aethersailor/subconverter-extended:v1.11.12@sha256:e2dc3ec6de26e5a1b239157639cc0f7f208fc3db38789c46e417d04201dda698',
};
const releaseVersion = 'v1.2.3';
const releaseDigest = '0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef';
const releaseSourceSha = 'a'.repeat(40);
const dockerHubImage = `docker.io/keleyaa/subweb@sha256:${releaseDigest}`;
const ghcrImage = `ghcr.io/keleyaa/subweb@sha256:${releaseDigest}`;
const registryPortImage = `registry.example:5000/repository@sha256:${releaseDigest}`;
const taggedDigestImage = `docker.io/keleyaa/subweb:sha-2bf1a9f@sha256:${releaseDigest}`;
const immutableDigestError = 'Docker deployment error: --image must use an immutable sha256 digest.\n';
const disabledProfileImage = `ghcr.io/keleyaa/subweb@sha256:${'1'.repeat(64)}`;
const composeInterpolationVariables = [
  'API_DOMAIN', 'API_URL', 'APP_DOMAIN', 'CONVERSION_DNS_TIMEOUT_MS',
  'CONVERSION_EGRESS_CONNECT_TIMEOUT_MS', 'CONVERSION_MAX_CONCURRENCY',
  'CONVERSION_MAX_CONCURRENCY_PER_IP', 'CONVERSION_MAX_REQUEST_BYTES',
  'CONVERSION_MAX_RESPONSE_BYTES', 'CONVERSION_RATE_LIMIT',
  'CONVERSION_RATE_WINDOW_SECONDS', 'CONVERSION_REQUEST_TIMEOUT_MS',
  'CUSTOM_BACKEND_ENABLED', 'EGRESS_ALLOWED_HOSTS', 'IP_HASH_SECRET',
  'LOG_LEVEL', 'MYURLS_GATEWAY_IP', 'MYURLS_IMAGE', 'MYURLS_IP',
  'MYURLS_LOG_LEVEL', 'MYURLS_NETWORK_SUBNET', 'MYURLS_TRUST_PROXY_CIDR',
  'REDIS_IMAGE', 'REDIS_PASSWORD', 'SHORT_DOMAIN', 'SHORT_LINKS_ENABLED',
  'SUBCONVERTER_IMAGE', 'SUBWEB_IMAGE', 'SUBWEB_PORT', 'TRUSTED_PROXY_CIDR',
  'LINKVIREL_IMAGE', 'LINKVIREL_API_TOKEN', 'LINKVIREL_ENV_FILE',
  'SHORTLINK_REDIS_PASSWORD', 'SHORT_LINK_DB_PATH', 'SHORT_LINK_TTL_SECONDS',
  'TURNSTILE_SECRET_KEY', 'TURNSTILE_SITE_KEY',
];

const enabledCompose = {
  networks: {
    default: {},
    'subconverter-egress': { internal: true },
    shortlink: { internal: true },
    'shortlink-redis': { internal: true },
  },
  services: {
    gateway: {
      image: dockerHubImage,
      ports: [{ host_ip: '127.0.0.1', published: '18080', target: 8080 }],
      networks: { default: {}, 'subconverter-egress': {}, shortlink: {} },
      user: '65532:65532', read_only: true, cap_drop: ['ALL'], security_opt: ['no-new-privileges:true'],
      depends_on: { linkvirel: { condition: 'service_healthy', restart: true } },
      environment: {
        EGRESS_LISTEN_ADDR: '0.0.0.0:25502',
        EGRESS_RESTRICTED_LISTEN_ADDR: '0.0.0.0:25503',
        EGRESS_ALLOWED_HOSTS: 'challenges.cloudflare.com',
        SHORT_LINKS_ENABLED: 'true',
        APP_DOMAIN: 'app.example.com',
        SHORT_DOMAIN: 'short.example.com',
        LINKVIREL_UPSTREAM: 'http://linkvirel:28765',
        LINKVIREL_API_TOKEN: 'linkvirel-token',
        SHORT_LINK_TTL_SECONDS: '7776000',
        TURNSTILE_ENABLED: 'true',
        TURNSTILE_SITE_KEY: 'site-key',
        TURNSTILE_SECRET_KEY: 'secret-key',
      },
    },
    linkvirel: {
      image: 'docker.io/keleyaa/linkvirel:v1.0.0@sha256:7e0026510aa3a9ff99571b9facf896fc420865d1e3b98f0c4e76deecdaed0927',
      user: '65532:65532', mem_limit: '67108864',
      networks: { shortlink: {}, 'shortlink-redis': {} },
      depends_on: { redis: { condition: 'service_healthy', restart: true } },
      healthcheck: { test: ['CMD', '/usr/local/bin/Linkvirel', '--healthcheck'] },
      read_only: true, cap_drop: ['ALL'], security_opt: ['no-new-privileges:true'],
    },
    redis: {
      image: 'docker.io/library/redis:8-alpine@sha256:5af80107c1eeecb484a2269b80a26d12bfa6521787da4663bd9f19f60a163483',
      user: '0:0', cap_add: ['CHOWN', 'SETUID', 'SETGID'], mem_limit: '335544320',
      command: ['redis-server', '--requirepass', 'redis-password'],
      networks: { 'shortlink-redis': {} },
      healthcheck: { test: ['CMD', 'redis-cli', 'ping'] },
      read_only: true, cap_drop: ['ALL'], security_opt: ['no-new-privileges:true'],
    },
    subconverter: {
      image: lockedImages.subconverter, networks: { 'subconverter-egress': {} }, user: '101:101',
      read_only: true, cap_drop: ['ALL'], security_opt: ['no-new-privileges:true'],
      environment: { HTTPS_PROXY: 'http://gateway:25502' },
      depends_on: { gateway: { condition: 'service_healthy', restart: true } },
    },
  },
};

const disabledCompose = {
  networks: { default: {}, 'subconverter-egress': { internal: true } },
  services: {
    gateway: {
      image: dockerHubImage,
      ports: [{ host_ip: '127.0.0.1', published: '18080', target: 8080 }],
      networks: { default: {}, 'subconverter-egress': {} }, user: '65532:65532',
      read_only: true, cap_drop: ['ALL'], security_opt: ['no-new-privileges:true'],
      environment: {
        EGRESS_LISTEN_ADDR: '0.0.0.0:25502',
        SHORT_LINKS_ENABLED: 'false',
      },
    },
    subconverter: {
      image: lockedImages.subconverter, networks: { 'subconverter-egress': {} }, user: '101:101',
      read_only: true, cap_drop: ['ALL'], security_opt: ['no-new-privileges:true'],
      depends_on: { gateway: { condition: 'service_healthy', restart: true } },
    },
  },
};

const makeFixture = async () => {
  const root = await mkdtemp(join(tmpdir(), 'subweb-image-deploy-'));
  temporaryDirectories.push(root);
  await mkdir(join(root, 'scripts/lib'), { recursive: true });
  await mkdir(join(root, 'bin'), { recursive: true });
  for (const file of [
    'scripts/docker-deploy.sh',
    'scripts/configure.sh',
     'scripts/validate-compose.sh',
     'scripts/runtime-image-contract.mjs',
     'scripts/verify-version-locks.mjs',
       'scripts/lib/config.sh',
        'scripts/lib/release-image.sh',
        'scripts/lib/path-lock.sh',
      'compose.yaml',
      'compose.common-services.yaml',
      'compose.disabled-short-links.yaml',
      'deploy/versions.lock.json',
  ]) {
    await cp(new URL(file, repositoryRoot), join(root, file));
  }
  const enabledJSON = join(root, 'compose-enabled.json');
  const disabledJSON = join(root, 'compose-disabled.json');
  await Promise.all([
    writeFile(enabledJSON, JSON.stringify(enabledCompose)),
    writeFile(disabledJSON, JSON.stringify(disabledCompose)),
  ]);
  const docker = join(root, 'bin/docker');
  await writeFile(docker, `#!/bin/sh
set -eu
root=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)
printf '%s\\n' "$*" >> "$root/docker.log"
compose_env_file=.env
previous_argument=
for argument in "$@"; do
  if [ "$previous_argument" = --env-file ]; then
    compose_env_file=$argument
    break
  fi
  previous_argument=$argument
done
render_compose() {
  compose_json=$1
  gateway_image=$(awk -F= '$1 == "SUBWEB_IMAGE" { print substr($0, index($0, "=") + 1); exit }' "$compose_env_file")
  if [ -f "$root/capture-gateway-image" ]; then
    printf 'COMPOSE_GATEWAY_IMAGE=%s\\n' "$gateway_image" >> "$root/docker.log"
  fi
  node -e '
const { readFileSync } = require("node:fs");
const [composePath, gatewayImage] = process.argv.slice(1);
const compose = JSON.parse(readFileSync(composePath, "utf8"));
process.stdout.write(JSON.stringify({
  ...compose,
  services: {
    ...compose.services,
    gateway: { ...compose.services.gateway, image: gatewayImage },
  },
}));
' "$compose_json" "$gateway_image"
}
if [ "$1" = compose ] && [ "$2" = version ]; then exit 0; fi
if [ "$1" = compose ] && [ -f "$root/capture-compose-env" ]; then
  printf 'COMPOSE_IMAGE_ENV=LINKVIREL_IMAGE:%s;REDIS_IMAGE:%s;SUBCONVERTER_IMAGE:%s\\n' "\${LINKVIREL_IMAGE-unset}" "\${REDIS_IMAGE-unset}" "\${SUBCONVERTER_IMAGE-unset}" >> "$root/docker.log"
  printf 'COMPOSE_HOST_ENV=DOCKER_HOST:%s;DOCKER_CONFIG:%s;HTTPS_PROXY:%s\\n' "\${DOCKER_HOST-unset}" "\${DOCKER_CONFIG-unset}" "\${HTTPS_PROXY-unset}" >> "$root/docker.log"
fi
if [ "$1" = compose ] && [ -f "$root/capture-subweb-image" ]; then
  printf 'SUBWEB_IMAGE=%s\\n' "\${SUBWEB_IMAGE-unset}" >> "$root/docker.log"
fi
case "$*" in
  'buildx version') exit "\${DOCKER_BUILDX_STATUS:-0}" ;;
  'buildx imagetools inspect ghcr.io/keleyaa/subweb:'*' --format {{.Manifest.Digest}}')
     if [ "\${DOCKER_INSPECT_READ_STDIN-}" = 1 ]; then
       inspect_stdin=$(cat)
       printf 'BUILDX_INSPECT_STDIN=%s\\n' "\${inspect_stdin:-<none>}" >> "$root/docker.log"
     fi
     [ "\${DOCKER_RESOLVE_STATUS:-0}" -eq 0 ] || exit "\${DOCKER_RESOLVE_STATUS}"
     printf 'sha256:%s' "\${DOCKER_RELEASE_DIGEST-}"
    ;;
  'compose -f compose.yaml --env-file '*" config --quiet") exit 0 ;;
  'compose -f compose.yaml --env-file '*" config --format json") render_compose "$root/compose-enabled.json" ;;
  'compose -f compose.yaml pull gateway subconverter')
    [ -f "$root/pull-status" ] && exit "$(cat "$root/pull-status")"
    exit 0
    ;;
  'compose -f compose.disabled-short-links.yaml --env-file '*" config --quiet") exit 0 ;;
  'compose -f compose.disabled-short-links.yaml --env-file '*" config --format json") render_compose "$root/compose-disabled.json" ;;
  'compose -f compose.disabled-short-links.yaml pull gateway subconverter')
    [ -f "$root/pull-status" ] && exit "$(cat "$root/pull-status")"
    exit 0
    ;;
  'compose -f compose.disabled-short-links.yaml up -d --no-build --pull never --remove-orphans --wait') exit 0 ;;
  'compose -f compose.disabled-short-links.yaml ps') exit 0 ;;
  'compose -f compose.yaml up -d --no-build --pull never --remove-orphans --wait') exit 0 ;;
  'compose -f compose.yaml ps') exit 0 ;;
  *) exit 64 ;;
esac
`);
  await chmod(docker, 0o755);

  const gh = join(root, 'bin/gh');
  await writeFile(gh, `#!/bin/sh
set -eu
printf '%s\\n' "$*" >> "$GH_LOG"
case "$*" in
  'api repos/keleyaa/subweb/commits/'*' --jq .sha')
    printf '%s' '${releaseSourceSha}'
    ;;
  'attestation verify '*)
    printf '%s\\trefs/tags/%s\\t%s\\tsha256:%s' '${releaseVersion}' '${releaseVersion}' '${releaseSourceSha}' '${releaseDigest}'
    ;;
  *) exit 64 ;;
esac
`);
  await chmod(gh, 0o755);
  return root;
};

const runDeploy = (root, extraArgs = [], env = {}, input = 'test-secret-key\n') =>
  spawnSync('sh', [join(root, 'scripts/docker-deploy.sh'),
    '--app-domain', 'example.com',
    '--api-domain', 'api.example.com',
    '--short-domain', 'short.example.com',
    '--turnstile-site-key', 'test-site-key',
    '--turnstile-secret-key-stdin',
    ...extraArgs,
  ], {
    cwd: root,
    encoding: 'utf8',
    input,
      env: {
        ...process.env,
        PATH: `${join(root, 'bin')}:${process.env.PATH}`,
        DOCKER_CONFIG: root,
        DOCKER_LOG: join(root, 'docker.log'),
        GH_LOG: join(root, 'gh.log'),
        COMPOSE_JSON_ENABLED: join(root, 'compose-enabled.json'),
      COMPOSE_JSON_DISABLED: join(root, 'compose-disabled.json'),
      ...env,
    },
  });

const readDockerLog = async (root) => {
  try {
    return await readFile(join(root, 'docker.log'), 'utf8');
  } catch (error) {
    if (error.code === 'ENOENT') return '';
    throw error;
  }
};

afterEach(async () => {
  await Promise.all(temporaryDirectories.splice(0).map((root) =>
    rm(root, { recursive: true, force: true })));
});

describe('Docker image quick deployment', () => {
  it('resolves shared services in the image-deployment fixture', async () => {
    const root = await makeFixture();
    const envPath = join(root, 'compose.env');
    await writeFile(envPath, [
      'APP_DOMAIN=example.com',
      'API_DOMAIN=api.example.com',
      'API_URL=https://api.example.com',
      'SHORT_DOMAIN=short.example.com',
      'SHORT_LINKS_ENABLED=true',
      'CUSTOM_BACKEND_ENABLED=true',
      `SUBWEB_IMAGE=${dockerHubImage}`,
      `SUBCONVERTER_IMAGE=${lockedImages.subconverter}`,
      `IP_HASH_SECRET=${'a'.repeat(64)}`,
      'TURNSTILE_SITE_KEY=test-site-key',
      'TURNSTILE_SECRET_KEY=test-secret-key',
      '',
    ].join('\n'));
    const environment = { ...process.env };
    for (const name of [
      'APP_DOMAIN', 'API_DOMAIN', 'API_URL', 'SHORT_DOMAIN', 'SHORT_LINKS_ENABLED',
      'CUSTOM_BACKEND_ENABLED', 'SUBWEB_IMAGE', 'REDIS_IMAGE', 'SUBCONVERTER_IMAGE',
      'MYURLS_IMAGE', 'IP_HASH_SECRET', 'REDIS_PASSWORD', 'TURNSTILE_SITE_KEY',
      'TURNSTILE_SECRET_KEY',
    ]) delete environment[name];
    environment.PATH = `${join(root, 'bin')}:${process.env.PATH}`;

    const result = spawnSync(
      'docker',
      ['compose', '-f', 'compose.yaml', '--env-file', envPath, 'config', '--format', 'json'],
      { cwd: root, encoding: 'utf8', env: environment },
    );

    expect(result.status, result.stderr).toBe(0);
    expect(await readDockerLog(root)).toBe(
      `compose -f compose.yaml --env-file ${envPath} config --format json\n`,
    );
    expect(JSON.parse(result.stdout).services.subconverter.image).toBe(lockedImages.subconverter);
  });

  it('clears inherited runtime image variables for every Compose subprocess', async () => {
    const root = await makeFixture();

    await writeFile(join(root, 'capture-compose-env'), '1\n');
    const result = runDeploy(root, ['--image', dockerHubImage], {
      REDIS_IMAGE: 'registry.example/attacker/redis@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa',
      SUBCONVERTER_IMAGE: 'registry.example/attacker/subconverter@sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb',
      MYURLS_IMAGE: 'registry.example/attacker/myurls@sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc',
      DOCKER_HOST: 'tcp://docker.example:2376',
      DOCKER_CONFIG: root,
      HTTPS_PROXY: 'http://proxy.example:3128',
    });

    expect(result.status, `${result.stdout}\n${result.stderr}`).toBe(0);
    const logLines = (await readDockerLog(root)).trim().split('\n');
    const imageEnvironmentLines = logLines.filter((line) => line.startsWith('COMPOSE_IMAGE_ENV='));
    const hostEnvironmentLines = logLines.filter((line) => line.startsWith('COMPOSE_HOST_ENV='));

    expect(imageEnvironmentLines).toHaveLength(5);
    expect(imageEnvironmentLines).toEqual(Array(5).fill(
      'COMPOSE_IMAGE_ENV=LINKVIREL_IMAGE:unset;REDIS_IMAGE:unset;SUBCONVERTER_IMAGE:unset',
    ));
    expect(hostEnvironmentLines).toEqual(Array(5).fill(
      `COMPOSE_HOST_ENV=DOCKER_HOST:tcp://docker.example:2376;DOCKER_CONFIG:${root};HTTPS_PROXY:unset`,
    ));
  }, 30_000);

  it('persists the selected image and pulls the two default services', async () => {
    const root = await makeFixture();
    const image = dockerHubImage;

    const result = runDeploy(root, ['--image', image]);

    expect(result.status, `${result.stdout}\n${result.stderr}`).toBe(0);
     const environment = await readFile(join(root, '.env'), 'utf8');
     expect(environment).toContain(`SUBWEB_IMAGE=${image}\n`);
     expect(environment).toContain('SUBCONVERTER_IMAGE=ghcr.io/aethersailor/subconverter-extended:v1.11.12@sha256:e2dc3ec6de26e5a1b239157639cc0f7f208fc3db38789c46e417d04201dda698\n');
     expect(environment).not.toContain('MYURLS_IMAGE=');
     expect(environment).toContain('REDIS_IMAGE=');
     expect(environment).toContain('LINKVIREL_IMAGE=');
    const dockerLog = await readFile(join(root, 'docker.log'), 'utf8');
    expect(dockerLog.trim().split('\n')).toEqual([
      'compose version',
      expect.stringMatching(/^compose -f compose\.yaml --env-file .+ config --quiet$/u),
      expect.stringMatching(/^compose -f compose\.yaml --env-file .+ config --format json$/u),
      'compose -f compose.yaml pull gateway subconverter',
      'compose -f compose.yaml up -d --no-build --pull never --remove-orphans --wait',
      'compose -f compose.yaml ps',
    ]);
  }, 30_000);

  it('retains deployment-owned locks across configure and Compose validation handoffs', async () => {
    const root = await makeFixture();
    const validationPath = join(root, 'scripts/validate-compose.sh');
    const retainedValidationPath = join(root, 'scripts/validate-compose-real.sh');
    const handoffMarkerPath = join(root, 'configure-handoff-observed');
    await cp(validationPath, retainedValidationPath);
    await writeFile(validationPath, `#!/bin/sh
set -eu
[ -d "$SUBWEB_ENV_LOCK_DIRECTORY" ] || exit 71
[ -f "$SUBWEB_ENV_LOCK_DIRECTORY/owner" ] || exit 72
[ -d "$SUBWEB_VERSION_LOCK_DIRECTORY" ] || exit 73
[ -f "$SUBWEB_VERSION_LOCK_DIRECTORY/owner" ] || exit 74
printf '%s\\n' configure-handoff > "$SUBWEB_LOCK_HANDOFF_MARKER"
script_directory=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
"$script_directory/validate-compose-real.sh" "$@"
[ -d "$SUBWEB_ENV_LOCK_DIRECTORY" ] || exit 75
[ -f "$SUBWEB_ENV_LOCK_DIRECTORY/owner" ] || exit 76
[ -d "$SUBWEB_VERSION_LOCK_DIRECTORY" ] || exit 77
[ -f "$SUBWEB_VERSION_LOCK_DIRECTORY/owner" ] || exit 78
printf '%s\\n' validate-compose-handoff >> "$SUBWEB_LOCK_HANDOFF_MARKER"
`);
    await chmod(validationPath, 0o755);

    const result = runDeploy(root, ['--image', dockerHubImage], {
      SUBWEB_LOCK_HANDOFF_MARKER: handoffMarkerPath,
    });

    expect(result.status, `${result.stdout}\n${result.stderr}`).toBe(0);
    expect(await readFile(handoffMarkerPath, 'utf8')).toBe(
      'configure-handoff\nvalidate-compose-handoff\n',
    );
    expect(await readdir(root)).not.toContain('.env.lock');
    expect(await readdir(join(root, 'deploy'))).not.toContain('versions.lock.json.lock');
  }, 30_000);

  it.each([
    ['with short links enabled', []],
    ['with short links disabled', ['--disable-short-links']],
  ])('renders each direct digest %s without release resolution', async (_profile, profileArgs) => {
    const directImages = [dockerHubImage, ghcrImage, registryPortImage];

    for (const image of directImages) {
      const root = await makeFixture();
      await writeFile(join(root, 'capture-gateway-image'), '1\n');
      const result = runDeploy(root, ['--image', image, ...profileArgs]);

      expect(result.status, `${result.stdout}\n${result.stderr}`).toBe(0);
      expect(await readFile(join(root, '.env'), 'utf8')).toContain(
        `SUBWEB_IMAGE=${image}\n`,
      );
      const log = await readDockerLog(root);
      expect(log).toContain(`COMPOSE_GATEWAY_IMAGE=${image}`);
      expect(log).not.toContain('buildx imagetools inspect');
    }
  }, 30_000);

  it('resolves a release version once and deploys the immutable digest', async () => {
    const root = await makeFixture();

    await writeFile(join(root, 'capture-gateway-image'), '1\n');
    const result = runDeploy(root, ['--version', releaseVersion], {
      DOCKER_RELEASE_DIGEST: releaseDigest,
    });

    expect(result.status, `${result.stdout}\n${result.stderr}`).toBe(0);
    expect(await readFile(join(root, '.env'), 'utf8')).toContain(
      `SUBWEB_IMAGE=ghcr.io/keleyaa/subweb@sha256:${releaseDigest}\n`,
    );
    const log = await readDockerLog(root);
    expect(log).toContain(
      `buildx imagetools inspect ghcr.io/keleyaa/subweb:${releaseVersion} --format {{.Manifest.Digest}}`,
    );
    expect(log.match(/^buildx version$/gm)).toHaveLength(1);
    expect(log.match(/^buildx imagetools inspect /gm)).toHaveLength(1);
    expect(log).toContain(`COMPOSE_GATEWAY_IMAGE=ghcr.io/keleyaa/subweb@sha256:${releaseDigest}`);
  }, 30_000);

  it('does not pass the Turnstile secret to release image resolution', async () => {
    const root = await makeFixture();

    const result = runDeploy(root, ['--version', releaseVersion], {
      DOCKER_INSPECT_READ_STDIN: '1',
      DOCKER_RELEASE_DIGEST: releaseDigest,
    });

    expect(result.status, `${result.stdout}\\n${result.stderr}`).toBe(0);
    const log = await readDockerLog(root);
    expect(log).toContain('BUILDX_INSPECT_STDIN=<none>');
    expect(log).not.toContain('BUILDX_INSPECT_STDIN=test-secret-key');
  });

  it('rejects --version together with --image before deployment or secret input', async () => {
    const root = await makeFixture();

    const result = runDeploy(root, [
      '--version', releaseVersion,
      '--image', dockerHubImage,
    ]);

    expect(result.status).not.toBe(0);
    expect(result.stderr).toContain('--version and --image may not be used together.');
    expect(await readFile(join(root, '.env'), 'utf8').catch(() => '')).toBe('');
    expect(await readDockerLog(root)).toBe('');
  });

  it('stops before secret input or deployment when release resolution fails', async () => {
    const root = await makeFixture();

    const result = runDeploy(root, ['--version', releaseVersion], {
      DOCKER_RESOLVE_STATUS: '23',
    }, '');

    expect(result.status).not.toBe(0);
    expect(result.stderr).toContain(`Unable to resolve release image: ghcr.io/keleyaa/subweb:${releaseVersion}`);
    expect(await readFile(join(root, '.env'), 'utf8').catch(() => '')).toBe('');
    const log = await readDockerLog(root);
    expect(log).not.toMatch(/compose|pull|up/);
  });

  it('rejects a malformed release digest before secret input or deployment', async () => {
    const root = await makeFixture();

    const result = runDeploy(root, ['--version', releaseVersion], {
      DOCKER_RELEASE_DIGEST: 'not-a-valid-digest',
    }, '');

    expect(result.status).not.toBe(0);
    expect(result.stderr).toContain(
      `Unable to resolve immutable digest for: ghcr.io/keleyaa/subweb:${releaseVersion}`,
    );
    expect(result.stderr).not.toContain('Turnstile secret key must be provided on stdin');
    expect(await readFile(join(root, '.env'), 'utf8').catch(() => '')).toBe('');
    const log = await readDockerLog(root);
    expect(log).toBe([
      'buildx version',
      `buildx imagetools inspect ghcr.io/keleyaa/subweb:${releaseVersion} --format {{.Manifest.Digest}}`,
      '',
    ].join('\n'));
    expect(log).not.toMatch(/compose|pull|up/);
  });

  it('rejects duplicate or missing --version values before invoking Docker', async () => {
    const root = await makeFixture();

    const duplicate = runDeploy(root, ['--version', releaseVersion, '--version', 'v2.3.4']);
    const missing = runDeploy(root, ['--version']);

    expect(duplicate.status).not.toBe(0);
    expect(duplicate.stderr).toContain('--version may be provided only once.');
    expect(missing.status).not.toBe(0);
    expect(missing.stderr).toContain('--version requires a value.');
    expect(await readDockerLog(root)).toBe('');
  });

  it('passes the Turnstile secret through stdin instead of configure argv', async () => {
    const root = await makeFixture();
    const argsLog = join(root, 'configure-args.log');
    const stdinLog = join(root, 'configure-stdin.log');
    await writeFile(join(root, 'scripts/configure.sh'), `#!/bin/sh
set -eu
printf '%s\\n' "$*" > "$CONFIGURE_ARGS_LOG"
cat > "$CONFIGURE_STDIN_LOG"
cat > .env <<'EOF'
APP_DOMAIN=example.com
API_DOMAIN=api.example.com
SHORT_DOMAIN=short.example.com
API_URL=https://api.example.com
SHORT_LINKS_ENABLED=true
CUSTOM_BACKEND_ENABLED=true
SUBWEB_IMAGE=${dockerHubImage}
TURNSTILE_SITE_KEY=test-site-key
TURNSTILE_SECRET_KEY=test-secret-key
IP_HASH_SECRET=${'a'.repeat(64)}
LINKVIREL_API_TOKEN=${'c'.repeat(64)}
SHORTLINK_REDIS_PASSWORD=${'d'.repeat(64)}
SHORT_LINK_TTL_SECONDS=7776000
LINKVIREL_IMAGE=docker.io/keleyaa/linkvirel:v1.0.0@sha256:7e0026510aa3a9ff99571b9facf896fc420865d1e3b98f0c4e76deecdaed0927
REDIS_IMAGE=docker.io/library/redis:8-alpine@sha256:5af80107c1eeecb484a2269b80a26d12bfa6521787da4663bd9f19f60a163483
EOF
`);
    await chmod(join(root, 'scripts/configure.sh'), 0o755);

    const result = runDeploy(root, ['--image', dockerHubImage], {
      CONFIGURE_ARGS_LOG: argsLog,
      CONFIGURE_STDIN_LOG: stdinLog,
    });

    expect(result.status, `${result.stdout}\\n${result.stderr}`).toBe(0);
    expect(await readFile(argsLog, 'utf8')).toContain('--turnstile-secret-key-stdin');
    expect(await readFile(argsLog, 'utf8')).not.toContain('test-secret-key');
    expect(await readFile(stdinLog, 'utf8')).toBe('test-secret-key\n');
  });

  it('does not let an inherited Gateway image override the selected deployment image', async () => {
    const root = await makeFixture();
    const selectedImage = dockerHubImage;
    await writeFile(join(root, 'capture-subweb-image'), '1\n');
    const result = runDeploy(root, ['--image', selectedImage], {
      SUBWEB_IMAGE: 'docker.io/attacker/subweb:sha-deadbee',
    });

    expect(result.status, `${result.stdout}\n${result.stderr}`).toBe(0);
    expect(await readFile(join(root, '.env'), 'utf8')).toContain(`SUBWEB_IMAGE=${selectedImage}\n`);
    const log = await readFile(join(root, 'docker.log'), 'utf8');
    expect(log).toContain('SUBWEB_IMAGE=unset');
    expect(log).not.toContain('SUBWEB_IMAGE=docker.io/attacker/subweb:sha-deadbee');
  }, 30_000);

  it('requires an immutable Gateway digest instead of silently deploying a tag', async () => {
    const root = await makeFixture();

    const missing = runDeploy(root);
    const mutable = runDeploy(root, ['--image', 'docker.io/keleyaa/subweb:latest']);

    expect(missing.status).not.toBe(0);
    expect(missing.stderr).toBe(
      'Docker deployment error: --image is required and must use an immutable sha256 digest.\n',
    );
    expect(mutable.status).not.toBe(0);
    expect(mutable.stderr).toBe(immutableDigestError);
    const invalidProxy = runDeploy(root, [
      '--image', dockerHubImage,
      '--trusted-proxy-cidr', '0.0.0.0/0',
    ]);
    expect(invalidProxy.status).not.toBe(0);
    expect(invalidProxy.stderr).toContain('TRUSTED_PROXY_CIDR');
    const invalidProxyLog = await readFile(join(root, 'docker.log'), 'utf8');
    expect(invalidProxyLog).toBe('compose version\n');
  });

  it('accepts an immutable single-component repository digest', async () => {
    const root = await makeFixture();
    const image = `subweb@sha256:${releaseDigest}`;

    const result = runDeploy(root, ['--image', image]);

    expect(result.status, `${result.stdout}\n${result.stderr}`).toBe(0);
    expect(await readFile(join(root, '.env'), 'utf8')).toContain(`SUBWEB_IMAGE=${image}\n`);
  });

  it.each([
    ['tagged digest', taggedDigestImage],
    ['sha tag', 'docker.io/keleyaa/subweb:sha-2bf1a9f'],
    ['latest tag', 'docker.io/keleyaa/subweb:latest'],
    ['malformed registry port', `registry.example:not-a-port/repository@sha256:${releaseDigest}`],
    ['registry port 0', `registry.example:0/repository@sha256:${releaseDigest}`],
    ['registry port 65536', `registry.example:65536/repository@sha256:${releaseDigest}`],
    ['control whitespace', `${dockerHubImage}\ntrailing`],
  ])('rejects a %s before reading Turnstile input or starting deployment', async (_kind, image) => {
    const root = await makeFixture();

    const result = runDeploy(root, ['--image', image], {}, '');

    expect(result.status).not.toBe(0);
    expect(result.stderr).toBe(immutableDigestError);
    expect(result.stderr).not.toContain('Turnstile secret key must be provided on stdin.');
    expect(await readFile(join(root, '.env'), 'utf8').catch(() => '')).toBe('');
    expect(await readDockerLog(root)).toBe('');
  });

  it('renders the selected direct image through the real disabled Compose profile after fake deployment', async () => {
    const root = await makeFixture();
    const deployment = runDeploy(root, [
      '--image', disabledProfileImage,
      '--disable-short-links',
    ], {}, '');

    expect(deployment.status, `${deployment.stdout}\n${deployment.stderr}`).toBe(0);
    const environment = { ...process.env };
    for (const name of composeInterpolationVariables) delete environment[name];
    const rendered = spawnSync('docker', [
      'compose', '-f', 'compose.disabled-short-links.yaml', '--env-file',
      '.env', 'config', '--format', 'json',
    ], { cwd: root, encoding: 'utf8', env: environment });

    expect(rendered.status, rendered.stderr).toBe(0);
    const config = JSON.parse(rendered.stdout);
    expect(Object.keys(config.services).sort()).toEqual(['gateway', 'subconverter']);
    expect(config.services.gateway.image).toBe(disabledProfileImage);
  }, 30_000);

  it('deploys only Gateway and SubConverter when short links are disabled', async () => {
    const root = await makeFixture();
    const result = runDeploy(root, ['--image', dockerHubImage, '--disable-short-links'], {}, '');

    expect(result.status, `${result.stdout}\\n${result.stderr}`).toBe(0);
    const env = await readFile(join(root, '.env'), 'utf8');
    expect(env).toContain('SHORT_LINKS_ENABLED=false\n');
    expect(env).not.toMatch(/(?:SHORT_DOMAIN|TURNSTILE_|IP_HASH_SECRET|REDIS_PASSWORD)=/);
    const log = await readFile(join(root, 'docker.log'), 'utf8');
    expect(log).toContain('compose -f compose.disabled-short-links.yaml pull gateway subconverter');
    expect(log).toContain('compose -f compose.disabled-short-links.yaml up -d --no-build --pull never --remove-orphans --wait');
    expect(log).not.toContain('compose -f compose.yaml pull');
  }, 30_000);

  it('overrides a stale disabled profile when short links are explicitly enabled', async () => {
    const root = await makeFixture();
    await writeFile(join(root, '.env'), 'SHORT_LINKS_ENABLED=false\n');

    const result = runDeploy(root, [
      '--image', dockerHubImage,
      '--short-links-enabled', 'true',
    ]);

    expect(result.status, `${result.stdout}\n${result.stderr}`).toBe(0);
    expect(await readFile(join(root, '.env'), 'utf8')).toContain(
      'SHORT_LINKS_ENABLED=true\n',
    );
    const log = await readDockerLog(root);
    expect(log).toContain('compose -f compose.yaml pull gateway subconverter');
    expect(log).toContain('compose -f compose.yaml up -d --no-build --pull never --remove-orphans --wait');
    expect(log).not.toContain('compose -f compose.disabled-short-links.yaml pull');
  });

  it('does not start containers when pulling an image fails', async () => {
    const root = await makeFixture();

    await writeFile(join(root, 'pull-status'), '23\n');
    const result = runDeploy(root, ['--image', dockerHubImage]);

    expect(result.status).not.toBe(0);
    const log = await readFile(join(root, 'docker.log'), 'utf8');
    expect(log).toContain('compose -f compose.yaml pull gateway subconverter');
    expect(log).not.toContain('compose up');
  });
});
