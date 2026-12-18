package ctl

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"regexp"
	"syscall"
	"time"
)

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

type contextWriter struct {
	ctx context.Context
	w   io.Writer
}

func (w contextWriter) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	return w.w.Write(p)
}

func lockFileContext(ctx context.Context, path string, op int) (*FileLock, error) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		lock, err := lockFile(path, op|syscall.LOCK_NB)
		if err == nil {
			return lock, nil
		}
		if !errors.Is(err, syscall.EAGAIN) && !errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, err
		}
		timer := time.NewTimer(25 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

// Recovery loads only Compose inputs. Runtime validation remains in normal startup.
func (r *Runtime) loadMaintenanceEnv() (map[string]string, error) {
	if err := RequireSecureEnvFile(r.EnvFile); err != nil {
		return nil, err
	}
	m, err := ParseEnvFile(r.EnvFile)
	if err != nil {
		return nil, err
	}
	if _, err := NormalizeImmutableImage(m["SUBWEB_IMAGE"]); err != nil {
		return nil, err
	}
	if name := m["COMPOSE_PROJECT_NAME"]; name != "" && !regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`).MatchString(name) {
		return nil, errors.New("invalid Compose project name")
	}
	if file := m["COMPOSE_FILE"]; file != "" && filepath.Clean(file) != "compose.yaml" {
		return nil, errors.New("maintenance requires COMPOSE_FILE=compose.yaml")
	}
	return m, nil
}
