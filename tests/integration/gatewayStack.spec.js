import { spawnSync } from 'node:child_process';
import { readFile } from 'node:fs/promises';
import { describe, expect, it } from 'vitest';

const root = new URL('../../', import.meta.url).pathname;
const verifier = new URL('../../scripts/verify-integrated-stack.sh', import.meta.url).pathname;
const testCompose = new URL('../../compose.test.yaml', import.meta.url).pathname;
const unifiedVerifier = new URL('../../scripts/verify-unified-stack.sh', import.meta.url).pathname;

describe('unified Docker Gateway stack entrypoint', () => {
  it.each([
    [['--mode']],
    [['--mode', 'behind-proxy']],
    [['--unexpected']],
  ])('rejects invalid verifier arguments before contacting Docker: %j', (args) => {
    const result = spawnSync('sh', [verifier, ...args], {
      cwd: root,
      encoding: 'utf8',
      env: { ...process.env, PATH: '/usr/bin:/bin:/usr/sbin:/sbin' },
    });

    expect(result.status).not.toBe(0);
    expect(`${result.stdout}${result.stderr}`).toContain('Usage: verify-integrated-stack.sh');
    expect(`${result.stdout}${result.stderr}`).not.toMatch(/docker: not found/i);
  });

  it('delegates the stable integration entrypoint to unified production smoke verification', async () => {
    const [entrypoint, source] = await Promise.all([
      readFile(verifier, 'utf8'),
      readFile(unifiedVerifier, 'utf8'),
    ]);

    expect(entrypoint).toContain('exec "$script_directory/verify-unified-stack.sh"');
    for (const contract of [
      'compose.yaml',
      'compose.shortlinks.yaml',
      'compose.test.yaml',
      'request app.test',
      'request api.app.test',
      'request short.test',
      'short-api/links',
      'short.test',
      'subconverter',
      'gateway',
      'disabled profile',
    ]) {
      expect(source).toContain(contract);
    }
    for (const legacyContract of [
      'compose.hardened.yaml',
      'request-policy',
      'Dockerfile.simple',
      'nginx/',
    ]) {
      expect(source).not.toContain(legacyContract);
    }
  });

  it('keeps the short-link contract for the layered stack', async () => {
    const [shortlinks, test] = await Promise.all([
      readFile(new URL('../../compose.shortlinks.yaml', import.meta.url), 'utf8'),
      readFile(testCompose, 'utf8'),
    ]);

    expect(shortlinks).toContain('LINKVIREL_UPSTREAM: "http://linkvirel:28765"');
    expect(shortlinks).toContain('TURNSTILE_ENABLED: "true"');
    expect(shortlinks).not.toContain('MYURLS_UPSTREAM');
    expect(shortlinks).not.toContain('REDIS_URL');
    expect(test).toContain('TURNSTILE_ENABLED: "false"');
    expect(test).not.toContain('TEST_STORE');
  });

  it('bakes a local SubConverter default external config into Dockerfile.subconverter', async () => {
    const dockerfile = await readFile(
      new URL('../../Dockerfile.subconverter', import.meta.url),
      'utf8',
    );

    expect(dockerfile).toContain('/base/base/subweb/default.ini');
    const policy = await readFile(new URL('../../deploy/subconverter/policy/default.ini', import.meta.url), 'utf8');
    expect(policy).toContain('clash_rule_base=base/subweb/clash.yaml');
    expect(policy).toContain('stash_rule_base=base/subweb/stash.yaml');
    expect(policy).toContain('ruleset=漏网之鱼,[]FINAL');
    expect(policy).not.toMatch(/https?:\/\//);
    expect(dockerfile).toContain('default_external_config = "/base/base/subweb/default.ini"');
    expect(dockerfile).toContain('surge_policy_path = false');
    expect(dockerfile).not.toContain('custom_proxy_group=!!import:');
    expect(dockerfile).not.toContain('default_external_config = ""');
    expect(dockerfile).not.toContain('testingcf.jsdelivr.net');
  });
});
