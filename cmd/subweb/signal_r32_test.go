package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestR32OneShotInterrupt(t *testing.T) {
	// Re-exec only this test so no signal handlers in the parent test binary
	// can influence the CLI's default signal disposition.
	if cmd := os.Getenv("SUBWEB_R32_SIGNAL_HELPER"); cmd != "" {
		fmt.Println("ready")
		if cmd == "init" {
			_ = run(cmd, []string{"--interactive", "--trusted-proxy-cidr="})
		} else {
			if err := run(cmd, []string{"--dir", "."}); errors.Is(err, context.Canceled) {
				os.Exit(0)
			}
		}
		os.Exit(10)
	}
	for _, name := range []string{"init", "verify-backup"} {
		for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
			t.Run(name+"/"+sig.String(), func(t *testing.T) {
				dir := t.TempDir()
				if name == "verify-backup" {
					lock, err := os.OpenFile(filepath.Join(dir, ".subweb-backup.lock"), os.O_CREATE|os.O_RDWR, 0600)
					if err != nil {
						t.Fatal(err)
					}
					defer lock.Close()
					if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
						t.Fatal(err)
					}
				}
				ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestR32OneShotInterrupt$")
				cmd.Dir = dir
				cmd.Env = append(os.Environ(), "SUBWEB_R32_SIGNAL_HELPER="+name)
				in, err := cmd.StdinPipe()
				if err != nil {
					t.Fatal(err)
				}
				defer in.Close()
				out, err := cmd.StdoutPipe()
				if err != nil {
					t.Fatal(err)
				}
				if err = cmd.Start(); err != nil {
					t.Fatal(err)
				}
				stream := bufio.NewReader(out)
				if line, err := stream.ReadString('\n'); err != nil || line != "ready\n" {
					t.Fatalf("child ready: %q %v", line, err)
				}
				if name == "init" {
					if _, err = stream.ReadString(':'); err != nil {
						t.Fatal(err)
					}
				} else {
					time.Sleep(100 * time.Millisecond) // give the child time to block on the parent lock
				}
				if err = cmd.Process.Signal(sig); err != nil {
					t.Fatal(err)
				}
				var exit *exec.ExitError
				if err = cmd.Wait(); (name == "verify-backup" && err != nil) || (name == "init" && (!errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != sig)) {
					t.Errorf("%s ignored %s: %v", name, sig, err)
				}
				files, err := os.ReadDir(dir)
				if err != nil {
					t.Fatal(err)
				}
				for _, f := range files {
					if f.Name() != ".subweb-backup.lock" {
						t.Errorf("unexpected partial file %s", f.Name())
					}
				}
			})
		}
	}
}
