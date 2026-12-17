package main

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestR32RedisPasswordFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "input")
	if err := os.WriteFile(path, []byte(" fixture \r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []os.FileMode{0644, 0640, 0601, 0600, 0400} {
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		got, err := readRedisPassword(path)
		if mode&0077 != 0 {
			if err == nil || got != "" || strings.Contains(err.Error(), "fixture") {
				t.Errorf("unsafe file mode %o", mode)
			}
		} else if err != nil || got != " fixture " {
			t.Errorf("private mode %o: %v", mode, err)
		}
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{link, dir} {
		if got, err := readRedisPassword(file); err == nil || got != "" {
			t.Errorf("expected rejection of %s", file)
		}
	}
}

func TestR32RedisPasswordPipe(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "pipe")
	if err := syscall.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := readRedisPassword(fifo)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Error("accepted FIFO")
		}
	case <-time.After(time.Second):
		// Release a blocked reader even when the regression returns.
		if f, err := os.OpenFile(fifo, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
			f.Close()
		}
		t.Fatal("blocked on FIFO")
	}
}
