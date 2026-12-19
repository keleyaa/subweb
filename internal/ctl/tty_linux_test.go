package ctl

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func openR53PTY(t *testing.T) *os.File {
	t.Helper()
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Close(fd) })
	if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	index, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	slave, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", index), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = slave.Close() })
	return slave
}

func TestR53TerminalWithoutControllingTTY(t *testing.T) {
	pty := openR53PTY(t)
	if !terminalOutput(pty) {
		t.Fatal("non-controlling PTY was not recognized")
	}
	devnull, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer devnull.Close()
	if terminalOutput(devnull) {
		t.Fatal("/dev/null was identified as a terminal")
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()
	conn, err := writer.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	getFlags := func() int {
		t.Helper()
		var flags int
		var flagErr error
		err := conn.Control(func(fd uintptr) { flags, flagErr = unix.FcntlInt(fd, unix.F_GETFL, 0) })
		if err != nil || flagErr != nil {
			t.Fatal(err, flagErr)
		}
		return flags
	}
	flags := getFlags()
	if terminalOutput(writer) || getFlags() != flags || flags&unix.O_NONBLOCK == 0 {
		t.Fatal("terminal probe changed the nonblocking pipe")
	}
}

func TestR53StderrPTYSignals(t *testing.T) {
	pty := openR53PTY(t)
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	spec := CommandSpec{
		Name: os.Args[0], Args: []string{"-test.run=^TestR52ProcessHelper$"},
		Env:    append(os.Environ(), "R52_HELPER=pipe-delayed", "R52_DIR="+dir, "GORACE=atexit_sleep_ms=0"),
		Stdout: writer, Stderr: pty,
	}
	go func() { done <- (ExecRunner{}).Run(ctx, spec) }()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if raw, err := os.ReadFile(filepath.Join(dir, "leaf")); err == nil {
			if pid, _ := strconv.Atoi(string(raw)); pid > 0 {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("child did not start")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("cancellation did not reach the wrapper")
	}
	if _, err := os.Stat(filepath.Join(dir, "handled")); err != nil {
		t.Fatal("the child did not receive the wrapper's SIGINT")
	}
	if _, err := os.Stat(filepath.Join(dir, "double")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("stderr PTY caused a second SIGINT")
	}
}
