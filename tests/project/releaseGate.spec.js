import fs from 'node:fs';
import { readFile } from 'node:fs/promises';
import path from 'node:path';
import { tmpdir } from 'node:os';
import { spawnSync } from 'node:child_process';
import { describe, expect, it } from 'vitest';
import { verifyEvidence } from '../../scripts/verify-evidence.mjs';
import {
  dockerComposeConfigTimeoutMs,
  runDockerComposeConfig,
  verifyDockerfile,
  verifyRenderedCompose,
} from '../../scripts/verify-production-readiness.mjs';
import { resolveRuntimeImages } from '../../scripts/runtime-image-contract.mjs';

const root = path.resolve(import.meta.dirname, '../..');
const lock = JSON.parse(fs.readFileSync(path.join(root, 'deploy/versions.lock.json'), 'utf8'));
const secureService = (service) => ({
  read_only: true,
  cap_drop: ['ALL'],
  security_opt: ['no-new-privileges:true'],
  user: '101:101',
  ...service,
});
const renderedProfile = (shortLinksEnabled) => {
  const images = resolveRuntimeImages(lock);
  const gateway = secureService({
    build: { dockerfile: 'Dockerfile' },
    ports: [{ host_ip: '127.0.0.1', target: 8080, published: 8080 }],
    networks: shortLinksEnabled
      ? { default: {}, 'subconverter-egress': {}, shortlink: {} }
      : { default: {}, 'subconverter-egress': {} },
    depends_on: shortLinksEnabled ? { linkvirel: { condition: 'service_healthy', restart: true } } : undefined,
    environment: shortLinksEnabled
      ? {
        EGRESS_LISTEN_ADDR: '0.0.0.0:25502', EGRESS_RESTRICTED_LISTEN_ADDR: '0.0.0.0:25503',
        SHORT_LINKS_ENABLED: 'true', APP_DOMAIN: 'app.example.test', SHORT_DOMAIN: 'short.example.test',
        LINKVIREL_UPSTREAM: 'http://linkvirel:28765', LINKVIREL_API_TOKEN: 'linkvirel-token',
        TURNSTILE_ENABLED: 'true', TURNSTILE_SITE_KEY: 'site-key', TURNSTILE_SECRET_KEY: 'secret-key',
      }
      : { EGRESS_LISTEN_ADDR: '0.0.0.0:25502', SHORT_LINKS_ENABLED: 'false' },
  });
  const subconverter = secureService({
    user: '0:0', cap_add: ['CHOWN', 'SETGID', 'SETUID'], image: images.SUBCONVERTER_IMAGE,
    networks: { 'subconverter-egress': {} }, environment: { HTTPS_PROXY: 'http://gateway:25502' },
  });
  if (!shortLinksEnabled) {
    return {
      services: { gateway, subconverter },
      networks: { 'subconverter-egress': { internal: true } },
    };
  }
  const linkvirel = secureService({
    image: images.LINKVIREL_IMAGE, mem_limit: '67108864',
    networks: { shortlink: {}, 'shortlink-redis': {} },
    depends_on: { redis: { condition: 'service_healthy' } },
    healthcheck: { test: ['CMD', 'Linkvirel'] },
    environment: { TZ: 'Asia/Shanghai' },
  });
  const redis = secureService({
    image: images.REDIS_IMAGE, mem_limit: '335544320', user: '0:0',
    cap_add: ['CHOWN', 'SETGID', 'SETUID'], command: ['redis-server'], volumes: ['redis-data:/data'],
    networks: { 'shortlink-redis': {} }, healthcheck: { test: ['CMD', 'redis-cli'] },
    environment: { TZ: 'Asia/Shanghai' },
  });
  return {
    services: { gateway, linkvirel, redis, subconverter },
    networks: {
      'subconverter-egress': { internal: true },
      shortlink: { internal: true },
      'shortlink-redis': { internal: true },
    },
  };
};
const withEnvironmentValue = (rendered, serviceName, name, value) => ({
  ...rendered,
  services: {
    ...rendered.services,
    [serviceName]: {
      ...rendered.services[serviceName],
      environment: { ...rendered.services[serviceName].environment, [name]: value },
    },
  },
});
const renderedErrors = (rendered, profile) => {
  const errors = [];
  verifyRenderedCompose(rendered, profile, lock, errors);
  return errors;
};

describe('release evidence and command gate', () => {
  it('accepts only truthful deployment evidence states', () => {
    expect(verifyEvidence({ root })).toEqual([]);
  });

  it('runs release stages in fail-fast dependency order', () => {
    const source = fs.readFileSync(path.join(root, 'scripts/verify-release.sh'), 'utf8');
    const commands = [
      'stage install npm ci',
      'stage audit npm audit --audit-level=moderate',
      'stage quality npm run verify:ci',
      'stage integration npm run verify:integration',
      'stage browser npm run test:e2e',
      'stage locks npm run verify:locks',
      'stage production-readiness node scripts/verify-production-readiness.mjs',
      'stage compose npm run verify:compose',
      'stage documentation npm run verify:docs',
      'stage gateway-image docker build --file Dockerfile --tag subweb:release-check .',
      'stage image-security ./scripts/verify-image-security.sh',
      'stage image-security-subconverter ./scripts/verify-image-security.sh',
      'stage evidence node scripts/verify-evidence.mjs',
    ];
    let previous = -1;
    for (const command of commands) {
      const current = source.indexOf(command);
      expect(current).toBeGreaterThan(previous);
      previous = current;
    }
    expect(source).toMatch(/^set -eu$/mu);
  });

  it('creates an ephemeral unified Compose environment when local deployment config is absent', () => {
    const source = fs.readFileSync(path.join(root, 'scripts/verify-release.sh'), 'utf8');

    expect(source).toContain('if [ ! -f .env ]; then');
    for (const assignment of [
      'APP_DOMAIN=app.release-validation.test',
      'API_DOMAIN=api.release-validation.test',
      'API_URL=https://api.release-validation.test',
      'SHORT_DOMAIN=short.release-validation.test',
      'TURNSTILE_SITE_KEY=release-validation-site-key',
      'TURNSTILE_SECRET_KEY=release-validation-secret-key',
      'IP_HASH_SECRET=0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef',
    ]) {
      expect(source).toContain(assignment);
    }
    expect(source).toContain('export APP_DOMAIN API_DOMAIN API_URL SHORT_DOMAIN');
    expect(source).toContain('runtime_image_env=$(node scripts/runtime-image-contract.mjs env)');
    expect(source).toContain('export "$name=$value"');
    expect(source).not.toContain("const fs = require('node:fs');");
    expect(source).not.toContain('compose.hardened.yaml');
    expect(source).not.toContain('request-policy');
    expect(source).not.toContain('Dockerfile.simple');
    expect(source).not.toContain('verify-container.sh');
  });

  it('accepts production readiness for the locked unified production profile', () => {
    const script = path.join(root, 'scripts/verify-production-readiness.mjs');
    const result = spawnSync(process.execPath, [script], { encoding: 'utf8' });
    expect(result.status).toBe(0);
    expect(`${result.stdout}${result.stderr}`).toContain('unified lock gate passed');
  });

  it('accepts the reduced deployment only with its explicit readiness profile', () => {
    const script = path.join(root, 'scripts/verify-production-readiness.mjs');
    const result = spawnSync(process.execPath, [script, '--short-links-disabled'], {
      encoding: 'utf8',
    });

    expect(result.status).toBe(0);
    expect(`${result.stdout}${result.stderr}`).toContain(
      'compose.disabled-short-links.yaml',
    );
  });

  it.each([
    [
      'times out',
      { error: Object.assign(new Error('timed out'), { code: 'ETIMEDOUT' }), status: null },
      `docker compose config timed out after ${dockerComposeConfigTimeoutMs}ms`,
    ],
    [
      'returns a nonzero status',
      { status: 17, stderr: 'invalid Compose file', stdout: '' },
      'docker compose config failed with exit status 17: invalid Compose file',
    ],
  ])('reports clearly when docker compose config %s', (_name, result, message) => {
    const calls = [];
    const spawn = (...argumentsList) => {
      calls.push(argumentsList);
      return result;
    };

    expect(() => runDockerComposeConfig(spawn, {
      composeFile: 'compose.yaml',
      cwd: root,
      envFile: '/tmp/subweb-compose.env',
      environment: {},
    })).toThrow(message);
    expect(calls).toHaveLength(1);
    expect(calls[0][2]).toMatchObject({ timeout: dockerComposeConfigTimeoutMs });
  });

  it('rejects a security override in the rendered Compose profile', () => {
    const lock = JSON.parse(
      fs.readFileSync(path.join(root, 'deploy/versions.lock.json'), 'utf8'),
    );
    const errors = [];

    verifyRenderedCompose(
      { services: { gateway: { read_only: false } } },
      { composeFile: 'compose.yaml', services: ['gateway', 'linkvirel', 'redis', 'subconverter'] },
      lock,
      errors,
    );

    expect(errors).toContain('gateway must set read_only to true');
  });

  it.each([
    ['gateway SHORT_DOMAIN', (rendered) => withEnvironmentValue(rendered, 'gateway', 'SHORT_DOMAIN', 'app.example.test'), 'gateway SHORT_DOMAIN is invalid'],
    ['Linkvirel upstream', (rendered) => withEnvironmentValue(rendered, 'gateway', 'LINKVIREL_UPSTREAM', 'http://wrong:28765'), 'gateway Linkvirel upstream is invalid'],
    ['Turnstile toggle', (rendered) => withEnvironmentValue(rendered, 'gateway', 'TURNSTILE_ENABLED', 'false'), 'gateway Turnstile must be enabled'],
    ['MyUrls upstream', (rendered) => withEnvironmentValue(rendered, 'gateway', 'MYURLS_UPSTREAM', 'http://myurls-edge:3000'), 'the Linkvirel profile must not configure MyUrls, Redis, or SQLite'],
    ['Redis URL', (rendered) => withEnvironmentValue(rendered, 'gateway', 'REDIS_URL', 'redis://redis:6379/1'), 'the Linkvirel profile must not configure MyUrls, Redis, or SQLite'],
  ])('rejects rendered %s contract drift', (_label, drift, expectedError) => {
    const fullProfile = { composeFile: 'compose.yaml', services: ['gateway', 'linkvirel', 'redis', 'subconverter'], shortLinksEnabled: true };
    expect(renderedErrors(renderedProfile(true), fullProfile)).toEqual([]);
    expect(renderedErrors(drift(renderedProfile(true)), fullProfile)).toContain(expectedError);
  });

  it.each([
    'EGRESS_RESTRICTED_LISTEN_ADDR', 'IP_HASH_SECRET', 'SHORT_DOMAIN',
    'TURNSTILE_ENABLED', 'TURNSTILE_SECRET_KEY', 'TURNSTILE_SITE_KEY',
    'LINKVIREL_UPSTREAM', 'LINKVIREL_API_TOKEN',
  ])('rejects %s in the disabled rendered profile', (name) => {
    const profile = { composeFile: 'compose.disabled-short-links.yaml', services: ['gateway', 'subconverter'], shortLinksEnabled: false };
    expect(renderedErrors(renderedProfile(false), profile)).toEqual([]);
    const drifted = withEnvironmentValue(renderedProfile(false), 'gateway', name, 'unexpected');
    expect(renderedErrors(drifted, profile)).toContain(`disabled short-link profile must not set ${name}`);
  });

  it('requires subconverter egress to remain internal when short links are disabled', () => {
    const profile = { composeFile: 'compose.disabled-short-links.yaml', services: ['gateway', 'subconverter'], shortLinksEnabled: false };
    const rendered = renderedProfile(false);
    const drifted = { ...rendered, networks: { ...rendered.networks, 'subconverter-egress': { internal: false } } };
    expect(renderedErrors(drifted, profile)).toContain('subconverter-egress must be an internal network');
  });

  it('rejects a Dockerfile that does not declare every locked internal port', async () => {
    const dockerfile = await readFile(new URL('../../Dockerfile', import.meta.url), 'utf8');
    const lock = JSON.parse(await readFile(new URL('../../deploy/versions.lock.json', import.meta.url), 'utf8'));

    const accepted = [];
    verifyDockerfile(dockerfile, lock, accepted);
    expect(accepted).toEqual([]);

    const drifted = dockerfile.replace('EXPOSE 8080 25502 25503', 'EXPOSE 8080 25502');
    expect(drifted).not.toBe(dockerfile);
    const missingPort = [];
    verifyDockerfile(drifted, lock, missingPort);
    expect(missingPort).toContain('Dockerfile EXPOSE must declare the locked internal port 25503');

    const extraPort = [];
    verifyDockerfile(`${dockerfile.replace('EXPOSE 8080 25502 25503', 'EXPOSE 8080 25502 25503 9000')}`, lock, extraPort);
    expect(extraPort).toContain('Dockerfile EXPOSE declares unlocked internal port 9000');
  });

  it('rejects a malformed MyUrls service node during standalone readiness validation', () => {
    const script = path.join(root, 'scripts/verify-production-readiness.mjs');
    const directory = fs.mkdtempSync(path.join(tmpdir(), 'subweb-readiness-'));
    const lockPath = path.join(directory, 'versions.lock.json');
    const lock = JSON.parse(
      fs.readFileSync(path.join(root, 'deploy/versions.lock.json'), 'utf8'),
    );
    lock.services.myurls = ['malformed'];

    try {
      fs.writeFileSync(lockPath, JSON.stringify(lock));
      const result = spawnSync(process.execPath, [script, lockPath], {
        encoding: 'utf8',
      });

      expect(result.status).not.toBe(0);
      expect(`${result.stdout}${result.stderr}`).toContain(
        'services.myurls must be an object',
      );
    } finally {
      fs.rmSync(directory, { recursive: true, force: true });
    }
  });

  it('uses one Docker-gated quality command for CI and local release checks', () => {
    const packageJson = JSON.parse(fs.readFileSync(path.join(root, 'package.json'), 'utf8'));
    const workflow = fs.readFileSync(path.join(root, '.github/workflows/docker-build-release.yml'), 'utf8');
    const releaseVerifier = fs.readFileSync(path.join(root, 'scripts/verify-release.sh'), 'utf8');

    expect(packageJson.scripts['verify:ci']).toBe(
      'RUN_DOCKER_INTEGRATION=1 npm run verify',
    );
    expect(workflow).toContain('run: npm run verify:ci');
    expect(workflow).toContain('outputs:\n      source_sha: ${{ steps.source.outputs.source_sha }}');
    expect(workflow).toContain('EXPECTED_SOURCE_SHA: ${{ needs.quality.outputs.source_sha }}');
    expect(workflow).toContain('Release tag does not match the quality-verified commit');
    expect(workflow).toContain('source_sha=$(git rev-parse HEAD)');
     expect(workflow).toContain('timeout-minutes: 60');
     expect(workflow).toContain('timeout-minutes: 45');
    expect(workflow).toContain("semver_pattern='^v(0|[1-9][0-9]*)\\.(0|[1-9][0-9]*)\\.(0|[1-9][0-9]*)$'");
    expect(workflow).toContain('[ "${#VERSION}" -le 128 ]');
    expect(workflow).toContain('[ "${#version}" -le 128 ]');
    expect(workflow).not.toContain('npm pkg get version');
    expect(workflow).toContain('[[ "$source_sha" == "$EXPECTED_SOURCE_SHA" ]]');
    expect(workflow.indexOf('[[ "$source_sha" == "$EXPECTED_SOURCE_SHA" ]]')).toBeLessThan(workflow.indexOf('name: Set up QEMU'));
    expect(workflow).toContain('file: ./Dockerfile');
    expect(workflow).not.toContain('Dockerfile.simple');
    expect(workflow).not.toContain('request-policy');
    expect(workflow).not.toContain('npm run verify:container');
    expect(workflow).toContain('run: npm run verify:integration');
    expect(workflow).not.toContain('npm run verify:operations');
    expect(workflow).toContain('run: npm run verify:local');
    expect(workflow).toContain('run: node scripts/verify-production-readiness.mjs');
    expect(releaseVerifier).toContain('stage quality npm run verify:ci');
    expect(releaseVerifier).toContain('stage integration npm run verify:integration');
    expect(releaseVerifier).toContain('stage local npm run verify:local');
    expect(workflow).not.toContain('RUN_NGINX_GATEWAY_TESTS: "1"');
    expect(workflow).not.toContain('RUN_DOCKER_INTEGRATION: "1"');
  });

  it('does not offer unmanaged runtime image overrides', () => {
    const environmentTemplate = fs.readFileSync(path.join(root, '.env.example'), 'utf8');

    expect(environmentTemplate).toContain(
      'configure.sh generates SUBCONVERTER_IMAGE from deploy/versions.lock.json',
    );
    for (const variable of ['SUBCONVERTER_IMAGE']) {
      expect(environmentTemplate).not.toMatch(new RegExp(`^#?\\s*${variable}=`, 'mu'));
    }
    expect(environmentTemplate).not.toContain('myurls:v1.13.0');
  });

  it('keeps browser short-link mocks on the public Rust route', () => {
    const source = fs.readFileSync(path.join(root, 'tests/e2e/app.spec.js'), 'utf8');

    expect(source).toContain("page.route('**/short-api/links'");
    expect(source).toContain("contentType: 'application/problem+json'");
    expect(source).not.toContain('/short-api/v1/links');
  });

  it('keeps an integration entrypoint that delegates to unified stack verification', () => {
    const source = fs.readFileSync(path.join(root, 'scripts/verify-integrated-stack.sh'), 'utf8');

    expect(source).toContain('exec "$script_directory/verify-unified-stack.sh"');
    expect(source).not.toContain('compose.hardened.yaml');
    expect(source).not.toContain('request-policy');
  });

  it('derives every unified verifier image from the repository version lock', () => {
    const verifier = fs.readFileSync(
      path.join(root, 'scripts/verify-unified-stack.sh'),
      'utf8',
    );

    expect(verifier).toContain('version_lock_file=$project_root/deploy/versions.lock.json');
    expect(verifier).toContain('verify-version-locks.mjs" "$version_lock_file"');
    expect(verifier).toContain('runtime-image-contract.mjs" env --lock "$version_lock_file"');
    expect(verifier).not.toContain('VERSION_LOCK_FILE');
  });

  it('requires the documented Trivy release before scanning images', () => {
    const directory = fs.mkdtempSync(path.join(tmpdir(), 'subweb-trivy-version-'));
    const trivy = path.join(directory, 'trivy');
    const ignoreFile = path.join(directory, 'ignore');
    const verifier = path.join(root, 'scripts/verify-image-security.sh');

    try {
      fs.writeFileSync(ignoreFile, '');
      fs.writeFileSync(trivy, `#!/bin/sh
if [ "$1" = '--version' ]; then
  printf 'Version: %s\\n' "$TRIVY_VERSION"
  exit 0
fi
exit 0
`);
      fs.chmodSync(trivy, 0o755);

      const environment = {
        ...process.env,
        PATH: `${directory}:${process.env.PATH}`,
      };
      const mismatched = spawnSync(verifier, ['--ignorefile', ignoreFile, 'subweb:test'], {
        encoding: 'utf8',
        env: { ...environment, TRIVY_VERSION: '0.75.0' },
      });
      const expected = spawnSync(verifier, ['--ignorefile', ignoreFile, 'subweb:test'], {
        encoding: 'utf8',
        env: { ...environment, TRIVY_VERSION: '0.76.0' },
      });

      expect(mismatched.status).not.toBe(0);
      expect(`${mismatched.stdout}${mismatched.stderr}`).toContain('Trivy 0.76.0 is required');
      expect(expected.status, expected.stderr).toBe(0);
    } finally {
      fs.rmSync(directory, { recursive: true, force: true });
    }
  });

  it('publishes one multi-platform release to Docker Hub and GHCR', () => {
    const source = fs.readFileSync(path.join(root, '.github/workflows/docker-build-release.yml'), 'utf8');

    expect(source.match(/uses: actions\/checkout@/g)).toHaveLength(2);
    expect(source.match(/persist-credentials: false/g)).toHaveLength(2);
    expect(source).toContain('packages: write');
    expect(source).toContain('registry: ghcr.io');
    expect(source).toContain('username: ${{ github.actor }}');
    expect(source).toContain('password: ${{ secrets.GITHUB_TOKEN }}');
    expect(source).toContain('version:');
    expect(source).toContain("if: github.event_name == 'push' || github.event_name == 'workflow_dispatch'");
    expect(source).toContain("      - 'v*.*.*'");
    expect(source).not.toMatch(/^\x20{2}pull_request:/mu);
    expect(source).toContain('git ls-remote --exit-code origin "refs/tags/$VERSION"');
    expect(source).toContain('source_sha=$(git rev-parse HEAD)');
    expect(source).toContain('tags: ghcr.io/${{ env.GHCR_IMAGE }}:${{ steps.tag.outputs.version }}');
    expect(source).not.toContain('sha-${SHORT_SHA}');

    for (const suffix of [
      'latest',
      '${RELEASE_TAG}',
    ]) {
      expect(source).toContain('docker.io/${DOCKERHUB_IMAGE}:' + suffix);
    }
    for (const suffix of [
      'latest',
      '${RELEASE_TAG}',
    ]) {
      expect(source).toContain('ghcr.io/${GHCR_IMAGE}:' + suffix);
    }
    expect(source).not.toContain('sha-${SHORT_SHA}');

    expect(source).toContain('Scan release candidate');
    expect(source).toContain('ghcr.io/${{ env.GHCR_IMAGE }}@${{ steps.image.outputs.digest }}');
    expect(source).toContain('docker buildx imagetools create');
    expect(source).toContain('Published digest mismatch');
    expect(source).toContain('dockerhub_reference');
    expect(source).toContain('ghcr_reference');
    expect(source).toContain('node scripts/runtime-image-contract.mjs env >> "$GITHUB_ENV"');
    expect(source).toContain('scripts/runtime-image-contract.mjs rollback');
    expect(source).toContain('--argjson runtime_images "$runtime_images_json"');
    expect(source).toContain('runtime_images: $runtime_images');
     expect(source).toContain('(keys | sort) == ["linkvirel", "redis", "subconverter"]');
     expect(source).toContain('test("@sha256:[0-9a-f]{64}$")');
     expect(source).toContain('has("linux/amd64")');
  });
});
