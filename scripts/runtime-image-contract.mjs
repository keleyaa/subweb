import { readFile, realpath } from 'node:fs/promises';
import { execFileSync } from 'node:child_process';
import { fileURLToPath } from 'node:url';

import { validateVersionLocks } from './verify-version-locks.mjs';

const runtimeImageServices = [
  ['LINKVIREL_IMAGE', 'linkvirel'],
  ['REDIS_IMAGE', 'redis'],
  ['SUBCONVERTER_IMAGE', 'subconverter'],
];
const runtimeImageVariableNames = runtimeImageServices.map(([variable]) => variable);
const immutableImageReferencePattern = /^[^@\s]+@sha256:[0-9a-f]{64}$/u;
const manifestInspectionTimeoutMs = 30_000;
const containsControlCharacter = (value) =>
  [...value].some((character) => {
    const codePoint = character.codePointAt(0);
    return codePoint < 0x20 || codePoint === 0x7f;
  });

const defaultLockPath = process.env.VERSION_LOCK_FILE || fileURLToPath(
  new URL('../deploy/versions.lock.json', import.meta.url),
);
const isRecord = (value) =>
  value !== null && typeof value === 'object' && !Array.isArray(value);

const validatedLock = (lock) => {
  const errors = validateVersionLocks(lock);
  if (errors.length > 0) {
    throw new Error(`Version locks are invalid:\n${errors.map((error) => `- ${error}`).join('\n')}`);
  }

  return lock;
};

const immutableImageReference = (image) => `${image.reference}@${image.digest}`;

export function resolveRuntimeImages(lock) {
  const services = validatedLock(lock).services;

  return Object.fromEntries(
    runtimeImageServices.map(([variable, service]) => [
      variable,
      immutableImageReference(services[service].image),
    ]),
  );
}

export function renderRuntimeImageEnv(images) {
  if (
    !isRecord(images) ||
    JSON.stringify(Object.keys(images).sort()) !==
      JSON.stringify([...runtimeImageVariableNames].sort())
  ) {
    throw new Error(
      `Runtime image environment must contain exactly: ${runtimeImageVariableNames.join(', ')}`,
    );
  }

  return `${runtimeImageServices
    .map(([variable]) => {
      const image = images[variable];
      if (
        typeof image !== 'string' ||
        containsControlCharacter(image) ||
        !immutableImageReferencePattern.test(image)
      ) {
        throw new Error(`${variable} must be an immutable sha256 image reference`);
      }
      return `${variable}=${image}`;
    })
    .join('\n')}\n`;
}

export function verifyRuntimeImageManifests(
  lock,
  dockerCommand = 'docker',
  timeoutMs = manifestInspectionTimeoutMs,
) {
  const images = resolveRuntimeImages(lock);
  for (const [variable, reference] of Object.entries(images)) {
    const expectedDigest = reference.slice(reference.lastIndexOf('@') + 1);
    let output;
    try {
      output = execFileSync(
        dockerCommand,
        ['buildx', 'imagetools', 'inspect', reference, '--format', '{{.Manifest.Digest}}'],
        {
          encoding: 'utf8',
          stdio: ['ignore', 'pipe', 'pipe'],
          timeout: timeoutMs,
          killSignal: 'SIGKILL',
        },
      );
    } catch (error) {
      const stderr = String(error.stderr ?? '').trim();
      const detail = error.code === 'ETIMEDOUT'
        ? `timed out after ${timeoutMs}ms`
        : stderr || error.message;
      throw new Error(`${variable} manifest verification failed: ${detail}`, { cause: error });
    }
    if (output.trim() !== expectedDigest) {
      throw new Error(`${variable} manifest digest does not match the version lock`);
    }
  }
}

export function runtimeImagesForRollback(lock) {
  const services = validatedLock(lock).services;

  return Object.fromEntries(
    runtimeImageServices.map(([, service]) => {
      const image = services[service].image;
      return [
        service,
        {
          reference: immutableImageReference(image),
          digest: image.digest,
          platforms: { ...image.platforms },
        },
      ];
    }),
  );
}

const usage = () => {
  console.error('Usage: node scripts/runtime-image-contract.mjs <env|rollback|verify> [--lock path]');
};

const parseArguments = (argumentsList) => {
  const [command, ...options] = argumentsList;
  if (command !== 'env' && command !== 'rollback' && command !== 'verify') return null;

  let lockPath = defaultLockPath;
  for (let index = 0; index < options.length; index += 1) {
    if (options[index] !== '--lock' || index + 1 >= options.length) return null;
    lockPath = options[index + 1];
    index += 1;
  }

  return { command, lockPath };
};

const runCli = async () => {
  const argumentsResult = parseArguments(process.argv.slice(2));
  if (!argumentsResult) {
    usage();
    process.exitCode = 1;
    return;
  }

  let lock;
  try {
    lock = JSON.parse(await readFile(argumentsResult.lockPath, 'utf8'));
  } catch (error) {
    console.error(`Unable to read version locks: ${error.message}`);
    process.exitCode = 1;
    return;
  }

  try {
    if (argumentsResult.command === 'env') {
      process.stdout.write(renderRuntimeImageEnv(resolveRuntimeImages(lock)));
    } else if (argumentsResult.command === 'rollback') {
      process.stdout.write(`${JSON.stringify(runtimeImagesForRollback(lock))}\n`);
    } else {
      verifyRuntimeImageManifests(lock);
    }
  } catch (error) {
    console.error(error.message);
    process.exitCode = 1;
  }
};

const isCliInvocation = async () => {
  if (!process.argv[1]) return false;

  try {
    const [modulePath, invokedPath] = await Promise.all([
      realpath(fileURLToPath(import.meta.url)),
      realpath(process.argv[1]),
    ]);
    return modulePath === invokedPath;
  } catch {
    return false;
  }
};

if (await isCliInvocation()) {
  await runCli();
}
