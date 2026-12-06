import { spawnSync } from 'node:child_process';
import { chmod, mkdir, mkdtemp, readFile, rm, stat, symlink, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { afterEach, describe, expect, it } from 'vitest';

const root = new URL('../../', import.meta.url);
const repositoryRoot = fileURLToPath(root);
const checkHostPath = fileURLToPath(new URL('scripts/vps/check-host.sh', root));
const installPath = fileURLToPath(new URL('scripts/vps/install.sh', root));
const backupPathScript = fileURLToPath(new URL('scripts/vps/backup-path.sh', root));
const reconcileReleaseScript = fileURLToPath(new URL('scripts/vps/reconcile-release.sh', root));
const temporaryDirectories = [];
const read = (path) => readFile(new URL(path, root), 'utf8');

const extractInstallerFunction = async (name) => {
  const installer = await readFile(installPath, 'utf8');
  const start = installer.indexOf(`${name}() {`);
  const end = installer.indexOf('\n}\n', start);
  expect(start).toBeGreaterThanOrEqual(0);
  expect(end).toBeGreaterThan(start);
  return installer.slice(start, end + 2);
};

const runInstallerFunction = async (name, args, environment = {}) => {
  const functionSource = await extractInstallerFunction(name);
  return runShell(`set -eu\n${functionSource}\n${name} "$@"`, args, environment);
};

const writeExecutable = async (path, source) => {
  await writeFile(path, source, { mode: 0o755 });
  await chmod(path, 0o755);
};

const makeShellFixture = async () => {
  const directory = await mkdtemp(join(tmpdir(), 'subweb-vps-runtime-'));
  temporaryDirectories.push(directory);
  const bin = join(directory, 'bin');
  await mkdir(bin);

  await writeExecutable(join(bin, 'id'), `#!/bin/sh
[ "\${1-}" = '-u' ] && { printf '0\\n'; exit 0; }
exit 1
`);
  await writeExecutable(join(bin, 'docker'), `#!/bin/sh
[ "$*" = 'compose version' ]
`);
  await writeExecutable(join(bin, 'systemctl'), '#!/bin/sh\nexit 0\n');
  await writeExecutable(join(bin, 'df'), `#!/bin/sh
printf '%s\\n' 'Filesystem 1024-blocks Used Available Capacity Mounted on' '/dev/test 100000 1 90000 1% /'
`);
  await writeExecutable(join(bin, 'getent'), '#!/bin/sh\nexit 1\n');
  for (const command of ['groupadd', 'useradd', 'usermod']) {
    await writeExecutable(join(bin, command), `#!/bin/sh
printf '%s\\n' '${command}' >> "$CALL_LOG"
`);
  }

  return directory;
};

const runCheckHost = (directory, environment = {}) => spawnSync('sh', [checkHostPath], {
  encoding: 'utf8',
  env: {
    ...process.env,
    PATH: `${join(directory, 'bin')}:${process.env.PATH}`,
    SUBWEB_ROOT: join(directory, 'installation'),
    ...environment,
  },
});

const runInstaller = (directory, source, environment = {}) => spawnSync('sh', [installPath], {
  cwd: repositoryRoot,
  encoding: 'utf8',
  env: {
    ...process.env,
    CALL_LOG: join(directory, 'calls.log'),
    PATH: `${join(directory, 'bin')}:${process.env.PATH}`,
    SUBWEB_ROOT: join(directory, 'installation'),
    SUBWEB_SOURCE: source,
    ...environment,
  },
});

const readCalls = async (directory) => {
  try {
    return await readFile(join(directory, 'calls.log'), 'utf8');
  } catch (error) {
    if (error.code === 'ENOENT') return '';
    throw error;
  }
};

const runShell = (script, args, environment = {}) => spawnSync('sh', [
  '-c', script,
  'sh',
  ...args,
], {
  encoding: 'utf8',
  env: { ...process.env, ...environment },
});

afterEach(async () => {
  await Promise.all(temporaryDirectories.splice(0).map((directory) =>
    rm(directory, { recursive: true, force: true })));
});

describe('VPS runtime contract', () => {
  it('rejects release staging when the selected source tree changes during acquisition', async () => {
    const reconcile = await read('scripts/vps/reconcile-release.sh');

    expect(reconcile).toContain('reconcile_release_tree_fingerprint');
    const copyInvocation = 'reconcile_copy_selected_release "$reconcile_source" "$RECONCILE_RELEASE_STAGE"';
    expect(reconcile.indexOf('reconcile_source_fingerprint=$(reconcile_release_tree_fingerprint')).toBeLessThan(
      reconcile.indexOf(copyInvocation),
    );
    expect(reconcile.lastIndexOf('reconcile_release_tree_fingerprint')).toBeGreaterThan(
      reconcile.indexOf(copyInvocation),
    );
  });

  it('defines a hardened systemd application unit owned by the repository entrypoint', async () => {
    const unit = await read('deploy/systemd/subweb.service');

    expect(unit).toContain('ExecStart=/opt/subweb/scripts/subweb.sh up');
    expect(unit).toContain('ExecStop=/opt/subweb/scripts/subweb.sh down');
    expect(unit).toContain('User=root');
    expect(unit).not.toContain('User=subweb');
    expect(unit).toContain('Restart=on-failure');
    expect(unit).toContain('StartLimitBurst=3');
    expect(unit).toContain('NoNewPrivileges=true');
    expect(unit).toContain('ProtectSystem=strict');
    expect(unit).toContain('ReadWritePaths=/opt/subweb/.runtime /opt/subweb/.local /var/lib/subweb-locks\n');
    expect(unit).not.toContain('compose down --volumes');
  });

  it.runIf(process.env.SUBWEB_TEST_SYSTEMD_LOCKS === '1')('locks the installed environment and version file with a read-only Linux release', async () => {
    const fixture = await mkdtemp(join(tmpdir(), 'subweb-linux-locks-'));
    temporaryDirectories.push(fixture);
    await mkdir(join(fixture, 'deploy'));
    await writeFile(join(fixture, 'path-lock.sh'), await read('scripts/lib/path-lock.sh'));
    const image = spawnSync(process.execPath, [
      fileURLToPath(new URL('scripts/runtime-image-contract.mjs', root)), 'env',
    ], { encoding: 'utf8' }).stdout.match(/^REDIS_IMAGE=(.+)$/mu)?.[1];
    expect(image).toBeTruthy();

    const result = spawnSync('docker', [
      'run', '--rm', '--pull=never', '--network=none', '--read-only', '--cap-drop=ALL',
      '--user=0:0', '--tmpfs', '/var/lib/subweb-locks:mode=0700',
      '--mount', `type=bind,src=${fixture},dst=/opt/subweb,readonly`,
      '--entrypoint', '/bin/sh', image, '-eu', '-c', `
        . /opt/subweb/path-lock.sh
        for target in /opt/subweb/.env /opt/subweb/deploy/../deploy/versions.lock.json; do
          acquire_path_lock "$target"
          [ "$PATH_LOCK_DIRECTORY" = "/var/lib/subweb-locks/\${target##*/}.lock" ]
          sh -eu -c '
            . /opt/subweb/path-lock.sh
            [ "$(path_lock_directory_for_target "$1")" = "$PATH_LOCK_DIRECTORY" ]
            validate_path_lock_handoff "$PATH_LOCK_DIRECTORY" "$PATH_LOCK_TOKEN"
          ' sh "$target"
          release_path_lock "$PATH_LOCK_DIRECTORY"
          [ ! -L "$PATH_LOCK_DIRECTORY" ]
        done
        chmod 0770 /var/lib/subweb-locks
        if acquire_path_lock /opt/subweb/.env; then
          echo 'accepted a writable-by-group host lock directory' >&2
          exit 1
        fi
      `,
    ], { encoding: 'utf8', timeout: 15_000 });
    expect(result.status, result.error?.message ?? result.stderr).toBe(0);
  }, 20_000);

  it('defines a bounded backup timer and a host backup policy', async () => {
    const service = await read('deploy/systemd/subweb-backup.service');
    const timer = await read('deploy/systemd/subweb-backup.timer');
    const verifyService = await read('deploy/systemd/subweb-backup-verify.service');
    const verifyTimer = await read('deploy/systemd/subweb-backup-verify.timer');
    const backup = await read('scripts/vps/backup.sh');
    const verifyBackup = await read('scripts/vps/verify-backup.sh');
    const backupPath = await read('scripts/vps/backup-path.sh');
    const subweb = await read('scripts/subweb.sh');

    expect(service).toContain('ExecStart=/opt/subweb/scripts/vps/backup.sh');
    expect(service).toContain('User=root');
    expect(verifyService).toContain('User=root');
    expect(timer).toContain('OnCalendar=*-*-* 03:15:00');
    expect(timer).toContain('Persistent=true');
    expect(backup).toContain('AGE_RECIPIENT');
    expect(backup).toContain('BACKUP_REMOTE_MOUNT');
    expect(backup).toContain('retention is refused');
    expect(backup).toContain('sha256');
    expect(verifyService).toContain('ExecStart=/opt/subweb/scripts/vps/verify-backup.sh\n');
    expect(verifyService).toContain('RuntimeDirectory=subweb-backup-verify\n');
    expect(verifyService).toContain('RuntimeDirectoryMode=0700\n');
    expect(verifyService).toContain('RequiresMountsFor=/var/lib/subweb-backups\n');
    expect(verifyService).toContain('PrivateTmp=true');
    expect(verifyService).toContain('ProtectSystem=strict');
    expect(verifyService).not.toContain('ReadWritePaths=');
    expect(verifyTimer).toContain('OnCalendar=Sun *-*-01..07 04:15:00');
    expect(verifyBackup).toContain('verify-links-backup.sh');
    expect(backup).toContain('flock -n 9');
    expect(backup).toContain('BACKUP_WORKSPACE_DIRECTORY=/run/subweb-backup');
    expect(backup).toContain('mktemp -d "$BACKUP_WORKSPACE_DIRECTORY/.subweb-backup.XXXXXX"');
    expect(backup.indexOf('mkdir -p "$BACKUP_DIRECTORY"')).toBeLessThan(backup.indexOf('df -Pk "$BACKUP_DIRECTORY"'));
    expect(backup).toContain("''|*[!0-9]*) fail 'MIN_FREE_KIB must be a non-negative decimal integer.'");
    expect(subweb).toContain('DEFAULT_ENV_FILE=$PROJECT_DIRECTORY/.env');
    expect(subweb).toContain('ENV_FILE=${SUBWEB_ENV_FILE:-$DEFAULT_ENV_FILE}');
    expect(subweb).toContain('docker compose --env-file "$ENV_FILE"');
    expect(backupPath).toContain('$path_label must be under a systemd ReadWritePaths entry.');
    expect(backup).toContain('require_supported_backup_path BACKUP_DIRECTORY');
    expect(verifyBackup).toContain('require_supported_backup_path BACKUP_DIRECTORY');
     expect(service).toContain('ProtectSystem=strict');
     expect(service).toContain('ReadWritePaths=/var/lib/subweb-locks /opt/subweb/.runtime /var/lib/subweb-backups -/mnt/subweb-backups\n');
     for (const unit of [service, verifyService]) {
       expect(unit).toContain('After=docker.service remote-fs.target');
       expect(unit).toContain('Wants=remote-fs.target');
     }
     expect(service).toContain('RequiresMountsFor=/var/lib/subweb-backups /mnt/subweb-backups');
     expect(service).toContain('ExecCondition=/bin/sh -eu -c');
     expect(service).toContain('mount=${BACKUP_REMOTE_MOUNT:-}');
     expect(service).toContain('backup_path_is_supported "$mount"');
     expect(service).toContain('backup_mount_is_distinct "$mount"');
     expect(backupPath).toContain('backup_canonical_child_path');
     expect(backupPath).toContain('backup_path_has_navigation_component');
     expect(backupPath).toContain('backup_hold_mount');
     expect(verifyBackup).toContain('backup_canonical_child_path "$BACKUP_DIRECTORY" "$backup"');
     expect(verifyBackup).toContain('validate_backup_destination');
     });

    it('provides host checks for supported tools, disk pressure, and protected env', async () => {
    const checker = await read('scripts/vps/check-host.sh');
    const installer = await read('scripts/vps/install.sh');
    const documentation = await read('docs/deployment-vps.md');

    expect(checker).toContain('docker compose version');
    expect(checker).toContain('PROJECT_ROOT=${SUBWEB_ROOT:-/opt/subweb}');
    expect(checker).toContain('MIN_FREE_KIB must be a non-negative decimal');
    expect(checker).toContain('mode 0600');
    expect(installer).toContain('SUBWEB_ROOT must be /opt/subweb');
    expect(installer).toContain('release tree must not contain symbolic links');
    expect(installer).toContain('installed .env must be a regular file');
     expect(installer).toContain('install -d -o subweb -g subweb -m 0700 "$TARGET_DIRECTORY/.runtime" "$TARGET_DIRECTORY/.local"');
     const provisionLocks = 'install -d -o root -g root -m 0700 /var/lib/subweb-locks';
     const cutover = 'reconcile_release_tree "$SOURCE_DIRECTORY" "$TARGET_DIRECTORY"';
     expect(installer).toContain(provisionLocks);
     expect(installer).toContain(cutover);
     expect(installer.indexOf(provisionLocks)).toBeLessThan(installer.indexOf(cutover));
     expect(installer).not.toContain('cp -a "$SOURCE_DIRECTORY/." "$TARGET_DIRECTORY/"');
      expect(installer).toContain('normalize_installed_release_tree');
      expect(installer).toContain('-path "$installed_tree/.runtime" -o -path "$installed_tree/.local"');
      expect(installer).not.toContain('chown -R');
    expect(installer).not.toContain('usermod -aG docker subweb');
    expect(installer).toContain('systemctl daemon-reload');
    expect(installer).toContain('reconcile_snapshot_managed_unit_enablement');
    expect(installer).toContain('reconcile_restore_managed_unit_enablement');
    expect(installer.indexOf('reconcile_snapshot_managed_unit_enablement || fail')).toBeLessThan(
      installer.indexOf('systemctl enable subweb.service'),
    );
    expect(installer).toContain('VPS install rollback failed: unable to restore unit enablement.');
    expect(installer).toContain('systemctl enable subweb.service');
    expect(documentation).not.toContain('Docker group');
  });

  it('uses the configured deployment root for host checks', async () => {
    const fixture = await makeShellFixture();
    const installation = join(fixture, 'installation');
    await mkdir(installation);
    await writeFile(join(installation, '.env'), 'SHORT_LINKS_ENABLED=true\n', { mode: 0o600 });
    await chmod(join(installation, '.env'), 0o600);

    const result = runCheckHost(fixture, { MIN_FREE_KIB: '1' });

    expect(result.status, `${result.stdout}\n${result.stderr}`).toBe(0);
    expect(result.stdout).toContain('free_kib=90000');
  });

  it('rejects a non-decimal minimum free-space threshold before comparing disk space', async () => {
    const fixture = await makeShellFixture();
    const installation = join(fixture, 'installation');
    await mkdir(installation);
    await writeFile(join(installation, '.env'), 'SHORT_LINKS_ENABLED=true\n', { mode: 0o600 });
    await chmod(join(installation, '.env'), 0o600);

    const result = runCheckHost(fixture, { MIN_FREE_KIB: '-1' });

    expect(result.status).not.toBe(0);
    expect(result.stderr).toContain('MIN_FREE_KIB must be a non-negative decimal');
  });

  it('rejects a non-default deployment root before creating service accounts', async () => {
    const fixture = await makeShellFixture();
    const source = join(fixture, 'release');
    await mkdir(source);
    await writeFile(join(source, 'compose.yaml'), 'services: {}\n');

    const result = runInstaller(fixture, source);

    expect(result.status).not.toBe(0);
    expect(result.stderr).toContain('SUBWEB_ROOT must be /opt/subweb');
    expect(await readCalls(fixture)).toBe('');
  });

  it('rejects release trees containing symlinks before creating service accounts', async () => {
    const fixture = await makeShellFixture();
    const source = join(fixture, 'release');
    await mkdir(source);
    await writeFile(join(source, 'compose.yaml'), 'services: {}\n');
    await writeFile(join(fixture, 'outside'), 'outside\n');
    await symlink(join(fixture, 'outside'), join(source, 'linked-file'));

    const result = runInstaller(fixture, source);

    expect(result.status).not.toBe(0);
    expect(result.stderr).toContain('release tree must not contain symbolic links');
    expect(await readCalls(fixture)).toBe('');
  });

  it.each([
     ['group-writable file', 'file', 0o664],
     ['world-writable file', 'file', 0o646],
     ['group-writable directory', 'directory', 0o775],
     ['world-writable directory', 'directory', 0o757],
   ])('rejects %s in a release tree before installation', async (_name, entryType, mode) => {
     const fixture = await mkdtemp(join(tmpdir(), 'subweb-vps-release-mode-'));
     temporaryDirectories.push(fixture);
     const source = join(fixture, 'release');
     await mkdir(source);
     await writeFile(join(source, 'compose.yaml'), 'services: {}\n');
     const entry = join(source, entryType === 'directory' ? 'unsafe-directory' : 'unsafe-file');
     if (entryType === 'directory') {
       await mkdir(entry);
       await writeFile(join(entry, 'nested.txt'), 'nested\n');
     } else {
       await writeFile(entry, 'unsafe\n');
     }
     await chmod(entry, mode);

     const result = await runInstallerFunction('release_tree_has_unsafe_modes', [source]);

     expect(result.status, `${result.stdout}\n${result.stderr}`).toBe(0);
   });

  it('accepts a normal release and normalizes installed files without weakening .env', async () => {
     const fixture = await mkdtemp(join(tmpdir(), 'subweb-vps-release-mode-safe-'));
     temporaryDirectories.push(fixture);
     const source = join(fixture, 'release');
     const bin = join(fixture, 'bin');
     const chownLog = join(fixture, 'chown.log');
     const converterMountModes = {
       'deploy/subconverter/gai.conf': 0o644,
       'deploy/subconverter/policy/default.ini': 0o644,
       'deploy/subconverter/passwd': 0o644,
       'deploy/subconverter/group': 0o644,
       'scripts/subconverter-docker-entrypoint.sh': 0o644,
       'scripts/subconverter-log-supervisor.sh': 0o755,
       'scripts/subconverter-log-filter.awk': 0o644,
     };
     await mkdir(join(source, 'scripts'), { recursive: true });
     await mkdir(join(source, 'deploy', 'subconverter', 'policy'), { recursive: true });
     for (const path of Object.keys(converterMountModes)) {
       await writeFile(join(source, path), 'public runtime asset\n');
     }
     await mkdir(join(source, '.runtime'));
     await mkdir(join(source, '.local'));
     await mkdir(bin);
     await writeFile(join(source, 'compose.yaml'), 'services: {}\n', { mode: 0o644 });
     await writeFile(join(source, 'scripts', 'subweb.sh'), '#!/bin/sh\n', { mode: 0o755 });
     await writeFile(join(source, '.env'), 'SHORT_LINKS_ENABLED=false\n', { mode: 0o644 });
     await writeFile(join(source, 'linkvirel.env'), 'LINKVIREL_API_TOKEN=synthetic\n', { mode: 0o600 });
     await writeExecutable(join(bin, 'chown'), `#!/bin/sh\nprintf '%s\\n' "$*" >> "$CHOWN_LOG"\n`);

     const validation = await runInstallerFunction('release_tree_has_unsafe_modes', [source]);
     expect(validation.status, `${validation.stdout}\n${validation.stderr}`).toBe(1);

     const result = await runInstallerFunction(
       'normalize_installed_release_tree',
       [source],
       { PATH: `${bin}:${process.env.PATH}`, CHOWN_LOG: chownLog },
     );

     expect(result.status, `${result.stdout}\n${result.stderr}`).toBe(0);
     expect((await stat(source)).mode & 0o777).toBe(0o750);
     expect((await stat(join(source, 'deploy/subconverter/policy'))).mode & 0o777).toBe(0o755);
     expect((await stat(join(source, 'compose.yaml'))).mode & 0o777).toBe(0o640);
     expect((await stat(join(source, 'scripts'))).mode & 0o777).toBe(0o750);
     expect((await stat(join(source, 'scripts', 'subweb.sh'))).mode & 0o777).toBe(0o750);
     expect((await stat(join(source, '.env'))).mode & 0o777).toBe(0o600);
     expect((await stat(join(source, 'linkvirel.env'))).mode & 0o777).toBe(0o444);
     for (const [path, mode] of Object.entries(converterMountModes)) {
       expect((await stat(join(source, path))).mode & 0o777, path).toBe(mode);
     }
     expect(await readFile(chownLog, 'utf8')).toContain('root:subweb');
   });

  it('rejects symlinked components before using an approved backup path', async () => {
    const fixture = await mkdtemp(join(tmpdir(), 'subweb-backup-path-'));
    temporaryDirectories.push(fixture);
    const backupRoot = join(fixture, 'approved-root');
    const nestedDirectory = join(backupRoot, 'nested');
    const outside = join(fixture, 'outside');
    await mkdir(nestedDirectory, { recursive: true });
    await writeFile(outside, 'outside\n');

    const safePath = join(nestedDirectory, 'future', 'backup.rdb');
    const safeResult = runShell(
      'set -eu; . "$1"; if backup_path_has_symlink_component "$2" "$3"; then exit 1; fi',
      [backupPathScript, backupRoot, safePath],
    );
    expect(safeResult.status, `${safeResult.stdout}\n${safeResult.stderr}`).toBe(0);

    await symlink(outside, join(nestedDirectory, 'linked'));
    const unsafeResult = runShell(
      'set -eu; . "$1"; if backup_path_has_symlink_component "$2" "$3"; then exit 0; fi; exit 1',
      [backupPathScript, backupRoot, join(nestedDirectory, 'linked', 'backup.rdb')],
    );
    expect(unsafeResult.status, `${unsafeResult.stdout}\n${unsafeResult.stderr}`).toBe(0);
  });

  it('distinguishes a real remote mount from a directory on the root filesystem', async () => {
    const fixture = await mkdtemp(join(tmpdir(), 'subweb-backup-mount-'));
    temporaryDirectories.push(fixture);
    const mountPath = join(fixture, 'remote');
    await mkdir(mountPath);
    const findmnt = join(fixture, 'findmnt');
    await writeExecutable(findmnt, `#!/bin/sh
case "${'${FINDMNT_MODE:-local}'}" in
  local) printf '/\\n' ;;
  mounted) printf '%s\\n' "${'${BACKUP_MOUNT_PATH}'}" ;;
esac
`);

    const localResult = runShell(
      'set -eu; . "$1"; backup_mount_is_distinct "$2"',
      [backupPathScript, mountPath],
      { PATH: `${fixture}:${process.env.PATH}`, FINDMNT_MODE: 'local', BACKUP_MOUNT_PATH: mountPath },
    );
    expect(localResult.status).not.toBe(0);

    const mountedResult = runShell(
      'set -eu; . "$1"; backup_mount_is_distinct "$2"',
      [backupPathScript, mountPath],
      { PATH: `${fixture}:${process.env.PATH}`, FINDMNT_MODE: 'mounted', BACKUP_MOUNT_PATH: mountPath },
    );
    expect(mountedResult.status, `${mountedResult.stdout}\n${mountedResult.stderr}`).toBe(0);
  });

  it('preserves the prior-service recovery state until release commit succeeds', async () => {
    const reconcile = await read('scripts/vps/reconcile-release.sh');

    const startFunction = reconcile.slice(
      reconcile.indexOf('reconcile_release_start_prior_service() {'),
      reconcile.indexOf('reconcile_release_commit() {'),
    );
    expect(startFunction).not.toContain('RECONCILE_RELEASE_SERVICE_WAS_ACTIVE=0');
    const commitFunction = reconcile.slice(
      reconcile.indexOf('reconcile_release_commit() {'),
      reconcile.indexOf('reconcile_release_abort() {'),
    );
    expect(commitFunction).toContain('RECONCILE_RELEASE_SERVICE_WAS_ACTIVE=0');
  });

  it('reconciles release files while preserving deployment state and rejecting symlinks', async () => {
    const fixture = await makeShellFixture();
    const source = join(fixture, 'source');
    const target = join(fixture, 'target');
    await writeExecutable(join(fixture, 'bin', 'findmnt'), '#!/bin/sh\nprintf \'/\\n\'\n');
    await mkdir(join(source, 'scripts'), { recursive: true });
    await mkdir(join(target, '.runtime'), { recursive: true });
    await mkdir(join(target, '.local'), { recursive: true });
    await writeFile(join(source, 'compose.yaml'), 'new release\n');
    await writeFile(join(source, 'scripts', 'current.sh'), 'current\n');
    await writeFile(join(target, 'compose.yaml'), 'old release\n');
    await writeFile(join(target, 'stale.txt'), 'remove me\n');
    await writeFile(join(target, '.env'), 'APP_DOMAIN=kept.example\n', { mode: 0o600 });
    await writeFile(join(target, '.runtime', 'state'), 'runtime state\n');
    await writeFile(join(target, '.local', 'state'), 'local state\n');

    const result = runShell(
      'set -eu; . "$1"; reconcile_release_tree "$2" "$3"',
      [reconcileReleaseScript, source, target],
      { PATH: `${join(fixture, 'bin')}:${process.env.PATH}` },
    );
    expect(result.status, `${result.stdout}\n${result.stderr}`).toBe(0);
    expect(await readFile(join(target, 'compose.yaml'), 'utf8')).toBe('new release\n');
    expect(await readFile(join(target, 'scripts', 'current.sh'), 'utf8')).toBe('current\n');
    await expect(readFile(join(target, 'stale.txt'))).rejects.toMatchObject({ code: 'ENOENT' });
    expect(await readFile(join(target, '.env'), 'utf8')).toBe('APP_DOMAIN=kept.example\n');
    expect(await readFile(join(target, '.runtime', 'state'), 'utf8')).toBe('runtime state\n');
    expect(await readFile(join(target, '.local', 'state'), 'utf8')).toBe('local state\n');

    await writeFile(join(fixture, 'outside'), 'outside\n');
    await symlink(join(fixture, 'outside'), join(source, 'unsafe-link'));
    const unsafeResult = runShell(
      'set -eu; . "$1"; reconcile_release_tree "$2" "$3"',
      [reconcileReleaseScript, source, target],
      { PATH: `${join(fixture, 'bin')}:${process.env.PATH}` },
    );
    expect(unsafeResult.status).not.toBe(0);
  });

  it('ships an external TLS proxy contract without exposing the container publicly', async () => {
    const proxy = await read('deploy/nginx/subweb.conf');

    expect(proxy).toContain('listen 443 ssl');
    expect(proxy).toContain('proxy_pass http://subweb_gateway');
    expect(proxy).toContain('proxy_set_header Host $host');
    expect(proxy).toContain('server 127.0.0.1:18080');
    expect(proxy).toContain('include /etc/nginx/snippets/security-headers.conf');
    expect(proxy).not.toContain('0.0.0.0:18080');
  });
});
