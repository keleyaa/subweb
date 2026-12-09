package ctl

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Backup creates a verified Redis RDB snapshot (.rdb + .sha256) for short-link storage.
func (r *Runtime) Backup(ctx context.Context, outputPath string) error {
	r.defaults()
	if outputPath == "" {
		return errors.New("backup requires --output /absolute/path/backup.rdb")
	}
	if !filepath.IsAbs(outputPath) {
		return errors.New("backup --output must be an absolute path")
	}

	lock, err := AcquireLock(r.EnvFile)
	if err != nil {
		return err
	}
	defer lock.Release()

	envMap, err := r.loadValidatedEnv()
	if err != nil {
		return err
	}
	if envMap["SHORT_LINKS_ENABLED"] == "false" {
		return errors.New("short links are disabled; there is no Redis short-link store to back up")
	}
	redisPassword := envMap["SHORTLINK_REDIS_PASSWORD"]
	if redisPassword == "" {
		return errors.New("SHORTLINK_REDIS_PASSWORD is missing from .env")
	}

	if err := os.MkdirAll(filepath.Dir(outputPath), 0o700); err != nil {
		return err
	}
	var rdb bytes.Buffer
	err = r.runCompose(
		ctx,
		r.EnvFile,
		envMap,
		&rdb,
		r.Stderr,
		"exec", "-T", "redis",
		"redis-cli", "--no-auth-warning", "-a", redisPassword, "--rdb", "-",
	)
	if err != nil {
		return fmt.Errorf("capture Redis RDB snapshot: %w", err)
	}
	if rdb.Len() == 0 {
		return errors.New("captured Redis RDB snapshot is empty")
	}

	// Verify snapshot integrity with redis-check-rdb inside the redis container.
	if err := r.verifyRDBBytes(ctx, envMap, rdb.Bytes()); err != nil {
		return fmt.Errorf("RDB integrity verification failed: %w", err)
	}

	if err := WriteFileAtomic(outputPath, rdb.Bytes(), 0o600); err != nil {
		return fmt.Errorf("write backup file: %w", err)
	}
	sum := sha256.Sum256(rdb.Bytes())
	shaLine := fmt.Sprintf("%s  %s\n", hex.EncodeToString(sum[:]), filepath.Base(outputPath))
	if err := WriteFileAtomic(outputPath+".sha256", []byte(shaLine), 0o600); err != nil {
		return fmt.Errorf("write backup checksum: %w", err)
	}
	fmt.Fprintf(r.Stdout, "Backup verified and written: %s (%d bytes)\n", outputPath, rdb.Len())
	return nil
}

// Restore restores a verified Redis RDB snapshot after explicitly confirming write stop.
func (r *Runtime) Restore(ctx context.Context, backupPath string, confirmStopWrites bool) error {
	r.defaults()
	if !confirmStopWrites {
		return errors.New("restore requires --confirm-stop-writes to stop writes during restore")
	}
	if !filepath.IsAbs(backupPath) {
		return errors.New("restore --backup must be an absolute path")
	}
	info, err := os.Lstat(backupPath)
	if err != nil {
		return fmt.Errorf("stat backup file: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return errors.New("restore backup must be a regular, non-symlink file")
	}

	lock, err := AcquireLock(r.EnvFile)
	if err != nil {
		return err
	}
	defer lock.Release()

	envMap, err := r.loadValidatedEnv()
	if err != nil {
		return err
	}
	if envMap["SHORT_LINKS_ENABLED"] == "false" {
		return errors.New("short links are disabled; cannot restore Redis short-link store")
	}

	data, err := os.ReadFile(backupPath)
	if err != nil {
		return err
	}
	if shaBytes, err := os.ReadFile(backupPath + ".sha256"); err == nil {
		expected := strings.Fields(string(shaBytes))
		if len(expected) == 0 {
			return errors.New("checksum sidecar is empty")
		}
		actual := sha256.Sum256(data)
		if !strings.EqualFold(expected[0], hex.EncodeToString(actual[:])) {
			return errors.New("backup SHA-256 checksum mismatch")
		}
	}
	if err := r.verifyRDBBytes(ctx, envMap, data); err != nil {
		return fmt.Errorf("backup RDB verification failed: %w", err)
	}

	// Stop writers before swapping Redis data.
	if err := r.runCompose(ctx, r.EnvFile, envMap, r.Stdout, r.Stderr, "stop", "gateway", "linkvirel"); err != nil {
		return fmt.Errorf("stop writers: %w", err)
	}
	if err := r.runCompose(ctx, r.EnvFile, envMap, r.Stdout, r.Stderr, "stop", "redis"); err != nil {
		return fmt.Errorf("stop redis: %w", err)
	}

	// Replace dump.rdb and remove stale appendonly files inside redis-data via a one-off redis container.
	loadCmd := r.composeArgs(
		r.EnvFile,
		envMap,
		"run", "--rm", "-T", "--no-deps", "--entrypoint", "/bin/sh", "redis",
		"-c", "rm -rf /data/appendonlydir /data/appendonly.aof* /data/dump.rdb && cat > /data/dump.rdb && chown redis:redis /data/dump.rdb && chmod 0600 /data/dump.rdb",
	)
	if err := r.Runner.Run(ctx, CommandSpec{
		Dir:    r.WorkDir,
		Name:   "docker",
		Args:   loadCmd,
		Stdin:  bytes.NewReader(data),
		Stdout: r.Stdout,
		Stderr: r.Stderr,
	}); err != nil {
		return fmt.Errorf("load RDB into redis-data volume: %w", err)
	}

	if err := r.runCompose(ctx, r.EnvFile, envMap, r.Stdout, r.Stderr, "up", "-d", "--no-build", "--pull", "never", "--wait"); err != nil {
		return fmt.Errorf("restart stack after restore: %w", err)
	}
	fmt.Fprintf(r.Stdout, "Restore completed and stack is healthy: %s\n", backupPath)
	return nil
}

func (r *Runtime) verifyRDBBytes(ctx context.Context, envMap map[string]string, data []byte) error {
	args := r.composeArgs(
		r.EnvFile,
		envMap,
		"exec", "-T", "redis",
		"sh", "-c", "tmp=/tmp/subweb-check-$$.rdb; trap 'rm -f \"$tmp\"' EXIT; cat > \"$tmp\" && redis-check-rdb \"$tmp\"",
	)
	return r.Runner.Run(ctx, CommandSpec{
		Dir:    r.WorkDir,
		Name:   "docker",
		Args:   args,
		Stdin:  bytes.NewReader(data),
		Stdout: io.Discard,
		Stderr: r.Stderr,
	})
}
