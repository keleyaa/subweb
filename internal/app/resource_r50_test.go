package app

import (
	"net"
	"os"
	"path/filepath"
	"testing"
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
	for range 8 {
		var buf [1]byte
		if _, err := progress.Read(buf[:]); err != nil {
			t.Fatalf("progress timed out %v", err)
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	before := time.Now()
	var buf [1]byte
	if _, err := progress.Read(buf[:]); err == nil {
		t.Fatal("stalled read did not time out")
	}
	if time.Since(before) > 400*time.Millisecond {
		t.Fatal("idle timeout too slow")
	}
}
