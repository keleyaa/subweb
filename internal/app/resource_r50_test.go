package app

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"
)

func TestR50AdminSocketCanonical(t *testing.T) {
	for _, path := range []string{"/tmp/subweb-bk-a/../subweb-bk-b/db.sock", "/tmp//subweb-bk-a/db.sock", "/tmp/subweb-bk-a//db.sock"} {
		dir := t.TempDir()
		if err := os.Symlink(path, filepath.Join(dir, backupLocator)); err != nil {
			t.Fatal(err)
		}
		if _, err := adminSocketPath(dir); err == nil {
			t.Errorf("accepted noncanonical locator %q", path)
		}
	}
}

func TestR50IdleProgressAndStall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, b := net.Pipe()
		defer a.Close()
		defer b.Close()
		progress := &idleConn{Conn: a, idle: 80 * time.Millisecond, end: time.Now().Add(time.Second)}
		done := make(chan error, 1)
		go func() {
			for range 8 {
				time.Sleep(25 * time.Millisecond)
				if _, err := b.Write([]byte("x")); err != nil {
					done <- err
					return
				}
			}
			done <- nil
		}()
		var buf [1]byte
		for range 8 {
			if n, err := progress.Read(buf[:]); err != nil || n != 1 || buf[0] != 'x' {
				t.Fatalf("progress returned %d bytes, err=%v", n, err)
			}
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		before := time.Now()
		if _, err := progress.Read(buf[:]); !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("stalled read returned %v", err)
		}
		if elapsed := time.Since(before); elapsed != progress.idle {
			t.Fatalf("idle timeout %s, want %s", elapsed, progress.idle)
		}
	})
}
