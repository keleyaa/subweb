package ctl

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestR52ProcessHelper(t *testing.T) {
	mode := os.Getenv("R52_HELPER")
	if mode == "" {
		return
	}
	dir := os.Getenv("R52_DIR")
	if mode == "leaf" || mode == "leaf-ignore" {
		signals := make(chan os.Signal, 4)
		signal.Notify(signals, os.Interrupt)
		os.WriteFile(filepath.Join(dir, "leaf"), []byte(strconv.Itoa(os.Getpid())), 0600)
		if mode == "leaf-ignore" {
			for {
				<-signals
			}
		}
		<-signals
		time.Sleep(30 * time.Millisecond)
		select {
		case <-signals:
			os.WriteFile(filepath.Join(dir, "double"), []byte("double"), 0600)
		default:
		}
		os.WriteFile(filepath.Join(dir, "handled"), []byte("single"), 0600)
		os.Exit(0)
	}
	signals := make(chan os.Signal, 4)
	signal.Notify(signals, os.Interrupt)
	child := exec.Command(os.Args[0], "-test.run=^TestR52ProcessHelper$")
	child.Env = append(os.Environ(), "R52_HELPER=leaf", "GORACE=atexit_sleep_ms=0")
	if mode == "ignore" {
		child.Env = append(os.Environ(), "R52_HELPER=leaf-ignore", "GORACE=atexit_sleep_ms=0")
	}
	child.Stdout, child.Stderr = os.Stdout, os.Stderr
	if err := child.Start(); err != nil {
		os.Exit(2)
	}
	wait := make(chan error, 1)
	go func() { wait <- child.Wait() }()
	for {
		select {
		case <-wait:
			os.Exit(0)
		case <-signals:
			if mode == "pipe-delayed" {
				time.Sleep(10 * time.Millisecond)
			}
			if mode == "pipe" || mode == "pipe-delayed" {
				child.Process.Signal(os.Interrupt)
			}
		}
	}
}
func TestR52ExecRunnerGroups(t *testing.T) {
	modes := []string{"pipe", "ignore"}
	if terminalOutput(os.Stdout) {
		modes = append(modes, "tty")
	}
	for _, mode := range modes {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			var out io.Writer = io.Discard
			if mode == "tty" {
				out = os.Stdout
			}
			spec := CommandSpec{Name: os.Args[0], Args: []string{"-test.run=^TestR52ProcessHelper$"}, Env: append(os.Environ(), "R52_HELPER="+mode, "R52_DIR="+dir, "GORACE=atexit_sleep_ms=0"), Stdout: out, Stderr: out}
			go func() { done <- (ExecRunner{}).Run(ctx, spec) }()
			deadline := time.Now().Add(3 * time.Second)
			var leaf int
			for time.Now().Before(deadline) {
				raw, err := os.ReadFile(filepath.Join(dir, "leaf"))
				if err == nil {
					leaf, _ = strconv.Atoi(string(raw))
					if leaf > 0 {
						break
					}
				}
				time.Sleep(time.Millisecond)
			}
			if leaf == 0 {
				cancel()
				<-done
				t.Fatal("leaf did not start")
			}
			start := time.Now()
			cancel()
			select {
			case <-done:
			case <-time.After(12 * time.Second):
				t.Fatal("cancellation stuck")
			}
			if mode != "ignore" {
				if time.Since(start) > time.Second {
					t.Fatal("graceful cancellation was delayed")
				}
				if _, err := os.Stat(filepath.Join(dir, "handled")); err != nil {
					t.Fatal("leaf did not handle SIGINT")
				}
				if _, err := os.Stat(filepath.Join(dir, "double")); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("duplicate SIGINT")
				}
			}
			// ESRCH or a transient Linux zombie proves the descendant is no longer running.
			deadline = time.Now().Add(time.Second)
			for time.Now().Before(deadline) {
				err := syscall.Kill(leaf, 0)
				if errors.Is(err, syscall.ESRCH) {
					return
				}
				raw, e := os.ReadFile(fmt.Sprintf("/proc/%d/stat", leaf))
				if e == nil && strings.Contains(string(raw), ") Z ") {
					return
				}
				time.Sleep(10 * time.Millisecond)
			}
			t.Fatalf("orphan remains pid=%d", leaf)
		})
	}
}

// Opt in to the local Docker event observer. It creates no containers and
// requires a real terminal so Docker takes its interactive forwarding path.
func TestR52DockerComposeTTY(t *testing.T) {
	if os.Getenv("R52_DOCKER_TTY") != "1" {
		t.Skip("opt-in local Docker terminal check")
	}
	if !terminalOutput(os.Stdout) {
		t.Fatal("real terminal required")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "compose.yaml")
	if err := os.WriteFile(file, []byte("services:\n  fixture:\n    image: nginx@sha256:4870c12cd2ca986de501a804b4f506ad3875a0b1874940ba0a2c7f763f1855b2\n"), 0600); err != nil {
		t.Fatal(err)
	}
	project := "r52-tty-" + strconv.Itoa(os.Getpid())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	timer := time.AfterFunc(time.Second, cancel)
	defer timer.Stop()
	start := time.Now()
	err := (ExecRunner{}).Run(ctx, CommandSpec{Name: "docker", Args: []string{"compose", "--project-name", project, "-f", file, "events"}, Stdout: os.Stdout, Stderr: os.Stderr})
	elapsed := time.Since(start)
	if ctx.Err() == nil || elapsed >= 2*time.Second {
		t.Fatalf("elapsed=%s ctx=%v err=%v", elapsed, ctx.Err(), err)
	}
	listing, e := exec.Command("ps", "-ax", "-o", "pid=,pgid=,args=").Output()
	if e != nil {
		t.Fatal(e)
	}
	for _, line := range strings.Split(string(listing), "\n") {
		if strings.Contains(line, project) {
			t.Fatalf("compose observer remains %s", line)
		}
	}
	t.Logf("terminal cancellation elapsed=%s err=%v no remaining observer", elapsed, err)
}
