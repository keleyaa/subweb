package ctl

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestR50DatabaseStateAndCancellation(t *testing.T) {
	for _, state := range []string{"running", "restarting", "paused", "exited", "created", "dead", "", "running\nexited", "unknown"} {
		for _, canceled := range []bool{false, true} {
			t.Run(state+map[bool]string{true: "/cancel"}[canceled], func(t *testing.T) {
				dir := t.TempDir()
				env := filepath.Join(dir, ".env")
				if err := os.WriteFile(env, []byte("SUBWEB_IMAGE="+imageR32+"\nTRUSTED_PROXY_CIDR=172.18.0.0/16\n"), 0600); err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				var calls []string
				name := ""
				rt := Runtime{WorkDir: dir, EnvFile: env, Stdout: io.Discard, Stderr: io.Discard, Runner: migrationTestRunner(func(_ context.Context, s CommandSpec) error {
					if slices.Contains(s.Args, "ps") {
						if !slices.Contains(s.Args, "--all") {
							t.Error("missing --all")
						}
						io.WriteString(s.Stdout, state)
						return nil
					}
					if s.Args[0] == "rm" {
						calls = append(calls, "cleanup")
						if name == "" || !slices.Contains(s.Args, name) {
							t.Error("wrong cleanup target")
						}
						return nil
					}
					if slices.Contains(s.Args, "stop") {
						calls = append(calls, "stop")
						return nil
					}
					if slices.Contains(s.Args, "run") {
						calls = append(calls, "write")
						i := slices.Index(s.Args, "--name")
						if i < 0 {
							t.Error("missing one-off name")
						} else {
							name = s.Args[i+1]
						}
						if canceled {
							cancel()
							return context.Canceled
						}
						return nil
					}
					if slices.Contains(s.Args, "up") {
						calls = append(calls, "up")
						return nil
					}
					t.Fatalf("unexpected %v", s.Args)
					return nil
				})}
				err := rt.updateContainerDB(ctx, "__write-db", strings.NewReader("snapshot"))
				if state == "unknown" || strings.Contains(state, "\n") {
					if err == nil || len(calls) > 0 {
						t.Fatalf("unsafe state %v %v", calls, err)
					}
					return
				}
				want := []string{}
				if state == "running" || state == "restarting" || state == "paused" {
					want = append(want, "stop")
				}
				want = append(want, "write")
				if canceled {
					want = append(want, "cleanup")
				}
				if state == "running" || state == "restarting" {
					want = append(want, "up")
				}
				if !slices.Equal(calls, want) {
					t.Fatalf("calls %v want %v, err %v", calls, want, err)
				}
				if canceled && !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
				if !canceled && err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func TestR50BackupLockWaitAndCancel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "backup.lock")
	first, err := lockFile(path, syscall.LOCK_EX|syscall.LOCK_NB)
	if err != nil {
		t.Fatal(err)
	}
	released := false
	defer func() {
		if !released {
			first.Release()
		}
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Millisecond)
	if _, err := lockFileContext(ctx, path, syscall.LOCK_EX); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	cancel()
	go func() { time.Sleep(40 * time.Millisecond); first.Release() }()
	released = true
	next, err := lockFileContext(t.Context(), path, syscall.LOCK_EX)
	if err != nil {
		t.Fatal(err)
	}
	next.Release()
}

func TestR50DormantSecretRotation(t *testing.T) {
	for _, rotate := range []bool{false, true} {
		for _, value := range []string{"invalid", strings.Repeat("a", 64)} {
			dir := t.TempDir()
			path := filepath.Join(dir, ".env")
			raw := "SUBWEB_IMAGE=" + imageR32 + "\nAPP_DOMAIN=app.example\nAPI_DOMAIN=api.example\nSHORT_LINKS_ENABLED=false\nMANAGED_SUBSCRIPTIONS_ENABLED=false\nIP_HASH_SECRET=" + value + "\nMANAGED_SUBSCRIPTIONS_ADMIN_TOKEN=" + value + "\n"
			if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
				t.Fatal(err)
			}
			_, err := RunInit(t.Context(), InitOptions{WorkDir: dir, AppDomain: "app.example", APIDomain: "api.example", GatewayImage: imageR32, RotateSecrets: rotate})
			if err != nil {
				t.Fatal(err)
			}
			env, err := ParseEnvFile(path)
			if err != nil {
				t.Fatal(err)
			}
			for _, key := range []string{"IP_HASH_SECRET", "MANAGED_SUBSCRIPTIONS_ADMIN_TOKEN"} {
				if (rotate || value == "invalid") && env[key] != "" {
					t.Errorf("retained dormant %s", key)
				}
			}
		}
	}
}

func TestR50RestoreCancellationCleansStage(t *testing.T) {
	dir := t.TempDir()
	stage := t.TempDir()
	t.Setenv("TMPDIR", stage)
	path := filepath.Join(dir, "snapshot.db")
	data := make([]byte, 16<<20)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	if err := os.WriteFile(path+".sha256", []byte(fmt.Sprintf("%x  snapshot.db\n", sum)), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			select {
			case <-done:
				return
			default:
			}
			files, _ := filepath.Glob(filepath.Join(stage, "subweb-restore-*.db"))
			if len(files) > 0 {
				cancel()
				return
			}
			time.Sleep(50 * time.Microsecond)
		}
	}()
	_, cleanup, err := stageRestoreInputContext(ctx, path)
	if cleanup != nil {
		cleanup()
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
	files, _ := filepath.Glob(filepath.Join(stage, "subweb-restore-*.db"))
	if len(files) != 0 {
		t.Fatalf("leaked stage %v", files)
	}
}

func TestR50ExecRunnerInterrupt(t *testing.T) {
	if path := os.Getenv("SUBWEB_R50_INTERRUPT_HELPER"); path != "" {
		signals := make(chan os.Signal, 8)
		signal.Notify(signals, os.Interrupt)
		if err := os.WriteFile(path, []byte(fmt.Sprintf("ready %d %d", os.Getpid(), syscall.Getpgrp())), 0600); err != nil {
			os.Exit(4)
		}
		<-signals
		select {
		case <-signals:
			os.Exit(6)
		case <-time.After(100 * time.Millisecond):
		}
		if err := os.WriteFile(path, []byte("interrupt"), 0600); err != nil {
			os.Exit(5)
		}
		os.Exit(0)
	}
	path := filepath.Join(t.TempDir(), "signal")
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- (ExecRunner{}).Run(ctx, CommandSpec{Name: os.Args[0], Args: []string{"-test.run=^TestR50ExecRunnerInterrupt$"}, Env: append(os.Environ(), "SUBWEB_R50_INTERRUPT_HELPER="+path), Stdout: io.Discard, Stderr: io.Discard})
	}()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if data, _ := os.ReadFile(path); strings.HasPrefix(string(data), "ready ") {
			var pid, pgid int
			if _, err := fmt.Sscanf(string(data), "ready %d %d", &pid, &pgid); err != nil || pgid != pid || pgid == syscall.Getpgrp() {
				t.Fatalf("child process group %q", data)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("helper did not start")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); string(data) != "interrupt" {
		t.Fatal("child did not receive SIGINT")
	}
}
