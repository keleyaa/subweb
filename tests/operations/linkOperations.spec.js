import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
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
    expect(restore).toContain('/data/dump.rdb');
    expect(restore).not.toMatch(/compose down[^\n]*(?:--volumes|-v)/u);
  });

  it('writes a verified snapshot without tearing down the stack', () => {
    const backup = fs.readFileSync(operation('backup-links.sh'), 'utf8');

    expect(backup).toContain('redis-cli --no-auth-warning --rdb -');
    expect(backup).toContain("'REDIS'");
    expect(backup).toContain('verify-links-backup.sh');
    expect(backup).toContain('require_private_directory');
    expect(backup).not.toMatch(/compose down/u);
  });

  it('dispatches backup and restore through the production command', () => {
    const command = fs.readFileSync(path.join(root, 'scripts/subweb.sh'), 'utf8');

    expect(command).toContain('operations/backup-links.sh');
    expect(command).toContain('operations/restore-links.sh');
    expect(command).toContain('--backup "$2" --confirm-stop-writes');
    expect(command).not.toContain('backup-redis.sh');
    expect(command).not.toContain('restore-redis.sh');
    expect(command).not.toMatch(/compose down[^\n]*(?:--volumes|-v)/u);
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
