import { spawnSync } from 'node:child_process';
import { mkdtemp, readFile, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

const root = new URL('../../', import.meta.url);
const composePath = new URL('compose.yaml', root).pathname;
const shortlinksPath = new URL('compose.shortlinks.yaml', root).pathname;
const managedPath = new URL('compose.managed.yaml', root).pathname;
const testSecret = '0123456789abcdef'.repeat(4);
const composeVariableNames = [
  'API_DOMAIN', 'API_URL', 'APP_DOMAIN', 'COMPOSE_FILE', 'CONVERSION_DNS_TIMEOUT_MS',
  'CONVERSION_EGRESS_CONNECT_TIMEOUT_MS', 'CONVERSION_MAX_CONCURRENCY', 'CONVERSION_MAX_CONCURRENCY_PER_IP',
  'CONVERSION_MAX_REQUEST_BYTES', 'EGRESS_ALLOWED_HOSTS',
  'CONVERSION_MAX_RESPONSE_BYTES', 'CONVERSION_RATE_LIMIT', 'CONVERSION_RATE_WINDOW_SECONDS',
  'CONVERSION_REQUEST_TIMEOUT_MS', 'CUSTOM_BACKEND_ENABLED', 'IP_HASH_SECRET', 'LOG_LEVEL', 'SHORT_DOMAIN',
  'SHORT_LINKS_ENABLED', 'SHORT_LINK_TTL_SECONDS', 'LINKVIREL_API_TOKEN',
  'LINKVIREL_IMAGE', 'REDIS_IMAGE', 'SHORTLINK_REDIS_PASSWORD', 'LINKVIREL_ENV_FILE',
  'SUBCONVERTER_IMAGE', 'SUBWEB_IMAGE', 'SUBWEB_PORT', 'TRUSTED_PROXY_CIDR',
  'TURNSTILE_ENABLED', 'TURNSTILE_SECRET_KEY', 'TURNSTILE_SITE_KEY',
  'MANAGED_SUBSCRIPTIONS_ADMIN_TOKEN', 'MANAGED_SUBSCRIPTIONS_ALLOW_SNAPSHOTS',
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

const renderCompose = async (files = [composePath, shortlinksPath], extra = []) => {
  const envPath = join(fixtureDirectory, 'stack.env');
  await writeFile(envPath, [
    'APP_DOMAIN=app.example.com', 'API_DOMAIN=api.example.com', 'API_URL=https://api.example.com',
    'SHORT_DOMAIN=short.example.com', 'SHORT_LINKS_ENABLED=true', 'CUSTOM_BACKEND_ENABLED=true',
    'SUBWEB_IMAGE=subweb:ci', 'SUBWEB_PORT=19080',
    'SUBCONVERTER_IMAGE=subweb-subconverter:ci',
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
  const fileArgs = files.flatMap((file) => ['-f', file]);
  const result = spawnSync('docker', ['compose', ...fileArgs, '--env-file', envPath, 'config', '--format', 'json'], {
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
  it('layers shortlinks and managed overlays cleanly over the core two-service compose.yaml', async () => {
    const [base, shortlinks, managed] = await Promise.all([
      readFile(composePath, 'utf8'),
      readFile(shortlinksPath, 'utf8'),
      readFile(managedPath, 'utf8'),
    ]);

    expect(base).toContain('gateway:');
    expect(base).toContain('subconverter:');
    expect(shortlinks).toContain('linkvirel:');
    expect(shortlinks).toContain('redis:');
    expect(managed).toContain('managed-subscriptions:/app/managed-subscriptions');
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
    expect(config.services.subconverter.environment).toMatchObject({
      MANAGED_CONFIG_PREFIX: 'https://api.example.com', SUBCONVERTER_SECURITY_PROFILE: 'public',
      SUBCONVERTER_ALLOW_PUBLIC_UPLOAD: 'false',
      HTTPS_PROXY: 'http://gateway:25502', https_proxy: 'http://gateway:25502',
    });
    expect(config.services.subconverter.user).toBe('101:101');
    expect(config.services.subconverter.volumes).toBeUndefined();
  });

  it('starts the Gateway before SubConverter because SubConverter uses its egress proxy', async () => {
    const config = await renderCompose();
    expect(config.services.gateway.depends_on?.subconverter).toBeUndefined();
    expect(config.services.subconverter.depends_on).toMatchObject({
      gateway: { condition: 'service_healthy', restart: true },
    });
  });

  it('supports composing the managed subscriptions overlay', async () => {
    const config = await renderCompose([composePath, shortlinksPath, managedPath], [
      `MANAGED_SUBSCRIPTIONS_ADMIN_TOKEN=${testSecret}`,
      'MANAGED_SUBSCRIPTIONS_ALLOW_SNAPSHOTS=false',
    ]);
    expect(config.services.gateway.environment.MANAGED_SUBSCRIPTIONS_DIRECTORY).toBe('/app/managed-subscriptions');
    expect(config.services.gateway.volumes).toEqual([
      expect.objectContaining({ source: 'managed-subscriptions', target: '/app/managed-subscriptions' }),
    ]);
  });
});
