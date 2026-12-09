import { spawnSync } from 'node:child_process';
import { mkdtemp, readFile, readdir, rm, symlink, writeFile } from 'node:fs/promises';
import { delimiter, join } from 'node:path';
import { tmpdir } from 'node:os';
import { afterEach, describe, expect, it } from 'vitest';

const validatorPath = new URL('../../scripts/validate-compose.sh', import.meta.url).pathname;
const temporaryDirectories = [];

const createFixture = async (composeJson, shortLinksEnabled = 'true') => {
  const directory = await mkdtemp(join(tmpdir(), 'subweb-compose-validation-'));
  temporaryDirectories.push(directory);
  const binDirectory = join(directory, 'bin');
  await (await import('node:fs/promises')).mkdir(binDirectory);
  const dockerPath = join(binDirectory, 'docker');
  await writeFile(dockerPath, `#!/bin/sh
set -eu
root=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)
printf '%s\\n' "$*" >> "$root/docker-calls.log"
case "$*" in
  *'config --quiet') exit 0 ;;
  *'config --format json')
    environment_file=
    while [ "$#" -gt 0 ]; do
      case "$1" in
        --env-file) environment_file=$2; shift 2 ;;
        *) shift ;;
      esac
    done
    [ -n "$environment_file" ] || exit 92
    [ -z "\${REDIS_IMAGE-}" ] && [ -z "\${SUBCONVERTER_IMAGE-}" ] && [ -z "\${MYURLS_IMAGE-}" ] || exit 93
    if [ -f "$root/capture-validation-env" ]; then cp "$environment_file" "$root/validation.env"; fi
    cat "$root/compose.json"
    ;;
  *) exit 91 ;;
esac
`);
  await (await import('node:fs/promises')).chmod(dockerPath, 0o755);
  await (await import('node:fs/promises')).chmod(dockerPath, 0o755);
  const jsonPath = join(directory, 'compose.json');
  await writeFile(jsonPath, JSON.stringify(composeJson));
  const envPath = join(directory, '.env');
  const versionLockPath = join(directory, 'versions.lock.json');
  await writeFile(versionLockPath, await readFile(new URL('../../deploy/versions.lock.json', import.meta.url)));
  await writeFile(envPath, [
    'APP_DOMAIN=app.validation.test', 'API_DOMAIN=api.validation.test',
    'SHORT_DOMAIN=short.validation.test', 'API_URL=https://api.validation.test',
    `SHORT_LINKS_ENABLED=${shortLinksEnabled}`,
    'IP_HASH_SECRET=' + '0123456789abcdef'.repeat(4), 'TURNSTILE_SITE_KEY=validation-site-key',
    'TURNSTILE_SECRET_KEY=validation-secret-key', 'LINKVIREL_API_TOKEN=linkvirel-token',
    'SHORTLINK_REDIS_PASSWORD=redis-password', 'SHORT_LINK_TTL_SECONDS=7776000', ''
  ].join('\n'));
  return {
    directory,
    env: {
      ...process.env,
      PATH: `${binDirectory}${delimiter}${process.env.PATH}`,
      DOCKER_CALL_LOG: join(directory, 'docker-calls.log'),
      COMPOSE_JSON_FIXTURE: jsonPath,
      COMPOSE_VALIDATION_FILE: 'compose.yaml',
      VERSION_LOCK_FILE: versionLockPath,
      SHORT_LINKS_ENABLED: shortLinksEnabled,
    },
    envPath,
    versionLockPath,
  };
};

const validCompose = {
  networks: {
    default: {}, 'subconverter-egress': { internal: true },
    shortlink: { internal: true }, 'shortlink-redis': { internal: true },
  },
  services: {
    gateway: {
      image: 'subweb:local',
      user: '65532:65532',
      ports: [{ target: 8080, published: '18080', host_ip: '127.0.0.1' }],
      networks: { default: {}, 'subconverter-egress': {}, shortlink: {} },
      read_only: true, cap_drop: ['ALL'], security_opt: ['no-new-privileges:true'],
      depends_on: { linkvirel: { condition: 'service_healthy', restart: true } },
      environment: {
        TZ: 'Asia/Shanghai',
        EGRESS_LISTEN_ADDR: '0.0.0.0:25502',
        EGRESS_RESTRICTED_LISTEN_ADDR: '0.0.0.0:25503',
        EGRESS_ALLOWED_HOSTS: 'challenges.cloudflare.com',
        SHORT_LINKS_ENABLED: 'true',
        APP_DOMAIN: 'app.validation.test',
        SHORT_DOMAIN: 'short.validation.test',
        LINKVIREL_UPSTREAM: 'http://linkvirel:28765',
        LINKVIREL_API_TOKEN: 'linkvirel-token',
        SHORT_LINK_TTL_SECONDS: '7776000',
        TURNSTILE_ENABLED: 'true',
        TURNSTILE_SITE_KEY: 'validation-site-key',
        TURNSTILE_SECRET_KEY: 'validation-secret-key',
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
      command: ['redis-server', '--appendonly', 'yes', '--maxmemory-policy', 'noeviction', '--requirepass', 'redis-password'],
      networks: { 'shortlink-redis': {} },
      healthcheck: { test: ['CMD', 'redis-cli', 'ping'] },
      read_only: true, cap_drop: ['ALL'], security_opt: ['no-new-privileges:true'],
    },
    subconverter: { image: 'ghcr.io/aethersailor/subconverter-extended:v1.11.12@sha256:e2dc3ec6de26e5a1b239157639cc0f7f208fc3db38789c46e417d04201dda698', user: '0:0', cap_add: ['CHOWN', 'SETUID', 'SETGID'], networks: { 'subconverter-egress': {} }, environment: { HTTPS_PROXY: 'http://gateway:25502' }, depends_on: { gateway: { condition: 'service_healthy', restart: true } }, read_only: true, cap_drop: ['ALL'], security_opt: ['no-new-privileges:true'] },
  },
};

const disabledCompose = () => {
  const disabled = structuredClone(validCompose);
  disabled.services.gateway.environment.SHORT_LINKS_ENABLED = 'false';
  delete disabled.services.gateway.environment.LINKVIREL_UPSTREAM;
  delete disabled.services.gateway.environment.LINKVIREL_API_TOKEN;
  delete disabled.services.gateway.environment.SHORT_LINK_TTL_SECONDS;
  delete disabled.services.gateway.environment.TURNSTILE_ENABLED;
  delete disabled.services.gateway.environment.TURNSTILE_SITE_KEY;
  delete disabled.services.gateway.environment.TURNSTILE_SECRET_KEY;
  delete disabled.services.gateway.depends_on;
  delete disabled.services.gateway.networks.shortlink;
  delete disabled.services.linkvirel;
  delete disabled.services.redis;
  delete disabled.networks.shortlink;
  delete disabled.networks['shortlink-redis'];
  return disabled;
};

const validateFixture = async (composeJson, shortLinksEnabled = 'true', environment = {}) => {
  const fixture = await createFixture(composeJson, shortLinksEnabled);
  const result = spawnSync('sh', [validatorPath], {
    cwd: fixture.directory,
    encoding: 'utf8',
    env: { ...fixture.env, ...environment },
  });
  return { fixture, result };
};

afterEach(async () => {
  await Promise.all(temporaryDirectories.splice(0).map((directory) => rm(directory, { recursive: true, force: true })));
});

describe('unified Compose validation', () => {
  it.each([
    ['TURNSTILE_ENABLED', 'false'],
    ['TURNSTILE_SITE_KEY', ''],
    ['LINKVIREL_UPSTREAM', 'http://unexpected:28765'],
    ['MYURLS_UPSTREAM', 'http://unexpected:3000'],
    ['REDIS_URL', 'redis://redis:6379/1'],
  ])('rejects invalid embedded short-link %s and releases direct locks', async (name, value) => {
    const candidate = structuredClone(validCompose);
    candidate.services.gateway.environment[name] = value;
    const { fixture, result } = await validateFixture(candidate);

    expect(result.status).not.toBe(0);
    expect(await readdir(fixture.directory)).not.toContain('.env.lock');
    expect(await readdir(fixture.directory)).not.toContain('versions.lock.json.lock');
  });

  it('rejects a Gateway configured with a legacy MyUrls upstream', async () => {
    const candidate = structuredClone(validCompose);
    candidate.services.gateway.environment.MYURLS_UPSTREAM = 'http://unexpected:3000';
    const { result } = await validateFixture(candidate);
    expect(result.status).not.toBe(0);
  });

  it('validates the four-service production topology', async () => {
    const { result } = await validateFixture(validCompose);
    expect(result.status).toBe(0);
  });

  it('releases locally acquired environment and version locks after direct validation', async () => {
    const { fixture, result } = await validateFixture(validCompose);

    expect(result.status, `${result.stdout}\n${result.stderr}`).toBe(0);
    expect(await readdir(fixture.directory)).not.toContain('.env.lock');
    expect(await readdir(fixture.directory)).not.toContain('versions.lock.json.lock');
  });

  it('rejects malformed lock handoffs without releasing either parent lock', async () => {
    const fixture = await createFixture(validCompose);
    const environmentLockDirectory = `${fixture.envPath}.lock`;
    const versionLockDirectory = `${fixture.versionLockPath}.lock`;
    const environmentLockToken = `${environmentLockDirectory}/parent`;
    const versionLockToken = `${versionLockDirectory}/parent`;
    const environmentOwner = `${process.pid}|${environmentLockToken}\n`;
    const versionOwner = `${process.pid}|${versionLockToken}\n`;
    await (await import('node:fs/promises')).mkdir(environmentLockDirectory);
    await (await import('node:fs/promises')).mkdir(versionLockDirectory);
    await writeFile(join(environmentLockDirectory, 'owner'), environmentOwner);
    await writeFile(join(versionLockDirectory, 'owner'), versionOwner);

    const result = spawnSync('sh', [validatorPath], {
      cwd: fixture.directory,
      encoding: 'utf8',
      env: {
        ...fixture.env,
        SUBWEB_ENV_LOCK_HELD: '1',
        SUBWEB_ENV_LOCK_DIRECTORY: environmentLockDirectory,
        SUBWEB_ENV_LOCK_TOKEN: environmentLockToken,
        SUBWEB_VERSION_LOCK_HELD: '1',
        SUBWEB_VERSION_LOCK_DIRECTORY: versionLockDirectory,
        SUBWEB_VERSION_LOCK_TOKEN: `${versionLockToken}-invalid`,
      },
    });

    expect(result.status).not.toBe(0);
    expect(await readFile(join(environmentLockDirectory, 'owner'), 'utf8')).toBe(environmentOwner);
    expect(await readFile(join(versionLockDirectory, 'owner'), 'utf8')).toBe(versionOwner);
  });

  it('validates the two-service short-links-disabled topology', async () => {
    const { result } = await validateFixture(disabledCompose(), 'false');
    expect(result.status).toBe(0);
  });

  it.each([
    ['missing HTTPS_PROXY', (compose) => { delete compose.services.subconverter.environment.HTTPS_PROXY; }],
    ['wrong HTTPS_PROXY', (compose) => { compose.services.subconverter.environment.HTTPS_PROXY = 'http://unexpected:25502'; }],
  ])('rejects the short-links-disabled topology with %s on SubConverter', async (_name, mutate) => {
    const candidate = disabledCompose();
    mutate(candidate);
    const { result } = await validateFixture(candidate, 'false');

    expect(result.status).not.toBe(0);
    expect(result.stderr).toContain('SubConverter must use the Gateway egress proxy.');
  });

  it('derives the disabled profile from rendered Gateway configuration, not its parent shell', async () => {
    const { result } = await validateFixture(disabledCompose(), 'false', { SHORT_LINKS_ENABLED: 'true' });
    expect(result.status).toBe(0);
  });

  it('selects the disabled Compose file from generated configuration without an entrypoint wrapper', async () => {
    const fixture = await createFixture(disabledCompose(), 'false');
    delete fixture.env.COMPOSE_VALIDATION_FILE;
    const result = spawnSync('sh', [validatorPath], {
      cwd: fixture.directory,
      encoding: 'utf8',
      env: fixture.env,
    });

    expect(result.status, `${result.stdout}\n${result.stderr}`).toBe(0);
    expect(await readFile(fixture.env.DOCKER_CALL_LOG, 'utf8')).toContain(
      'compose -f compose.disabled-short-links.yaml --env-file',
    );
  });

  it('uses an explicit relative custom env file to select the disabled profile', async () => {
    const fixture = await createFixture(disabledCompose(), 'true');
    const customEnvPath = join(fixture.directory, 'custom.env');
    const customEnvironment = (await readFile(fixture.envPath, 'utf8'))
      .replace('SHORT_LINKS_ENABLED=true', 'SHORT_LINKS_ENABLED=false');
    await writeFile(customEnvPath, customEnvironment);
    delete fixture.env.COMPOSE_VALIDATION_FILE;

    const result = spawnSync('sh', [validatorPath], {
      cwd: fixture.directory,
      encoding: 'utf8',
      env: { ...fixture.env, SUBWEB_ENV_FILE: 'custom.env' },
    });

    expect(result.status, `${result.stdout}\n${result.stderr}`).toBe(0);
    expect(await readFile(fixture.env.DOCKER_CALL_LOG, 'utf8')).toContain(
      'compose -f compose.disabled-short-links.yaml --env-file',
    );
  });

  it('rejects an explicit symlinked custom env file', async () => {
    const fixture = await createFixture(validCompose);
    await symlink(fixture.envPath, join(fixture.directory, 'linked.env'));

    const result = spawnSync('sh', [validatorPath], {
      cwd: fixture.directory,
      encoding: 'utf8',
      env: { ...fixture.env, SUBWEB_ENV_FILE: 'linked.env' },
    });

    expect(result.status).not.toBe(0);
    expect(result.stderr).toContain('SUBWEB_ENV_FILE must be a regular, non-symlink file.');
  });

  it('preserves selected env values without exposing them to the Compose process', async () => {
    const fixture = await createFixture(validCompose);
    const sourceEnvironment = await readFile(fixture.envPath, 'utf8');
    await writeFile(fixture.envPath, `${sourceEnvironment}PATH=/selected-env/path\nDOCKER_HOST=tcp://selected-env:2376\n`);
    const capturePath = join(fixture.directory, 'validation.env');
    await writeFile(join(fixture.directory, 'capture-validation-env'), '1\n');

    const result = spawnSync('sh', [validatorPath], {
      cwd: fixture.directory,
      encoding: 'utf8',
      env: {
        ...fixture.env,
        DOCKER_HOST: 'unix:///host-environment.sock',
      },
    });

    expect(result.status, `${result.stdout}\n${result.stderr}`).toBe(0);
    expect(await readFile(capturePath, 'utf8')).toContain('PATH=/selected-env/path\n');
    expect(await readFile(capturePath, 'utf8')).toContain('DOCKER_HOST=tcp://selected-env:2376\n');
  });

  it.each([
    ' export SUBCONVERTER_IMAGE=registry.example/subconverter:latest',
  ])('rejects a selected environment that assigns a managed runtime image: %s', async (assignment) => {
    const fixture = await createFixture(validCompose);
    const originalEnvironment = await readFile(fixture.envPath, 'utf8');
    const sourceEnvironment = `${originalEnvironment}${assignment}\n`;
    await writeFile(fixture.envPath, sourceEnvironment);

    const result = spawnSync('sh', [validatorPath], {
      cwd: fixture.directory,
      encoding: 'utf8',
      env: {
        ...fixture.env,
        REDIS_IMAGE: 'registry.example/attacker-redis:latest',
        SUBCONVERTER_IMAGE: 'registry.example/attacker-subconverter:latest',
        MYURLS_IMAGE: 'registry.example/attacker-myurls:latest',
      },
    });

    expect(result.status).not.toBe(0);
    expect(result.stderr).toContain('Compose environment must not define managed runtime image variables.');
    expect(await readFile(fixture.envPath, 'utf8')).toBe(sourceEnvironment);
  });

  it.each([
    ['an extra service', { ...validCompose, services: { ...validCompose.services, debug: { networks: { default: {} } } } }],
    ['a missing internal service', { ...validCompose, services: { ...validCompose.services, subconverter: undefined } }],
    ['a second published service', { ...validCompose, services: { ...validCompose.services, debug: { ports: [{ target: 9000, published: '9000' }], networks: { default: {} } } } }],
    ['a published internal service', { ...validCompose, services: { ...validCompose.services, subconverter: { ...validCompose.services.subconverter, ports: [{ target: 25500, published: '25500' }] } } }],
  ])('rejects rendered Compose JSON with %s', async (_name, composeJson) => {
    const { result } = await validateFixture(composeJson);
    expect(result.status).not.toBe(0);
  });

  it('rejects an external image that is not from the version lock', async () => {
    const composeJson = structuredClone(validCompose);
    composeJson.services.subconverter.image = 'docker.io/library/subconverter:latest@sha256:abc';
    const { result } = await validateFixture(composeJson);
    expect(result.status).not.toBe(0);
  });

  it('rejects a mutable Gateway image', async () => {
    const composeJson = structuredClone(validCompose);
    composeJson.services.gateway.image = 'ghcr.io/example/subweb:latest';
    const { result } = await validateFixture(composeJson);
    expect(result.status).not.toBe(0);
  });

  it('rejects a gateway binding that is not loopback port 8080', async () => {
    const composeJson = structuredClone(validCompose);
    composeJson.services.gateway.ports[0].host_ip = '0.0.0.0';
    const { result } = await validateFixture(composeJson);
    expect(result.status).not.toBe(0);
  });

  it.each([
    ['a published internal service', (compose) => {
      compose.services.subconverter.ports = [{ target: 25500, published: '25500' }];
    }],
    ['an unapproved Gateway capability', (compose) => {
      compose.services.gateway.cap_add = ['NET_ADMIN'];
    }],
    ['an unapproved SubConverter capability', (compose) => {
      compose.services.subconverter.cap_add = ['CHOWN', 'SETUID', 'SETGID', 'NET_ADMIN'];
    }],
  ])('rejects %s in the rendered security model', async (_name, mutate) => {
    const composeJson = structuredClone(validCompose);
    mutate(composeJson);

    const { result } = await validateFixture(composeJson);
    expect(result.status).not.toBe(0);
  });

  it('does not allow a public network for the internal service boundary', async () => {
    const composeJson = structuredClone(validCompose);
    composeJson.networks['subconverter-egress'].internal = false;
    const { result } = await validateFixture(composeJson);
    expect(result.status).not.toBe(0);
  });

  it('rejects a root runtime user', async () => {
    const composeJson = structuredClone(validCompose);
    composeJson.services.gateway.user = '0:0';
    const { result } = await validateFixture(composeJson);
    expect(result.status).not.toBe(0);
  });

  it('rejects a reverse Gateway/SubConverter startup dependency', async () => {
    const composeJson = structuredClone(validCompose);
    delete composeJson.services.subconverter.depends_on;
    composeJson.services.gateway.depends_on = {
      subconverter: { condition: 'service_healthy', restart: true },
    };
    const { result } = await validateFixture(composeJson);
    expect(result.status).not.toBe(0);
  });
});
