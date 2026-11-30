import { spawnSync } from 'node:child_process';
import { chmod, mkdtemp, readFile, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

import {
  renderRuntimeImageEnv,
  resolveRuntimeImages,
  runtimeImagesForRollback,
  verifyRuntimeImageManifests,
} from '../../scripts/runtime-image-contract.mjs';

const lockPath = fileURLToPath(
  new URL('../../deploy/versions.lock.json', import.meta.url),
);
const runtimeContractPath = fileURLToPath(
  new URL('../../scripts/runtime-image-contract.mjs', import.meta.url),
);
const lock = JSON.parse(await readFile(lockPath, 'utf8'));
const immutableImageReferencePattern = /^[^@\s]+@sha256:[0-9a-f]{64}$/u;
const runtimeImageVariableNames = ['LINKVIREL_IMAGE', 'REDIS_IMAGE', 'SUBCONVERTER_IMAGE'];

let temporaryDirectory;

beforeAll(async () => {
  temporaryDirectory = await mkdtemp(join(tmpdir(), 'subweb-runtime-image-contract-'));
});

afterAll(async () => {
  await rm(temporaryDirectory, { recursive: true, force: true });
});

const runRuntimeContractCli = (argumentsList) =>
  spawnSync(process.execPath, [runtimeContractPath, ...argumentsList], {
    encoding: 'utf8',
  });

const validCustomLock = () => {
  const candidate = structuredClone(lock);
  candidate.services.subconverter.source.tag = 'v1.9.5';
  candidate.services.subconverter.image.reference =
    'ghcr.io/aethersailor/subconverter-extended:v1.9.5';
  candidate.services.subconverter.image.digest = `sha256:${'a'.repeat(64)}`;
  return candidate;
};

describe('runtime image contract', () => {
  it.each([
    [
      'an image reference with trailing whitespace',
      (candidate) => {
        candidate.services.subconverter.image.reference += ' ';
      },
      'services.subconverter.image.reference must be a valid tagged OCI/Docker reference',
    ],
    [
      'an image reference with a control character',
      (candidate) => {
        candidate.services.subconverter.image.reference += '\u001f';
      },
      'services.subconverter.image.reference must be a valid tagged OCI/Docker reference',
    ],
  ])('rejects a lock containing %s before producing any runtime image output', (
    _scenario,
    mutate,
    expectedError,
  ) => {
    const candidate = structuredClone(lock);
    mutate(candidate);

    expect(() => resolveRuntimeImages(candidate)).toThrow(expectedError);
    expect(() => runtimeImagesForRollback(candidate)).toThrow(expectedError);
  });

  it('requires exactly the managed runtime environment variable set', () => {
    const images = resolveRuntimeImages(lock);

    expect(Object.keys(images)).toEqual(runtimeImageVariableNames);
    expect(() => renderRuntimeImageEnv({})).toThrow(
      'Runtime image environment must contain exactly',
    );
    expect(() => renderRuntimeImageEnv({
      ...images,
      EXTRA_IMAGE: images.SUBCONVERTER_IMAGE,
    })).toThrow('Runtime image environment must contain exactly');
  });

  it.each([
    ['trailing whitespace', (image) => `${image} `],
    ['a tab', (image) => `${image}\t`],
    ['a C0 control character', (image) => `${image}\u001f`],
    ['a delete control character', (image) => `${image}\u007f`],
    ['a short digest', (image) => image.replace(/sha256:[0-9a-f]{64}$/u, 'sha256:bad')],
    ['an uppercase digest', (image) => image.replace(/sha256:[0-9a-f]{64}$/u, `sha256:${'A'.repeat(64)}`)],
  ])('rejects a runtime image value containing %s', (_scenario, transform) => {
    const images = resolveRuntimeImages(lock);

    expect(() => renderRuntimeImageEnv({
      ...images,
      LINKVIREL_IMAGE: transform(images.LINKVIREL_IMAGE),
    })).toThrow('LINKVIREL_IMAGE must be an immutable sha256 image reference');
  });

  it('uses the explicit --lock file for environment and rollback output', async () => {
    const customLock = validCustomLock();
    const customLockPath = join(temporaryDirectory, 'custom.lock.json');
    await writeFile(customLockPath, JSON.stringify(customLock));

    const environment = runRuntimeContractCli(['env', '--lock', customLockPath]);
    const rollback = runRuntimeContractCli(['rollback', '--lock', customLockPath]);

    expect(environment.status, environment.stderr).toBe(0);
    expect(environment.stderr).toBe('');
    expect(environment.stdout).toBe(renderRuntimeImageEnv(resolveRuntimeImages(customLock)));
    expect(environment.stdout.trim().split('\n').map((line) => line.split('=', 1)[0])).toEqual(
      runtimeImageVariableNames,
    );

    expect(rollback.status, rollback.stderr).toBe(0);
    expect(rollback.stderr).toBe('');
    expect(JSON.parse(rollback.stdout)).toEqual(runtimeImagesForRollback(customLock));
  });

  it('rejects an invalid explicit --lock file before writing output', async () => {
    const invalidLock = structuredClone(lock);
    invalidLock.services.subconverter.image.digest = 'sha256:bad';
    const invalidLockPath = join(temporaryDirectory, 'invalid.lock.json');
    await writeFile(invalidLockPath, JSON.stringify(invalidLock));

    const result = runRuntimeContractCli(['env', '--lock', invalidLockPath]);

    expect(result.status).not.toBe(0);
    expect(result.stdout).toBe('');
    expect(result.stderr).toContain('services.subconverter.image.digest must be a sha256 digest');
  });

  it('verifies locked runtime image manifests against registry digests', async () => {
    const dockerPath = join(temporaryDirectory, 'docker');
    await writeFile(dockerPath, `#!/usr/bin/env node
const reference = process.argv[5];
process.stdout.write(reference.slice(reference.lastIndexOf('@') + 1));
`);
    await chmod(dockerPath, 0o755);

    expect(() => verifyRuntimeImageManifests(lock, dockerPath)).not.toThrow();

    await writeFile(dockerPath, '#!/usr/bin/env node\nprocess.stdout.write("sha256:bad");\n');
    expect(() => verifyRuntimeImageManifests(lock, dockerPath)).toThrow(
      'manifest digest does not match the version lock',
    );

    await writeFile(dockerPath, '#!/usr/bin/env node\nconsole.error("registry unavailable");\nprocess.exit(1);\n');
    await chmod(dockerPath, 0o755);
    expect(() => verifyRuntimeImageManifests(lock, dockerPath)).toThrow(
      'manifest verification failed: registry unavailable',
    );
  });

  it('forcefully terminates a manifest command that ignores SIGTERM', async () => {
    const dockerPath = join(temporaryDirectory, 'slow-docker');
    await writeFile(dockerPath, `#!/usr/bin/env node
process.on('SIGTERM', () => {});
setTimeout(() => {}, 2_000);
`);
    await chmod(dockerPath, 0o755);

    const startedAt = Date.now();
    expect(() => verifyRuntimeImageManifests(lock, dockerPath, 1_000)).toThrow(
      'LINKVIREL_IMAGE manifest verification failed: timed out after 1000ms',
    );
    expect(Date.now() - startedAt).toBeLessThan(1_300);
  });

  it('renders a complete rollback payload with immutable image references', () => {
    const rollback = runtimeImagesForRollback(lock);

    expect(Object.keys(rollback).sort()).toEqual(['linkvirel', 'redis', 'subconverter']);
    for (const [serviceName, image] of Object.entries(rollback)) {
      const sourceImage = lock.services[serviceName].image;

      expect(image.reference).toBe(`${sourceImage.reference}@${sourceImage.digest}`);
      expect(image.reference).toMatch(immutableImageReferencePattern);
      expect(image.digest).toBe(sourceImage.digest);
      expect(image.platforms).toEqual(sourceImage.platforms);
      expect(image.platforms).not.toBe(sourceImage.platforms);
    }
  });
});
