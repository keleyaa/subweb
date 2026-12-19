package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/keleyaa/subweb/internal/store"
)

func TestR51PreserveOwnership(t *testing.T) {
	called := false
	if err := preserveOwnership(os.Geteuid(), os.Getegid(), os.Geteuid(), os.Getegid(), func(int, int) error { called = true; return errors.New("unexpected") }); err != nil || called {
		t.Fatal("same owner was changed")
	}
	for _, e := range []error{syscall.EPERM, syscall.ENOTSUP, syscall.EOPNOTSUPP, syscall.ENOSYS, syscall.EINVAL} {
		if err := preserveOwnership(os.Geteuid(), os.Getegid(), os.Geteuid()+1, os.Getegid()+1, func(int, int) error { return e }); err != nil {
			t.Fatal(err)
		}
	}
	if err := preserveOwnership(os.Geteuid(), os.Getegid(), os.Geteuid()+1, os.Getegid()+1, func(int, int) error { return syscall.EIO }); !errors.Is(err, syscall.EIO) {
		t.Fatal(err)
	}
}
func TestR51RestoreOwnership(t *testing.T) {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		t.Skip("Linux root is required for different-owner restore integration")
	}
	src, err := store.Open(DBPath(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	var snapshot bytes.Buffer
	if _, err = src.BackupTo(&snapshot); err != nil {
		t.Fatal(err)
	}
	src.Close()
	for _, existing := range []bool{false, true} {
		t.Run(map[bool]string{false: "missing", true: "existing"}[existing], func(t *testing.T) {
			d := t.TempDir()
			if err := os.Chown(d, 65532, 65532); err != nil {
				t.Fatal(err)
			}
			want := uint32(65532)
			if existing {
				if err := InstallDBContext(t.Context(), DBPath(d), bytes.NewReader(snapshot.Bytes())); err != nil {
					t.Fatal(err)
				}
				if err := os.Chown(DBPath(d), 65533, 65533); err != nil {
					t.Fatal(err)
				}
				want = 65533
			}
			if err := InstallDBContext(t.Context(), DBPath(d), bytes.NewReader(snapshot.Bytes())); err != nil {
				t.Fatal(err)
			}
			for _, p := range []string{DBPath(d), DBPath(d) + ".lock"} {
				info, err := os.Stat(p)
				if err != nil {
					t.Fatal(err)
				}
				st := info.Sys().(*syscall.Stat_t)
				if st.Uid != want || st.Gid != want {
					t.Fatalf("%s owner=%d:%d want=%d", filepath.Base(p), st.Uid, st.Gid, want)
				}
			}
		})
	}
}

func TestR52FailedRestoreLockOwnership(t *testing.T) {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		t.Skip("Linux root required")
	}
	for _, cancelled := range []bool{false, true} {
		t.Run(map[bool]string{false: "invalid", true: "cancelled"}[cancelled], func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Chown(dir, 65532, 65532); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			input := io.Reader(strings.NewReader("invalid snapshot"))
			if cancelled {
				input = cancelRestoreReader{cancel}
			}
			if err := InstallDBContext(ctx, DBPath(dir), input); err == nil {
				t.Fatal("invalid snapshot accepted")
			}
			info, err := os.Stat(DBPath(dir) + ".lock")
			if err != nil {
				t.Fatal(err)
			}
			stat := info.Sys().(*syscall.Stat_t)
			if stat.Uid != 65532 || stat.Gid != 65532 {
				t.Fatalf("owner=%d:%d", stat.Uid, stat.Gid)
			}
		})
	}
}

type cancelRestoreReader struct{ cancel context.CancelFunc }

func (r cancelRestoreReader) Read([]byte) (int, error) { r.cancel(); return 0, context.Canceled }
