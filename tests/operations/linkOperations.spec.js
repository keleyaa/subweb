import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { describe, expect, it } from 'vitest';

const root = path.resolve(import.meta.dirname, '../..');
const operation = (name) => path.join(root, 'scripts/operations', name);

describe('short-link data operations safety contracts', () => {
  it.each([
    ['backup-links.sh', []],
    ['restore-links.sh', ['--backup', '/tmp/missing.db']],
  ])('fails closed before Docker work when required arguments are absent: %s', (name, args) => {
    const result = spawnSync('sh', [operation(name), ...args], { encoding: 'utf8' });
    expect(result.status).not.toBe(0);
    expect(`${result.stdout}${result.stderr}`).not.toMatch(/REPLACE_WITH|IP_HASH_SECRET=/u);
  });

  it('requires explicit restore confirmation and an absolute regular snapshot', () => {
    const restore = fs.readFileSync(operation('restore-links.sh'), 'utf8');

    expect(restore).toContain("restore requires --confirm-stop-writes.");
    expect(restore).toContain('require_absolute_regular_file "$backup" \'backup\'');
    expect(restore).toContain('verify-links-backup.sh" --backup "$backup"');
    expect(restore).toContain('freeze_writes');
    expect(restore).toContain('prerestore');
    expect(restore).not.toContain('docker volume ls');
    expect(restore.indexOf('compose ps --all --quiet redis')).toBeLessThan(restore.indexOf('freeze_writes'));
    expect(restore).toContain('eq .Destination "/data"');
    expect(restore).toContain('eq .Type "volume"');
    expect(restore).toContain('/data/dump.rdb');
    expect(restore).not.toMatch(/compose down[^\n]*(?:--volumes|-v)/u);
  });

  it.each([
    ['cannot start', 1],
    ['is force-killed', 1],
    ['exits cleanly', 0],
    ['writers receive a new link on startup', 0],
    ['snapshot count differs', 1],
    ['writers fail to start', 1],
  ])('recovers the selected volume when the AOF loader %s (expected status %i)', (scenario, status) => {
    const scratch = fs.mkdtempSync(path.join(tmpdir(), 'subweb-restore-test-'));
    try {
      const write = (name, contents, mode = 0o600) => fs.writeFileSync(path.join(scratch, name), contents, { mode });
      write('snapshot.rdb', 'REDIS synthetic fixture');
      write('snapshot.rdb.keys', '3');
      write('stack.env', 'SHORT_LINKS_ENABLED=true\nREDIS_IMAGE=redis:fixture\nSHORTLINK_REDIS_PASSWORD=fixture\n');
      write('docker', `#!/bin/sh
printf '%s\\n' "$*" >> "$(dirname "$0")/calls"
case "$*" in
  'compose --env-file '*" ps --all --quiet redis") printf '%s\\n' abcdef123456 ;;
  'inspect --type container '*abcdef123456) printf '%s\\n' custom-target-volume ;;
  'run -d --network none '*) ${scenario === 'cannot start' ? 'exit 1' : "printf '%s\\n' loader"} ;;
  'exec loader '*" PING"|'exec loader '*" ping") echo PONG ;;
  'exec loader '*" INFO persistence") printf '%s\\n' aof_rewrite_in_progress:0 aof_rewrite_scheduled:0 aof_last_bgrewrite_status:ok ;;
  'exec loader '*" SHUTDOWN NOSAVE") exit 137 ;;
  'inspect --format {{.State.ExitCode}} loader') echo ${scenario === 'is force-killed' ? 137 : 0} ;;
  'compose --env-file '*" up -d --wait") touch "$(dirname "$0")/writers"; ${scenario === 'writers fail to start' ? 'exit 1' : ':'} ;;
  'compose --env-file '*" DBSIZE") if ${scenario === 'snapshot count differs' ? 'true' : 'false'} || { ${scenario === 'writers receive a new link on startup' ? 'true' : 'false'} && test -f "$(dirname "$0")/writers"; }; then echo 4; else echo 3; fi ;;
  'volume ls '*) exit 91 ;;
esac
`, 0o700);
      const result = spawnSync('sh', [operation('restore-links.sh'), '--backup', path.join(scratch, 'snapshot.rdb'), '--confirm-stop-writes'], {
        encoding: 'utf8',
        env: { ...process.env, PATH: `${scratch}:${process.env.PATH}`, SUBWEB_ENV_FILE: path.join(scratch, 'stack.env'), SUBWEB_OPERATIONS_LOCK: path.join(scratch, 'lock') },
      });
      const calls = fs.readFileSync(path.join(scratch, 'calls'), 'utf8');
      expect(result.status, result.stderr).toBe(status);
      expect(calls).toContain('custom-target-volume:/data:ro');
      const reappliesOldData = /custom-target-volume:\/data .*cp -a \/backup\/\. \/data\//u;
      if (status === 0) {
        expect(result.stdout).toContain('Short-link backup restored');
        expect(calls).not.toMatch(reappliesOldData);
      } else if (scenario === 'writers fail to start') {
        expect(result.stderr).toContain('restored data kept');
        expect(calls).not.toMatch(reappliesOldData);
      } else {
        expect(result.stderr).toContain('original data restored');
        expect(calls).toMatch(reappliesOldData);
      }
      expect(calls).toContain('up -d --wait');
      expect(calls).not.toContain('volume ls');
    } finally {
      fs.rmSync(scratch, { recursive: true, force: true });
    }
  });

  it.each(['gateway', 'linkvirel'])('restores the prior Gateway running state on a failed writer stop (%s)', (running) => {
    const result = spawnSync('sh', ['-c', `
      . "$(dirname "$0")/lib.sh"
      was_running=$1
      compose() {
        case "$*" in
          'ps --status running --services') echo "$was_running" ;;
          'stop linkvirel') return 1 ;;
          'start gateway') echo 'restarted gateway' >&2 ;;
        esac
      }
      freeze_writes
    `, operation('restore-links.sh'), running], { encoding: 'utf8' });
    expect(result.status).not.toBe(0);
    expect(result.stderr.includes('restarted gateway')).toBe(running === 'gateway');
  });

  it('writes a verified snapshot without tearing down the stack', () => {
    const backup = fs.readFileSync(operation('backup-links.sh'), 'utf8');

    expect(backup).toContain('redis-cli --no-auth-warning --rdb -');
    expect(backup).toContain("'REDIS'");
    expect(backup).toContain('verify-links-backup.sh');
    expect(backup).toContain('require_private_directory');
    expect(backup).not.toMatch(/compose down/u);
  });

  it('dispatches backup and restore through the subwebctl command', () => {
    const cli = fs.readFileSync(path.join(root, 'services/gateway/cmd/subwebctl/main.go'), 'utf8');
    const backup = fs.readFileSync(path.join(root, 'services/gateway/internal/ctl/backup.go'), 'utf8');
    const runtime = fs.readFileSync(path.join(root, 'services/gateway/internal/ctl/runtime.go'), 'utf8');

    expect(cli).toContain('case "backup":');
    expect(cli).toContain('case "restore":');
    expect(cli).toContain('confirm-stop-writes');
    expect(backup).toContain('redis-check-rdb');
    expect(runtime).not.toMatch(/"down"[^\n]*(?:--volumes|-v)/u);
  });

  it('imports SQLite rows with preflight conflicts and post-write verification', () => {
    const source = fs.readFileSync(operation('import-sqlite-links.sh'), 'utf8');

    expect(source).toContain('--export-links');
    expect(source).toContain('PXAT');
    expect(source).toContain('freeze_writes');
    expect(source).toContain('EXISTS');
    expect(source).toContain('mismatches');
    expect(source).toContain('PEXPIRETIME');
  });

  it('exports v1-compatible rows without writing to Redis', () => {
    const source = fs.readFileSync(operation('export-links-for-v1.sh'), 'utf8');

    expect(source).toContain('--scan');
    expect(source).toContain('PEXPIRETIME');
    expect(source).toContain('/ 1000');
    expect(source).not.toMatch(/redis-cli[^\n]*(?:SET|DEL|FLUSH)/u);
  });

  it('reports source differences without mutating either side', () => {
    const source = fs.readFileSync(operation('compare-link-sources.sh'), 'utf8');

    for (const key of ['identical=', 'redis_only=', 'sqlite_only=', 'url_mismatch=', 'expiry_mismatch=']) {
      expect(source).toContain(key);
    }
    expect(source).not.toMatch(/redis-cli/u);
  });

  it('provides an isolated drill guarded against production projects', () => {
    const source = fs.readFileSync(operation('verify-links-drill.sh'), 'utf8');

    expect(source).toContain('SUBWEB_DRILL_ISOLATED');
    expect(source).toContain('docker compose ls');
    expect(source).toContain('refusing to drill');
    expect(source).toContain('import-sqlite-links.sh');
    expect(source).toContain('export-links-for-v1.sh');
    expect(source).toContain('restore-links.sh');
  });

  it('migrates a legacy RDB by validating it before replacing the volume', () => {
    const migration = fs.readFileSync(operation('migrate-to-linkvirel.sh'), 'utf8');

    expect(migration).toContain('--rdb');
    expect(migration).toContain('--confirm-stop-writes');
    expect(migration).toContain('verify-links-backup.sh');
    expect(migration).toContain('restore-links.sh');
    expect(migration).not.toMatch(/compose down[^\n]*(?:--volumes|-v)/u);
  });

  it('keeps the retired Redis and MyUrls operations out of the repository', () => {
    for (const retired of [
      'backup-redis.sh',
      'restore-redis.sh',
      'verify-redis-backup.sh',
      'inventory-myurls-v1.sh',
      'migrate-myurls-v1.sh',
    ]) {
      expect(fs.existsSync(operation(retired))).toBe(false);
    }
  });
});
