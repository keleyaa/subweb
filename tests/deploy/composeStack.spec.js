import { spawnSync } from 'node:child_process';
import { mkdtemp, readFile, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

const root = new URL('../../', import.meta.url);
const composePath = new URL('compose.yaml', root).pathname;
const disabledComposePath = new URL('compose.disabled-short-links.yaml', root).pathname;
const commonServicesPath = new URL('compose.common-services.yaml', root).pathname;
const testSecret = '0123456789abcdef'.repeat(4);
const composeVariableNames = [
  'API_DOMAIN', 'API_URL', 'APP_DOMAIN', 'CONVERSION_DNS_TIMEOUT_MS',
  'CONVERSION_EGRESS_CONNECT_TIMEOUT_MS', 'CONVERSION_MAX_CONCURRENCY', 'CONVERSION_MAX_CONCURRENCY_PER_IP',
  'CONVERSION_MAX_REQUEST_BYTES', 'EGRESS_ALLOWED_HOSTS',
  'CONVERSION_MAX_RESPONSE_BYTES', 'CONVERSION_RATE_LIMIT', 'CONVERSION_RATE_WINDOW_SECONDS',
  'CONVERSION_REQUEST_TIMEOUT_MS', 'CUSTOM_BACKEND_ENABLED', 'IP_HASH_SECRET', 'LOG_LEVEL', 'SHORT_DOMAIN',
  'SHORT_LINKS_ENABLED', 'SHORT_LINK_TTL_SECONDS', 'LINKVIREL_API_TOKEN',
  'LINKVIREL_IMAGE', 'REDIS_IMAGE', 'SHORTLINK_REDIS_PASSWORD', 'LINKVIREL_ENV_FILE',
  'SUBCONVERTER_IMAGE', 'SUBCONVERTER_RUNTIME_SUFFIX', 'SUBWEB_IMAGE', 'SUBWEB_PORT', 'TRUSTED_PROXY_CIDR',
  'TURNSTILE_ENABLED', 'TURNSTILE_SECRET_KEY', 'TURNSTILE_SITE_KEY',
];
let fixtureDirectory;
let linkvirelEnvPath;

beforeAll(async () => {
  fixtureDirectory = await mkdtemp(join(tmpdir(), 'subweb-compose-stack-'));
  linkvirelEnvPath = join(fixtureDirectory, 'linkvirel.env');
  await writeFile(linkvirelEnvPath, [
    'LINKVIREL_CORS_ENABLED=false',
    'LINKVIREL_PUBLIC_BASE_URLS=\'["https://short.example.com"]\'',
    'LINKVIREL_REDIS_HOST=redis', 'LINKVIREL_REDIS_PORT=6379', 'LINKVIREL_REDIS_DB=0',
    'LINKVIREL_REDIS_PASSWORD=redis-password', 'LINKVIREL_PORT=28765',
    'LINKVIREL_API_TOKEN=linkvirel-token', 'LINKVIREL_SHORT_TTL_SECS=7776000',
    'LINKVIREL_REDIRECT_STATUS=302', 'LINKVIREL_CACHE_CAPACITY=5000',
    'LINKVIREL_REDIS_CONNECTIONS=2', 'LINKVIREL_REDIS_MAX_INFLIGHT=256',
    'LINKVIREL_MAX_CONCURRENT_REQUESTS=512', 'LINKVIREL_LOG_FILTER=warn,linkvirel=info', '',
  ].join('\n'));
});
afterAll(async () => { await rm(fixtureDirectory, { recursive: true, force: true }); });

const renderCompose = async (extra = []) => {
  const envPath = join(fixtureDirectory, 'stack.env');
  await writeFile(envPath, [
    'APP_DOMAIN=app.example.com', 'API_DOMAIN=api.example.com', 'API_URL=https://api.example.com',
    'SHORT_DOMAIN=short.example.com', 'SHORT_LINKS_ENABLED=true', 'CUSTOM_BACKEND_ENABLED=true',
    'SUBWEB_IMAGE=subweb:ci', 'SUBWEB_PORT=19080',
    'SUBCONVERTER_IMAGE=ghcr.io/aethersailor/subconverter-extended:v1.11.12@sha256:e2dc3ec6de26e5a1b239157639cc0f7f208fc3db38789c46e417d04201dda698',
    `IP_HASH_SECRET=${testSecret}`,
    'TURNSTILE_SITE_KEY=test-site-key', 'TURNSTILE_SECRET_KEY=test-secret-key',
    'LINKVIREL_API_TOKEN=linkvirel-token', 'SHORTLINK_REDIS_PASSWORD=redis-password',
    'SHORT_LINK_TTL_SECONDS=7776000',
    'LINKVIREL_IMAGE=docker.io/keleyaa/linkvirel:v1.0.0@sha256:7e0026510aa3a9ff99571b9facf896fc420865d1e3b98f0c4e76deecdaed0927',
    'REDIS_IMAGE=docker.io/library/redis:8-alpine@sha256:5af80107c1eeecb484a2269b80a26d12bfa6521787da4663bd9f19f60a163483',
    `LINKVIREL_ENV_FILE=${linkvirelEnvPath}`, ...extra, '',
  ].join('\n'));
  const environment = { ...process.env };
  for (const name of composeVariableNames) delete environment[name];
  const result = spawnSync('docker', ['compose', '-f', composePath, '--env-file', envPath, 'config', '--format', 'json'], {
    cwd: new URL('../..', import.meta.url).pathname,
    encoding: 'utf8',
    env: environment,
  });
  expect(result.status, result.stderr).toBe(0);
  return JSON.parse(result.stdout);
};

const expectHealthBounds = (service) => {
  expect(service.healthcheck).toBeTruthy();
  expect(service.healthcheck.retries).toBeGreaterThanOrEqual(2);
  expect(service.healthcheck.timeout).toMatch(/^[1-9][0-9]?s$/);
};

describe('integrated Compose stack', () => {
  it('composes shared Gateway and SubConverter service definitions into both production contracts', async () => {
    const [commonServices, enabledContract, disabledContract] = await Promise.all([
      readFile(commonServicesPath, 'utf8'),
      readFile(composePath, 'utf8'),
      readFile(disabledComposePath, 'utf8'),
    ]);

    expect(commonServices).toContain('services:');
    expect(commonServices).toContain('gateway:');
    expect(commonServices).toContain('subconverter:');
    for (const contract of [enabledContract, disabledContract]) {
      expect(contract).toContain('extends:');
      expect(contract).toContain('file: compose.common-services.yaml');
      expect(contract).toContain('service: gateway');
      expect(contract).toContain('service: subconverter');
    }
  });

  it('renders the four-service production topology', async () => {
    const config = await renderCompose();
    expect(Object.keys(config.services).sort()).toEqual(['gateway', 'linkvirel', 'redis', 'subconverter']);
    expect(config.services.subconverter.ports).toBeUndefined();
    expect(config.services.subconverter.expose).toBeUndefined();
    expectHealthBounds(config.services.subconverter);
    expectHealthBounds(config.services.gateway);
    expect(config.services.gateway.ports).toEqual([expect.objectContaining({ host_ip: '127.0.0.1', published: '19080', target: 8080 })]);
    expect(config.services.gateway.environment).toMatchObject({
      SHORT_LINKS_ENABLED: 'true', CUSTOM_BACKEND_ENABLED: 'true',
      LINKVIREL_UPSTREAM: 'http://linkvirel:28765',
      SUBCONVERTER_UPSTREAM: 'http://subconverter:25500',
      EGRESS_LISTEN_ADDR: '0.0.0.0:25502',
    });
    expect(config.services.gateway.environment.MYURLS_UPSTREAM).toBeUndefined();
    expect(config.services.gateway.environment.REDIS_URL).toBeUndefined();
    expect(config.services.subconverter.environment).toMatchObject({
      MANAGED_CONFIG_PREFIX: 'https://api.example.com', SUBCONVERTER_SECURITY_PROFILE: 'public',
      SUBCONVERTER_ALLOW_PUBLIC_UPLOAD: 'false',
      HTTPS_PROXY: 'http://gateway:25502', https_proxy: 'http://gateway:25502',
    });
  });

  it('starts the Gateway before SubConverter because SubConverter uses its egress proxy', async () => {
    const config = await renderCompose();
    expect(config.services.gateway.depends_on?.subconverter).toBeUndefined();
    expect(config.services.subconverter.depends_on).toMatchObject({
      gateway: { condition: 'service_healthy', restart: true },
    });
  });

  it('isolates service networks and does not publish the internal egress listener', async () => {
    const config = await renderCompose();
    expect(Object.keys(config.services.gateway.networks).sort()).toEqual(['default', 'shortlink', 'subconverter-egress']);
    expect(Object.keys(config.services.subconverter.networks)).toEqual(['subconverter-egress']);
    expect(config.networks['subconverter-egress'].internal).toBe(true);
    expect(Object.keys(config.services.linkvirel.networks).sort()).toEqual(['shortlink', 'shortlink-redis']);
    expect(Object.keys(config.services.redis.networks)).toEqual(['shortlink-redis']);
    for (const name of ['shortlink', 'shortlink-redis', 'subconverter-egress']) {
      expect(config.networks[name].internal).toBe(true);
    }
    expect(config.services.gateway.ports).toHaveLength(1);
    expect(config.services.gateway.ports[0].target).toBe(8080);
  });

  it('separates a new SubConverter version from the legacy volume without moving Redis', async () => {
    const legacy = await renderCompose();
    const digest = legacy.services.subconverter.image.split('@sha256:')[1];
    const versioned = await renderCompose([`SUBCONVERTER_RUNTIME_SUFFIX=-${digest}`]);
    expect(versioned.volumes['subconverter-runtime'].name).toBe(`${legacy.volumes['subconverter-runtime'].name}-${digest}`);
    expect(versioned.volumes['redis-data'].name).toBe(legacy.volumes['redis-data'].name);
  });

  it('uses the locked external images, durable Redis volume, and security defaults', async () => {
    const config = await renderCompose();
    expect(config.services.subconverter.image).toContain('@sha256:');
    expect(config.services.linkvirel.image).toContain('@sha256:');
    expect(config.services.redis.image).toContain('@sha256:');
    expect(config.volumes['redis-data']).toBeTruthy();
    expect(config.services.redis.volumes).toContainEqual(expect.objectContaining({ source: 'redis-data', target: '/data', type: 'volume' }));
    for (const [name, service] of Object.entries(config.services)) {
      expect(service.environment.TZ).toBe('Asia/Shanghai');
      expect(service.cap_drop).toContain('ALL');
      expect(service.security_opt).toContain('no-new-privileges:true');
      expect(service.read_only).toBe(true);
      if (name !== 'subconverter' && name !== 'redis') expect(service.user).toMatch(/^[1-9][0-9]*:[1-9][0-9]*$/);
    }
    for (const name of ['subconverter', 'redis']) {
      expect(config.services[name].user).toBe('0:0');
      expect(config.services[name].cap_add).toEqual(['CHOWN', 'SETUID', 'SETGID']);
    }
    expect(config.services.subconverter.volumes).toContainEqual(expect.objectContaining({ target: '/etc/passwd', read_only: true }));
    expect(config.services.subconverter.volumes).toContainEqual(expect.objectContaining({ target: '/etc/group', read_only: true }));
    const entrypoint = await readFile(new URL('scripts/subconverter-docker-entrypoint.sh', root), 'utf8');
    expect(entrypoint).toContain('chown 101:101 "$base_path"');
    expect(entrypoint).toContain('exec su -s /bin/sh -c');
    expect(entrypoint).toContain('subweb');
    expect(config.services.gateway.environment).toMatchObject({
      TURNSTILE_ENABLED: 'true',
      TURNSTILE_SITE_KEY: 'test-site-key',
      TURNSTILE_SECRET_KEY: 'test-secret-key',
    });
    expect(config.services.gateway.environment.TURNSTILE_SECRET_KEY).toBe('test-secret-key');
  });

  it('has no legacy hardened file, profiles, TLS mounts, or Nginx runtime entrypoint', async () => {
    const source = await readFile(composePath, 'utf8');
    expect(source).not.toContain('request-policy');
    expect(source).not.toContain('profiles:');
    expect(source).not.toContain('TLS_CERT_PATH');
    expect(source).not.toContain('GATEWAY_RENDERER');
  });
});
