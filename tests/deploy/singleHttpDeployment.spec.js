import { readFile } from 'node:fs/promises';
import { describe, expect, it } from 'vitest';

const root = new URL('../../', import.meta.url);
const rootFile = (path) => new URL(path, root);

describe('single HTTP deployment contract', () => {
  it('enforces distinct domains and immutable images in subwebctl without direct TLS flags', async () => {
    const [initGo, mainGo] = await Promise.all([
      readFile(rootFile('services/gateway/internal/ctl/init.go'), 'utf8'),
      readFile(rootFile('services/gateway/cmd/subwebctl/main.go'), 'utf8'),
    ]);

    expect(initGo).toContain('SHORT_DOMAIN, APP_DOMAIN, and API_DOMAIN must be distinct');
    expect(mainGo).not.toContain('--tls-cert');
    expect(mainGo).not.toContain('--tls-key');
    expect(mainGo).toContain('--turnstile-secret-key-stdin');
  });

  it('runs one loopback gateway and keeps private services unpublished across layered Compose', async () => {
    const [compose, shortlinks, managed] = await Promise.all([
      readFile(rootFile('compose.yaml'), 'utf8'),
      readFile(rootFile('compose.shortlinks.yaml'), 'utf8'),
      readFile(rootFile('compose.managed.yaml'), 'utf8'),
    ]);

    expect(compose).toContain('  gateway:');
    expect(compose).toContain('  subconverter:');
    expect(compose).toContain('127.0.0.1:${SUBWEB_PORT:-18080}:8080');
    expect(compose).toContain('dockerfile: Dockerfile.subconverter');
    expect(compose).toContain('user: "101:101"');
    expect(compose).not.toContain('  myurls:');
    expect(compose).not.toContain('  request-policy:');
    expect(compose).not.toContain('gateway-tls:');
    expect(compose).not.toContain('TLS_CERT_PATH');
    expect(compose).not.toContain('TLS_KEY_PATH');
    expect(shortlinks).toContain('  linkvirel:');
    expect(shortlinks).toContain('  redis:');
    expect(shortlinks).toContain('redis-data:');
    expect(managed).toContain('MANAGED_SUBSCRIPTIONS_DIRECTORY');
  });

  it('starts the Go Gateway without a runtime Nginx renderer or direct TLS configuration', async () => {
    const dockerfile = await readFile(rootFile('Dockerfile'), 'utf8');

    expect(dockerfile).toContain('EXPOSE 8080 25502 25503');
    expect(dockerfile).not.toContain('EXPOSE 8080 8443');
    await expect(readFile(rootFile('start.sh'), 'utf8')).rejects.toThrow();
    await expect(readFile(rootFile('scripts/render-gateway-config.sh'), 'utf8')).rejects.toThrow();
  });
});
