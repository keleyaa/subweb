import { spawnSync } from 'node:child_process';
import { copyFileSync } from 'node:fs';
import { chmod, mkdir, mkdtemp, readFile, readdir, rm, stat, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { afterEach, describe, expect, it } from 'vitest';

const configurePath = fileURLToPath(new URL('../../scripts/configure.sh', import.meta.url));
const envExamplePath = fileURLToPath(new URL('../../.env.example', import.meta.url));
const gitignorePath = fileURLToPath(new URL('../../.gitignore', import.meta.url));
const temporaryDirectories = [];
const makeDirectory = async () => {
  const directory = await mkdtemp(join(tmpdir(), 'subweb-configure-'));
  temporaryDirectories.push(directory);
  return directory;
};
const runConfigure = (cwd, args, input = 'test-secret-key\n', environment = {}) => {
  const versionLockPath = join(cwd, 'versions.lock.json');
  copyFileSync(new URL('../../deploy/versions.lock.json', import.meta.url), versionLockPath);
  return spawnSync(
    'sh',
    [configurePath, ...args],
    {
      cwd,
      encoding: 'utf8',
      input,
      env: { ...process.env, VERSION_LOCK_FILE: versionLockPath, ...environment },
    },
  );
};
const baseArgs = [
  '--app-domain', 'example.com', '--api-domain', 'api.example.com', '--short-domain', 'short.example.com',
  '--turnstile-site-key', 'test-site-key', '--turnstile-secret-key-stdin',
];
const parseEnv = (contents) => Object.fromEntries(contents.trim().split('\n').filter(Boolean).map((line) => {
  const separator = line.indexOf('=');
  return [line.slice(0, separator), line.slice(separator + 1)];
}));

afterEach(async () => {
  await Promise.all(temporaryDirectories.splice(0).map((directory) => rm(directory, { recursive: true, force: true })));
});

describe('single HTTP deployment configuration', () => {
  it('documents placeholders and ignores generated local state', async () => {
    const envExample = await readFile(envExamplePath, 'utf8');
    const gitignore = await readFile(gitignorePath, 'utf8');
    expect(envExample).toContain('IP_HASH_SECRET=REPLACE_WITH_64_CHARACTER_HEX');
    expect(envExample).toContain('TURNSTILE_SITE_KEY=REPLACE_WITH_TURNSTILE_SITE_KEY');
    for (const ignoredPath of ['.runtime/', 'runtime-config/', '*.pem', '*.key']) expect(gitignore.split('\n')).toContain(ignoredPath);
  });

  it('prints its supported options without writing an environment file', async () => {
    const cwd = await makeDirectory();
    const result = runConfigure(cwd, ['--help']);

    expect(result.status, result.stderr).toBe(0);
    for (const option of [
      '--app-domain', '--api-domain', '--short-links-enabled',
      '--trusted-proxy-cidr IPv4_CIDR', '--turnstile-secret-key-stdin', '--subweb-image',
    ]) expect(result.stdout).toContain(option);
    await expect(readFile(join(cwd, '.env'), 'utf8')).rejects.toMatchObject({ code: 'ENOENT' });
  });

  it.each([
    ['missing APP domain', ['--api-domain', 'api.example.com', '--short-domain', 'short.example.com']],
    ['missing API domain', ['--app-domain', 'example.com', '--short-domain', 'short.example.com']],
    ['missing SHORT domain', ['--app-domain', 'example.com', '--api-domain', 'api.example.com']],
    ['unknown option', [...baseArgs, '--mode', 'behind-proxy']],
    ['scheme in domain', ['--app-domain', 'https://example.com', '--api-domain', 'api.example.com', '--short-domain', 'short.example.com']],
    ['path in domain', ['--app-domain', 'example.com/path', '--api-domain', 'api.example.com', '--short-domain', 'short.example.com']],
    ['identical domains', ['--app-domain', 'example.com', '--api-domain', 'example.com', '--short-domain', 'short.example.com']],
    ['duplicate APP domain', [...baseArgs, '--app-domain', 'other.example.com']],
    ['TLS option', [...baseArgs, '--tls-cert', '/tmp/cert.pem']],
    ['invalid Subweb port', [...baseArgs, '--subweb-port', '65536']],
    ['non-loopback HTTP API URL', [...baseArgs, '--api-url', 'http://example.com']],
    ['API URL userinfo', [...baseArgs, '--api-url', 'https://user@example.com']],
    ['trusted proxy CIDR with host bits', [...baseArgs, '--trusted-proxy-cidr', '192.168.1.1/24']],
    ['trusted proxy CIDR with leading-zero octet', [...baseArgs, '--trusted-proxy-cidr', '192.168.001.0/24']],
  ])('rejects %s without creating an environment file', async (_name, args) => {
    const cwd = await makeDirectory();
    const result = runConfigure(cwd, args);
    expect(result.status).not.toBe(0);
    await expect(readFile(join(cwd, '.env'), 'utf8')).rejects.toMatchObject({ code: 'ENOENT' });
    expect((await readdir(cwd)).filter((name) => name.includes('.tmp.'))).toEqual([]);
  });

  it('requires Node runtime-image validation before it reads a Turnstile secret', async () => {
    const cwd = await makeDirectory();
    const binDirectory = join(cwd, 'bin');
    const nodePath = join(binDirectory, 'node');
    const nodeLog = join(cwd, 'node.log');
    await mkdir(binDirectory);
    await writeFile(nodePath, `#!/bin/sh
printf '%s\\n' "$*" > "$NODE_LOG"
exit 23
`);
    await chmod(nodePath, 0o755);

    const result = runConfigure(cwd, baseArgs, '', {
      NODE_LOG: nodeLog,
      PATH: `${binDirectory}:${process.env.PATH}`,
    });

    expect(result.status).not.toBe(0);
    expect(result.stderr).toContain('Node.js 24 or newer is required to validate locked runtime images.');
    expect(result.stderr).not.toContain('Turnstile secret key must be provided on stdin.');
    expect(await readFile(nodeLog, 'utf8')).toBe('--version\n');
    await expect(readFile(join(cwd, '.env'), 'utf8')).rejects.toMatchObject({ code: 'ENOENT' });
    expect(await readdir(cwd)).not.toContain('.env.lock');
    expect(await readdir(cwd)).not.toContain('versions.lock.json.lock');
  });

  it('rejects malformed lock handoffs without releasing either parent lock', async () => {
    const cwd = await makeDirectory();
    const environmentLockDirectory = join(cwd, '.env.lock');
    const versionLockDirectory = join(cwd, 'versions.lock.json.lock');
    const environmentLockToken = `${environmentLockDirectory}/parent`;
    const versionLockToken = `${versionLockDirectory}/parent`;
    const environmentOwner = `${process.pid}|${environmentLockToken}\n`;
    const versionOwner = `${process.pid}|${versionLockToken}\n`;
    await mkdir(environmentLockDirectory);
    await mkdir(versionLockDirectory);
    await writeFile(join(environmentLockDirectory, 'owner'), environmentOwner);
    await writeFile(join(versionLockDirectory, 'owner'), versionOwner);

    const result = runConfigure(cwd, baseArgs, 'test-secret-key\n', {
      SUBWEB_ENV_LOCK_HELD: '1',
      SUBWEB_ENV_LOCK_DIRECTORY: environmentLockDirectory,
      SUBWEB_ENV_LOCK_TOKEN: environmentLockToken,
      SUBWEB_VERSION_LOCK_HELD: '1',
      SUBWEB_VERSION_LOCK_DIRECTORY: versionLockDirectory,
      SUBWEB_VERSION_LOCK_TOKEN: `${versionLockToken}-invalid`,
    });

    expect(result.status).not.toBe(0);
    expect(await readFile(join(environmentLockDirectory, 'owner'), 'utf8')).toBe(environmentOwner);
    expect(await readFile(join(versionLockDirectory, 'owner'), 'utf8')).toBe(versionOwner);
  });

  it('allows short links to be disabled without short-link domains or secrets', async () => {
    const cwd = await makeDirectory();
    const result = runConfigure(cwd, [
      '--app-domain', 'example.com', '--api-domain', 'api.example.com',
      '--short-links-enabled', 'false', '--custom-backend-enabled', 'false',
    ]);
    const env = parseEnv(await readFile(join(cwd, '.env'), 'utf8'));
    expect(result.status, `${result.stdout}\\n${result.stderr}`).toBe(0);
    expect(env).toMatchObject({
      APP_DOMAIN: 'example.com', API_DOMAIN: 'api.example.com', API_URL: 'https://api.example.com',
      SHORT_LINKS_ENABLED: 'false', CUSTOM_BACKEND_ENABLED: 'false',
    });
    for (const omitted of ['SHORT_DOMAIN', 'TURNSTILE_SITE_KEY', 'TURNSTILE_SECRET_KEY', 'IP_HASH_SECRET']) {
      expect(env[omitted]).toBeUndefined();
    }
    expect(await readdir(cwd)).not.toContain('.env.lock');
    expect(await readdir(cwd)).not.toContain('versions.lock.json.lock');
  });

  it.each([
    ['short links', ['--short-links-enabled', 'maybe']],
    ['custom backend', ['--custom-backend-enabled', '1']],
  ])('rejects invalid %s feature values', async (_name, featureArgs) => {
    const cwd = await makeDirectory();
    const result = runConfigure(cwd, [...baseArgs, ...featureArgs]);
    expect(result.status).not.toBe(0);
    await expect(readFile(join(cwd, '.env'), 'utf8')).rejects.toMatchObject({ code: 'ENOENT' });
  });

  it('writes the fixed three-domain configuration with private generated secrets', async () => {
    const cwd = await makeDirectory();
    const result = runConfigure(cwd, baseArgs, 'test-secret-key\n', { TMPDIR: cwd });
    expect((await readdir(cwd)).filter((name) => /^(?:subweb-version-lock\.|(?:\.env|versions\.lock\.json)\.lock(?:$|\.candidate\.))/u.test(name))).toEqual([]);
    const envPath = join(cwd, '.env');
    const env = parseEnv(await readFile(envPath, 'utf8'));
    expect(result.status).toBe(0);
    expect(env).toMatchObject({
      APP_DOMAIN: 'example.com', API_DOMAIN: 'api.example.com', SHORT_DOMAIN: 'short.example.com',
      API_URL: 'https://api.example.com',
      TURNSTILE_SITE_KEY: 'test-site-key', TURNSTILE_SECRET_KEY: 'test-secret-key',
      SUBCONVERTER_IMAGE: 'ghcr.io/aethersailor/subconverter-extended:v1.11.12@sha256:e2dc3ec6de26e5a1b239157639cc0f7f208fc3db38789c46e417d04201dda698',
    });
    expect(env.TURNSTILE_HOSTNAME).toBeUndefined();
    for (const removed of ['COMPOSE_PROFILES', 'DOMAIN_MODE', 'PUBLIC_SCHEME', 'GATEWAY_MODE', 'TLS_CERT_PATH', 'TLS_KEY_PATH']) expect(env[removed]).toBeUndefined();
    expect(env.TRUSTED_PROXY_CIDR).toBeUndefined();
    expect(env.IP_HASH_SECRET).toMatch(/^[0-9a-f]{64}$/);
    expect((await stat(envPath)).mode & 0o777).toBe(0o600);
    expect(`${result.stdout}${result.stderr}`).not.toContain(env.IP_HASH_SECRET);
    expect(`${result.stdout}${result.stderr}`).not.toContain(env.TURNSTILE_SECRET_KEY);
  });

  it('accepts a network-aligned trusted proxy CIDR', async () => {
    const cwd = await makeDirectory();
    const result = runConfigure(cwd, [...baseArgs, '--trusted-proxy-cidr', '172.16.16.0/20']);

    expect(result.status, result.stderr).toBe(0);
    expect(parseEnv(await readFile(join(cwd, '.env'), 'utf8')).TRUSTED_PROXY_CIDR).toBe('172.16.16.0/20');
  });

  it('preserves image overrides, valid secrets, and explicit image selection', async () => {
    const cwd = await makeDirectory();
    const image = 'docker.io/keleyaa/subweb:sha-2bf1a9f';
    expect(runConfigure(cwd, [...baseArgs, '--subweb-image', image, '--trusted-proxy-cidr', '172.18.0.1/32']).status).toBe(0);
    const original = parseEnv(await readFile(join(cwd, '.env'), 'utf8'));
    expect(original.SUBWEB_IMAGE).toBe(image);
    expect(runConfigure(cwd, [...baseArgs].map((value) => value.replace('example.com', 'new.example.com'))).status).toBe(0);
    const preserved = parseEnv(await readFile(join(cwd, '.env'), 'utf8'));
    expect(preserved.SUBWEB_IMAGE).toBe(image);
    expect(preserved.IP_HASH_SECRET).toBe(original.IP_HASH_SECRET);
    expect(preserved.TRUSTED_PROXY_CIDR).toBe('172.18.0.1/32');
  });

  it('preserves operator settings that configure.sh does not manage', async () => {
    const cwd = await makeDirectory();
    await writeFile(join(cwd, '.env'), [
      'APP_DOMAIN=stale.example.com',
      'LOG_LEVEL=warn',
      'CONVERSION_MAX_CONCURRENCY_PER_IP=3',
      'EGRESS_ALLOWED_HOSTS=challenges.cloudflare.com,cdn.example.com',
      'LOG_LEVEL=warn',
      '',
    ].join('\n'), { mode: 0o600 });

    const result = runConfigure(cwd, baseArgs);

    expect(result.status, result.stderr).toBe(0);
    const contents = await readFile(join(cwd, '.env'), 'utf8');
    const environment = parseEnv(contents);
    expect(environment.LOG_LEVEL).toBe('warn');
    expect(environment.CONVERSION_MAX_CONCURRENCY_PER_IP).toBe('3');
    expect(environment.EGRESS_ALLOWED_HOSTS).toBe('challenges.cloudflare.com,cdn.example.com');
    expect(environment.SHORT_LINK_TTL_SECONDS).toBe('7776000');
    expect(contents.match(/^LOG_LEVEL=/gmu)).toHaveLength(1);
    // Managed keys stay authoritative: the validated inputs replace the old ones.
    expect(environment.APP_DOMAIN).toBe('example.com');
    expect(environment.SHORT_DOMAIN).toBe('short.example.com');
  });

  it('propagates the final short-link TTL into the Linkvirel configuration', async () => {
    const cwd = await makeDirectory();
    expect(runConfigure(cwd, baseArgs).status).toBe(0);
    const generated = await readFile(join(cwd, '.env'), 'utf8');
    const custom = generated.replace(/^SHORT_LINK_TTL_SECONDS=.*$/gmu, 'SHORT_LINK_TTL_SECONDS=86400');
    await writeFile(join(cwd, '.env'), custom, { mode: 0o600 });

    const result = runConfigure(cwd, baseArgs);

    expect(result.status, result.stderr).toBe(0);
    const environment = parseEnv(await readFile(join(cwd, '.env'), 'utf8'));
    expect(environment.SHORT_LINK_TTL_SECONDS).toBe('86400');
    const linkvirel = parseEnv(await readFile(join(cwd, 'linkvirel.env'), 'utf8'));
    expect(linkvirel.LINKVIREL_SHORT_TTL_SECS).toBe('86400');
  });

  it('fails closed when the preserved short-link TTL is invalid', async () => {
    const cwd = await makeDirectory();
    await writeFile(join(cwd, '.env'), 'SHORT_LINK_TTL_SECONDS=0\n', { mode: 0o600 });

    const result = runConfigure(cwd, baseArgs);

    expect(result.status).not.toBe(0);
    expect(result.stderr).toContain('SHORT_LINK_TTL_SECONDS');
    await expect(stat(join(cwd, 'linkvirel.env'))).rejects.toMatchObject({ code: 'ENOENT' });
  });

  it('replaces external runtime image overrides with the version-lock contract', async () => {
    const cwd = await makeDirectory();
    await writeFile(join(cwd, '.env'), [
      'SUBCONVERTER_IMAGE=ghcr.io/aethersailor/subconverter-extended:v1.11.12',
      'SUBWEB_IMAGE=docker.io/keleyaa/subweb:sha-2bf1a9f',
      `IP_HASH_SECRET=${'a'.repeat(64)}`,
      'TURNSTILE_SITE_KEY=test-site-key', 'TURNSTILE_SECRET_KEY=test-secret-key', '',
    ].join('\n'), { mode: 0o600 });
    expect(runConfigure(cwd, baseArgs).status).toBe(0);
    const contents = await readFile(join(cwd, '.env'), 'utf8');
    expect(contents).toContain('SUBCONVERTER_IMAGE=ghcr.io/aethersailor/subconverter-extended:v1.11.12@sha256:e2dc3ec6de26e5a1b239157639cc0f7f208fc3db38789c46e417d04201dda698');
    expect(contents).not.toContain('MYURLS_IMAGE=');
    expect(contents).toContain('REDIS_IMAGE=');
    expect(contents.match(/^SUBCONVERTER_IMAGE=/gmu)).toHaveLength(1);
    expect(contents).toContain('SUBWEB_IMAGE=docker.io/keleyaa/subweb:sha-2bf1a9f');
  });

  it('does not source an existing environment file or accept malformed secrets', async () => {
    const cwd = await makeDirectory();
    const marker = join(cwd, 'sourced-marker');
    const original = `IP_HASH_SECRET=$(touch ${marker})\nTURNSTILE_SECRET_KEY=${'a'.repeat(64)}\n`;
    await writeFile(join(cwd, '.env'), original, { mode: 0o600 });
    expect(runConfigure(cwd, baseArgs).status).not.toBe(0);
    await expect(readFile(marker)).rejects.toMatchObject({ code: 'ENOENT' });
    expect(await readFile(join(cwd, '.env'), 'utf8')).toBe(original);
  });

  it('rotates secrets only when explicitly requested', async () => {
    const cwd = await makeDirectory();
    expect(runConfigure(cwd, baseArgs).status).toBe(0);
    const original = parseEnv(await readFile(join(cwd, '.env'), 'utf8'));
    expect(runConfigure(cwd, [...baseArgs, '--rotate-secrets']).status).toBe(0);
    const rotated = parseEnv(await readFile(join(cwd, '.env'), 'utf8'));
    expect(rotated.IP_HASH_SECRET).not.toBe(original.IP_HASH_SECRET);
  });
});
