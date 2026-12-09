import { spawnSync } from 'node:child_process';
import { readFile } from 'node:fs/promises';
import { writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { describe, expect, it } from 'vitest';

const root = new URL('../../', import.meta.url);
const composePath = new URL('../../compose.yaml', import.meta.url).pathname;
const shortlinksPath = new URL('../../compose.shortlinks.yaml', import.meta.url).pathname;
const runtimeImages = {
  LINKVIREL_IMAGE: 'docker.io/keleyaa/linkvirel:v1.0.0@sha256:7e0026510aa3a9ff99571b9facf896fc420865d1e3b98f0c4e76deecdaed0927',
  REDIS_IMAGE: 'docker.io/library/redis:8-alpine@sha256:5af80107c1eeecb484a2269b80a26d12bfa6521787da4663bd9f19f60a163483',
  SUBCONVERTER_IMAGE: 'ghcr.io/keleyaa/subweb-subconverter@sha256:fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210',
};
const linkvirelEnvPath = join(tmpdir(), `subweb-linkvirel-${process.pid}.env`);
writeFileSync(linkvirelEnvPath, [
  'LINKVIREL_CORS_ENABLED=false',
  'LINKVIREL_PUBLIC_BASE_URLS=\'["https://short.example.com"]\'',
  'LINKVIREL_REDIS_HOST=redis', 'LINKVIREL_REDIS_PORT=6379', 'LINKVIREL_REDIS_DB=0',
  'LINKVIREL_REDIS_PASSWORD=redis-password', 'LINKVIREL_PORT=28765',
  'LINKVIREL_API_TOKEN=linkvirel-token', 'LINKVIREL_SHORT_TTL_SECS=7776000',
  'LINKVIREL_REDIRECT_STATUS=302', 'LINKVIREL_CACHE_CAPACITY=5000',
  'LINKVIREL_REDIS_CONNECTIONS=2', 'LINKVIREL_REDIS_MAX_INFLIGHT=256',
  'LINKVIREL_MAX_CONCURRENT_REQUESTS=512', 'LINKVIREL_LOG_FILTER=warn,linkvirel=info', '',
].join('\n'));

const renderCompose = (files = [composePath, shortlinksPath], values = {}) => {
  const env = {
    ...process.env,
    APP_DOMAIN: 'app.example.com',
    API_DOMAIN: 'api.example.com',
    API_URL: 'https://api.example.com',
    SHORT_DOMAIN: 'short.example.com',
    IP_HASH_SECRET: '0123456789abcdef'.repeat(4),
    TURNSTILE_SITE_KEY: 'test-site-key',
    TURNSTILE_SECRET_KEY: 'test-secret-key',
    LINKVIREL_API_TOKEN: 'linkvirel-token',
    SHORTLINK_REDIS_PASSWORD: 'redis-password',
    LINKVIREL_ENV_FILE: linkvirelEnvPath,
    ...runtimeImages,
    ...values,
  };
  for (const name of [
    'SUBWEB_IMAGE',
    'SUBWEB_PORT',
    'TRUSTED_PROXY_CIDR',
    'MYURLS_TRUST_PROXY_CIDR',
    'SHORT_LINKS_ENABLED',
    'CUSTOM_BACKEND_ENABLED',
    'COMPOSE_FILE',
  ]) delete env[name];
  const fileArgs = files.flatMap((file) => ['-f', file]);
  const result = spawnSync('docker', ['compose', ...fileArgs, 'config', '--format', 'json'], {
    cwd: root.pathname,
    encoding: 'utf8',
    env,
  });
  expect(result.status, result.stderr).toBe(0);
  return JSON.parse(result.stdout);
};

describe('unified Compose deployment', () => {
  it('renders the four-service production topology with one loopback entrypoint', () => {
    const config = renderCompose();
    expect(Object.keys(config.services).sort()).toEqual(['gateway', 'linkvirel', 'redis', 'subconverter']);
    expect(config.services.gateway.ports).toEqual([
      expect.objectContaining({ host_ip: '127.0.0.1', published: '18080', target: 8080 }),
    ]);
    expect(config.services.subconverter.ports).toBeUndefined();
    expect(config.services.gateway.environment).toMatchObject({
      API_URL: 'https://api.example.com',
      APP_DOMAIN: 'app.example.com',
      API_DOMAIN: 'api.example.com',
      SHORT_DOMAIN: 'short.example.com',
      EGRESS_LISTEN_ADDR: '0.0.0.0:25502',
      SUBCONVERTER_UPSTREAM: 'http://subconverter:25500',
      LINKVIREL_UPSTREAM: 'http://linkvirel:28765',
      TURNSTILE_ENABLED: 'true',
    });
    expect(config.services.gateway.environment.MYURLS_UPSTREAM).toBeUndefined();
    expect(config.services.gateway.environment.REDIS_URL).toBeUndefined();
    expect(config.services.gateway.volumes).toBeUndefined();
    expect(config.services.redis.volumes).toEqual([
      expect.objectContaining({ source: 'redis-data', target: '/data' }),
    ]);
  });

  it('keeps the Gateway, data, and egress networks isolated', () => {
    const config = renderCompose();
    expect(Object.keys(config.services.gateway.networks).sort()).toEqual([
      'default',
      'shortlink',
      'subconverter-egress',
    ]);
    expect(Object.keys(config.services.linkvirel.networks).sort()).toEqual(['shortlink', 'shortlink-redis']);
    expect(Object.keys(config.services.redis.networks)).toEqual(['shortlink-redis']);
    expect(config.networks.shortlink.internal).toBe(true);
    expect(config.networks['shortlink-redis'].internal).toBe(true);
    expect(Object.keys(config.services.subconverter.networks)).toEqual(['subconverter-egress']);
    expect(config.networks['subconverter-egress'].internal).toBe(true);
  });

  it('renders only Gateway and SubConverter when short links are disabled', () => {
    const config = renderCompose([composePath], { SHORT_LINKS_ENABLED: 'false' });
    expect(Object.keys(config.services).sort()).toEqual(['gateway', 'subconverter']);
    expect(config.services.gateway.environment.SHORT_LINKS_ENABLED).toBe('false');
    expect(config.services.gateway.environment.LINKVIREL_UPSTREAM).toBeUndefined();
    expect(config.networks.shortlink).toBeUndefined();
    expect(config.networks['shortlink-redis']).toBeUndefined();
  });

  it('uses read-only non-root security defaults with baked SubConverter image', () => {
    const config = renderCompose();
    for (const [name, service] of Object.entries(config.services)) {
      expect(service.read_only, name).toBe(true);
      expect(service.cap_drop, name).toContain('ALL');
      expect(service.security_opt, name).toContain('no-new-privileges:true');
      if (name !== 'redis') expect(service.user, name).toMatch(/^[1-9][0-9]*:[1-9][0-9]*$/);
    }

    const subconverter = config.services.subconverter;
    expect(subconverter.user).toBe('101:101');
    expect(subconverter.cap_add).toBeUndefined();
    expect(subconverter.volumes).toBeUndefined();
  });

  it('uses hardened Dockerfiles for Gateway and SubConverter', async () => {
    const [compose, dockerfile, subconverterDockerfile] = await Promise.all([
      readFile(new URL('../../compose.yaml', import.meta.url), 'utf8'),
      readFile(new URL('../../Dockerfile', import.meta.url), 'utf8'),
      readFile(new URL('../../Dockerfile.subconverter', import.meta.url), 'utf8'),
    ]);
    expect(compose).toContain('dockerfile: Dockerfile');
    expect(compose).toContain('dockerfile: Dockerfile.subconverter');
    expect(dockerfile).toContain('FROM golang:1.27-alpine@sha256:');
    expect(dockerfile).toContain('FROM gcr.io/distroless/static-debian12:nonroot@sha256:');
    expect(dockerfile).toContain('EXPOSE 8080 25502 25503');
    expect(dockerfile).toContain('ENTRYPOINT ["/app/gateway"]');
    expect(subconverterDockerfile).toContain('FROM ghcr.io/aethersailor/subconverter-extended:');
    expect(subconverterDockerfile).toContain('USER 101:101');
  });
});
