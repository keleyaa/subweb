package ctl

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func r51Runtime(t *testing.T, run migrationTestRunner) *Runtime {
	t.Helper()
	d := t.TempDir()
	env := filepath.Join(d, ".env")
	if err := os.WriteFile(env, []byte("SUBWEB_IMAGE="+imageR32+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	return &Runtime{WorkDir: d, EnvFile: env, Runner: run, Stdout: io.Discard, Stderr: io.Discard}
}
func TestR51CleanupAutoRemoveRace(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	removes := 0
	up := false
	rt := r51Runtime(t, func(_ context.Context, s CommandSpec) error {
		switch {
		case slices.Contains(s.Args, "ps"):
			io.WriteString(s.Stdout, "running\tcom.docker.compose.oneoff=False\n")
		case slices.Contains(s.Args, "run"):
			cancel()
			return context.Canceled
		case s.Args[0] == "rm":
			removes++
			if removes < 3 {
				io.WriteString(s.Stderr, "removal of container is already in progress")
				return errors.New("409")
			}
			io.WriteString(s.Stderr, "No such container")
			return errors.New("404")
		case slices.Contains(s.Args, "up"):
			up = true
		}
		return nil
	})
	err := rt.updateContainerDB(ctx, "__write-db", strings.NewReader("fixture"))
	if !errors.Is(err, context.Canceled) || !up || removes != 3 {
		t.Fatalf("up=%v removes=%d err=%v", up, removes, err)
	}
}
func TestR51OneOffMaintenanceRejected(t *testing.T) {
	for _, backup := range []bool{false, true} {
		t.Run(map[bool]string{true: "backup", false: "write"}[backup], func(t *testing.T) {
			calls := 0
			rt := r51Runtime(t, func(_ context.Context, s CommandSpec) error {
				if slices.Contains(s.Args, "ps") {
					io.WriteString(s.Stdout, "running\tcom.docker.compose.oneoff=True\n")
					return nil
				}
				calls++
				return nil
			})
			var err error
			if backup {
				err = rt.BackupContainer(t.Context(), filepath.Join(t.TempDir(), "snapshot.db"), 0, 0)
			} else {
				err = rt.updateContainerDB(t.Context(), "__write-db", strings.NewReader("x"))
			}
			if err == nil || !strings.Contains(err.Error(), "one-off") || calls != 0 {
				t.Fatalf("calls=%d err=%v", calls, err)
			}
		})
	}
}

func TestR51OfflineBackupCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var name, removed string
	rt := r51Runtime(t, func(c context.Context, s CommandSpec) error {
		switch {
		case slices.Contains(s.Args, "ps"):
			return nil
		case slices.Contains(s.Args, "run"):
			i := slices.Index(s.Args, "--name")
			if i < 0 {
				t.Fatal("unnamed backup")
			}
			name = s.Args[i+1]
			cancel()
			return context.Canceled
		case s.Args[0] == "rm":
			if c.Err() != nil {
				t.Fatal("cleanup inherited cancellation")
			}
			removed = s.Args[len(s.Args)-1]
		}
		return nil
	})
	out := filepath.Join(t.TempDir(), "snapshot.db")
	err := rt.BackupContainer(ctx, out, 0, 0)
	if !errors.Is(err, context.Canceled) || !strings.HasPrefix(name, "subweb-bkop-") || removed != name {
		t.Fatalf("name=%q removed=%q err=%v", name, removed, err)
	}
	if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("partial backup was published")
	}
}
