package httpapi

import (
	"errors"
	"io/fs"
	"testing"

	"github.com/keleyaa/subweb/internal/webui"
)

func TestEmbeddedAssetsArePublic(t *testing.T) {
	bundle, err := webui.FS()
	if errors.Is(err, fs.ErrNotExist) {
		t.Skip("frontend bundle not built; CI runs npm run build before this test")
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := fs.WalkDir(bundle, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() && !isPublicAsset(path) {
			t.Errorf("embedded asset is blocked by the HTTP allowlist: %s", path)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
