import fs from 'node:fs';
import { chmod, mkdtemp, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { spawnSync } from 'node:child_process';
import { describe, expect, it } from 'vitest';
import {
  dockerComposeConfigTimeoutMs,
  runDockerComposeConfig,
  verifyRenderedCompose,
} from '../../scripts/verify-production-readiness.mjs';
import { resolveRuntimeImages } from '../../scripts/runtime-image-contract.mjs';

const root = path.resolve(import.meta.dirname, '../..');
const script = path.join(root, 'scripts/verify-production-readiness.mjs');
const lock = JSON.parse(fs.readFileSync(path.join(root, 'deploy/versions.lock.json'), 'utf8'));
const fullProfile = {
  composeFiles: ['compose.yaml', 'compose.shortlinks.yaml'],
  services: ['gateway', 'linkvirel', 'redis', 'subconverter'],
  shortLinksEnabled: true,
};
const disabledProfile = {
  composeFiles: ['compose.yaml'],
  services: ['gateway', 'subconverter'],
  shortLinksEnabled: false,
};
const generatedEnvironment = {
  SUBWEB_IMAGE: 'subweb:readiness@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef',
  SUBCONVERTER_IMAGE: 'subweb-subconverter:readiness@sha256:fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210',
  LINKVIREL_IMAGE: resolveRuntimeImages(lock).LINKVIREL_IMAGE,
  REDIS_IMAGE: resolveRuntimeImages(lock).REDIS_IMAGE,
  LINKVIREL_API_TOKEN: 'fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210',
  SHORTLINK_REDIS_PASSWORD: 'abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789',
  SHORT_LINK_TTL_SECONDS: '7776000',
  TURNSTILE_SECRET_KEY: 'testing-only-placeholder',
  TURNSTILE_SITE_KEY: 'readiness-turnstile-site-key',
};

const secureService = (service) => ({
  read_only: true,
  cap_drop: ['ALL'],
  security_opt: ['no-new-privileges:true'],
  ...service,
});

const renderedProfile = (profile) => {
  const images = resolveRuntimeImages(lock);
  const gateway = secureService({
    user: '65532:65532',
    build: { dockerfile: 'Dockerfile' },
    image: generatedEnvironment.SUBWEB_IMAGE,
    ports: [{ host_ip: '127.0.0.1', published: 18080, target: 8080 }],
    networks: profile.shortLinksEnabled
      ? { default: {}, 'subconverter-egress': {}, shortlink: {} }
      : { default: {}, 'subconverter-egress': {} },
    depends_on: profile.shortLinksEnabled ? { linkvirel: { condition: 'service_healthy', restart: true } } : undefined,
    environment: profile.shortLinksEnabled
      ? {
        EGRESS_LISTEN_ADDR: '0.0.0.0:25502',
        EGRESS_RESTRICTED_LISTEN_ADDR: '0.0.0.0:25503',
        SHORT_LINKS_ENABLED: 'true',
        APP_DOMAIN: 'app.example.test',
        SHORT_DOMAIN: 'short.example.test',
        LINKVIREL_UPSTREAM: 'http://linkvirel:28765',
        LINKVIREL_API_TOKEN: generatedEnvironment.LINKVIREL_API_TOKEN,
        SHORT_LINK_TTL_SECONDS: generatedEnvironment.SHORT_LINK_TTL_SECONDS,
        TURNSTILE_ENABLED: 'true',
        TURNSTILE_SITE_KEY: generatedEnvironment.TURNSTILE_SITE_KEY,
        TURNSTILE_SECRET_KEY: generatedEnvironment.TURNSTILE_SECRET_KEY,
      }
      : { EGRESS_LISTEN_ADDR: '0.0.0.0:25502', SHORT_LINKS_ENABLED: 'false' },
  });
  const subconverter = secureService({
    user: '101:101',
    build: { dockerfile: 'Dockerfile.subconverter' },
    image: generatedEnvironment.SUBCONVERTER_IMAGE,
    networks: { 'subconverter-egress': {} },
    environment: { HTTPS_PROXY: 'http://gateway:25502' },
    depends_on: { gateway: { condition: 'service_healthy', restart: true } },
  });

  if (!profile.shortLinksEnabled) {
    return {
      services: { gateway, subconverter },
      networks: { 'subconverter-egress': { internal: true } },
    };
  }
  const linkvirel = secureService({
    user: '65532:65532', image: images.LINKVIREL_IMAGE, mem_limit: '67108864',
    networks: { shortlink: {}, 'shortlink-redis': {} },
    depends_on: { redis: { condition: 'service_healthy' } },
    healthcheck: { test: ['CMD', 'Linkvirel'] }, environment: { TZ: 'Asia/Shanghai' },
  });
  const redis = secureService({
    user: '0:0', cap_add: ['CHOWN', 'SETGID', 'SETUID'], image: images.REDIS_IMAGE,
    mem_limit: '335544320', command: ['redis-server'], volumes: ['redis-data:/data'],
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

const withServiceImage = (rendered, serviceName, image) => ({
  ...rendered,
  services: {
    ...rendered.services,
    [serviceName]: { ...rendered.services[serviceName], image },
  },
});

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

const withDependsOn = (rendered, serviceName, dependsOn) => ({
  ...rendered,
  services: {
    ...rendered.services,
    [serviceName]: { ...rendered.services[serviceName], depends_on: dependsOn },
  },
});

const renderedErrors = (rendered, profile) => {
  const errors = [];
  verifyRenderedCompose(rendered, profile, lock, errors, generatedEnvironment);
  return errors;
};

const createDockerConfigStub = async (directory, renderedByComposeFile) => {
  const dockerPath = path.join(directory, 'docker');
  const expectedEnvironment = Object.entries(generatedEnvironment)
    .map(([name, value]) => `${name}=${value}`);
  const source = `#!/usr/bin/env node
const { readFileSync } = require('node:fs');
const argumentsList = process.argv.slice(2);
const forbiddenNames = ${JSON.stringify(Object.keys(generatedEnvironment))};
for (const name of forbiddenNames) {
  if (process.env[name] !== undefined) {
    console.error('inherited environment was passed to docker: ' + name);
    process.exit(41);
  }
}
const envFile = argumentsList[argumentsList.indexOf('--env-file') + 1];
const composeFiles = [];
for (let i = 0; i < argumentsList.length; i += 1) {
  if (argumentsList[i] === '-f' && i + 1 < argumentsList.length) {
    composeFiles.push(argumentsList[i + 1]);
  }
}
const composeKey = composeFiles.join(':');
const content = readFileSync(envFile, 'utf8');
for (const entry of ${JSON.stringify(expectedEnvironment)}) {
  if (!content.includes(entry + '\\n')) {
    console.error('generated environment is missing ' + entry);
    process.exit(42);
  }
}
const rendered = ${JSON.stringify(renderedByComposeFile)};
if (rendered[composeKey] === undefined) {
  console.error('unexpected Compose files: ' + composeKey);
  process.exit(43);
}
process.stdout.write(JSON.stringify(rendered[composeKey]));
`;

  await writeFile(dockerPath, source);
  await chmod(dockerPath, 0o755);
};

const runVerifier = (args, environment) => spawnSync(process.execPath, [script, ...args], {
  encoding: 'utf8',
  env: environment,
});

describe('production readiness verifier', () => {
  it.each([
    [
      'Gateway Turnstile enabled flag',
      (rendered) => withEnvironmentValue(rendered, 'gateway', 'TURNSTILE_ENABLED', 'false'),
      'gateway Turnstile must be enabled',
    ],
    [
      'Gateway Turnstile site key',
      (rendered) => withEnvironmentValue(rendered, 'gateway', 'TURNSTILE_SITE_KEY', 'wrong-site-key'),
      'gateway Turnstile site key must match the generated environment',
    ],
    [
      'Gateway Turnstile secret key',
      (rendered) => withEnvironmentValue(rendered, 'gateway', 'TURNSTILE_SECRET_KEY', 'wrong-secret-key'),
      'gateway Turnstile secret key must match the generated environment',
    ],
    [
      'Gateway Linkvirel upstream',
      (rendered) => withEnvironmentValue(rendered, 'gateway', 'LINKVIREL_UPSTREAM', 'http://wrong:28765'),
      'gateway Linkvirel upstream is invalid',
    ],
    [
      'Gateway legacy MyUrls upstream',
      (rendered) => withEnvironmentValue(rendered, 'gateway', 'MYURLS_UPSTREAM', 'http://myurls-edge:3000'),
      'the Linkvirel profile must not configure MyUrls, Redis, or SQLite',
    ],
    [
      'SubConverter Gateway health dependency',
      (rendered) => withDependsOn(rendered, 'subconverter', { gateway: { condition: 'service_started' } }),
      'SubConverter must depend on a healthy Gateway',
    ],
    [
      'Gateway to SubConverter dependency',
      (rendered) => withDependsOn(rendered, 'gateway', { subconverter: { condition: 'service_healthy' } }),
      'gateway must not depend on SubConverter',
    ],
  ])('rejects rendered %s drift', (_name, drift, expectedError) => {
    expect(renderedErrors(renderedProfile(fullProfile), fullProfile)).toEqual([]);
    expect(renderedErrors(drift(renderedProfile(fullProfile)), fullProfile)).toContain(expectedError);
  });

  it.each([
    ['enabled', fullProfile],
    ['disabled', disabledProfile],
  ])(
    'rejects a mutable rendered gateway image for the %s profile',
    (_name, profile) => {
      expect(renderedErrors(renderedProfile(profile), profile)).toEqual([]);
      expect(
        renderedErrors(
          withServiceImage(renderedProfile(profile), 'gateway', 'subweb:latest'),
          profile,
        ),
      ).toContain('gateway must use the generated SUBWEB_IMAGE');
    },
  );

  it.each([
    ['enabled profile', [], fullProfile],
    ['disabled profile', ['--short-links-disabled'], disabledProfile],
  ])('executes docker compose rendering for the %s with an isolated generated environment', async (_name, args, profile) => {
    const directory = await mkdtemp(path.join(tmpdir(), 'subweb-readiness-test-'));
    const renderedByComposeFile = {
      [fullProfile.composeFiles.join(':')]: renderedProfile(fullProfile),
      [disabledProfile.composeFiles.join(':')]: renderedProfile(disabledProfile),
    };

    try {
      await createDockerConfigStub(directory, renderedByComposeFile);
      const result = runVerifier(args, {
        ...process.env,
        MYURLS_IMAGE: 'untrusted-myurls-image',
        REDIS_IMAGE: 'untrusted-redis-image',
        SUBCONVERTER_IMAGE: 'untrusted-subconverter-image',
        TURNSTILE_SECRET_KEY: 'untrusted-turnstile-secret',
        TURNSTILE_SITE_KEY: 'untrusted-turnstile-site-key',
        PATH: `${directory}${path.delimiter}${process.env.PATH ?? ''}`,
      });

      expect(result.status, `${result.stdout}${result.stderr}`).toBe(0);
      expect(`${result.stdout}${result.stderr}`).toContain(
        `Production readiness unified lock gate passed (${profile.composeFiles.join(':')}).`,
      );
    } finally {
      await rm(directory, { recursive: true, force: true });
    }
  });

  it('fails closed when docker compose config exits nonzero', async () => {
    const directory = await mkdtemp(path.join(tmpdir(), 'subweb-readiness-test-'));
    const dockerPath = path.join(directory, 'docker');

    try {
      await writeFile(dockerPath, '#!/bin/sh\necho invalid Compose file >&2\nexit 17\n');
      await chmod(dockerPath, 0o755);
      const result = runVerifier([], {
        ...process.env,
        PATH: `${directory}${path.delimiter}${process.env.PATH ?? ''}`,
      });

      expect(result.status).toBe(1);
      expect(`${result.stdout}${result.stderr}`).toContain(
        'docker compose config failed with exit status 17: invalid Compose file',
      );
    } finally {
      await rm(directory, { recursive: true, force: true });
    }
  });

  it.each([
    ['missing published host port', undefined],
    ['ephemeral published host port', ''],
    ['zero published host port', 0],
    ['out-of-range published host port', 65_536],
    ['non-numeric published host port', 'auto'],
  ])('rejects a rendered gateway with %s', (_name, published) => {
    const rendered = renderedProfile(fullProfile);
    rendered.services.gateway.ports = [{ host_ip: '127.0.0.1', published, target: 8080 }];

    expect(renderedErrors(rendered, fullProfile)).toContain('gateway must publish only loopback port 8080');
  });

  it('fails closed when docker compose config returns invalid JSON', () => {
    const spawn = () => ({ status: 0, stdout: 'not JSON' });

    expect(() => runDockerComposeConfig(spawn, {
      composeFiles: fullProfile.composeFiles,
      cwd: root,
      envFile: '/tmp/subweb-compose.env',
      environment: {},
    })).toThrow('docker compose config returned invalid JSON');
  });

  it('fails closed when docker compose config times out', () => {
    const spawn = () => ({
      error: Object.assign(new Error('timed out'), { code: 'ETIMEDOUT' }),
      status: null,
    });

    expect(() => runDockerComposeConfig(spawn, {
      composeFiles: fullProfile.composeFiles,
      cwd: root,
      envFile: '/tmp/subweb-compose.env',
      environment: {},
    })).toThrow(`docker compose config timed out after ${dockerComposeConfigTimeoutMs}ms`);
  });
});
