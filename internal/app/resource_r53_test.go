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

func TestR53RestoreExistingOwnership(t *testing.T) {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		t.Skip("requires Linux root with filesystem ownership support")
	}
	db, err := store.Open(DBPath(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	var snapshot bytes.Buffer
	if _, err := db.BackupTo(&snapshot); err != nil {
		t.Fatal(err)
	}
	db.Close()

	for _, tc := range []struct {
		name       string
		dir, owner int
		lockOwner  int // -1 leaves the initial lock absent.
		input      string
	}{
		{"existing-lock-invalid", 65532, 65533, 65533, "invalid"},
		{"existing-lock-canceled", 65532, 65533, 65533, "canceled"},
		{"root-owned-database", 65532, 0, 65532, "snapshot"},
		{"missing-lock-invalid", 0, 65532, -1, "invalid"},
		{"missing-lock-canceled", 0, 65532, -1, "canceled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := DBPath(dir)
			if err := os.Chown(dir, tc.dir, tc.dir); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, snapshot.Bytes(), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chown(path, tc.owner, tc.owner); err != nil {
				t.Fatal(err)
			}
			if tc.lockOwner >= 0 {
				if err := os.WriteFile(path+".lock", nil, 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.Chown(path+".lock", tc.lockOwner, tc.lockOwner); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var input io.Reader = bytes.NewReader(snapshot.Bytes())
			switch tc.input {
			case "invalid":
				input = strings.NewReader("invalid snapshot")
			case "canceled":
				input = cancelRestoreReader{cancel}
			}
			err := InstallDBContext(ctx, path, input)
			if (err == nil) != (tc.input == "snapshot") || (tc.input == "canceled" && !errors.Is(err, context.Canceled)) {
				t.Fatalf("unexpected restore result: %v", err)
			}
			for _, file := range []string{path, path + ".lock"} {
				info, err := os.Stat(file)
				if err != nil {
					t.Fatal(err)
				}
				st := info.Sys().(*syscall.Stat_t)
				if int(st.Uid) != tc.owner || int(st.Gid) != tc.owner {
					t.Errorf("%s owner=%d:%d want %d", filepath.Base(file), st.Uid, st.Gid, tc.owner)
				}
			}
		})
	}
}
