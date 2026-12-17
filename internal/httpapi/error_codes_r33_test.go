package httpapi

import (
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The Docker frontend stage only has web/. Keep its localization fixture
// in sync with the direct codes and the errors forwarded through mapErr.
func TestServerErrorCodesR33(t *testing.T) {
	data, err := os.ReadFile("../../web/tests/serverErrorCodes.json")
	if err != nil {
		t.Fatal(err)
	}
	var codes []string
	if err := json.Unmarshal(data, &codes); err != nil {
		t.Fatal(err)
	}
	// Keyed and positional Error literals, writeErr / rejectUnreadBody
	// calls, and the named text field error code.
	pattern := regexp.MustCompile(`(?:\bCode:\s*|(?:http\.Status[A-Za-z]+|499),\s*|Error\{\d+,\s*|TextFieldInvalidCode\s*=\s*)"([a-z][a-z0-9_]*)"`)
	actual := make(map[string]bool)
	for _, dir := range []string{".", "../engine", "../netguard"} {
		err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for _, match := range pattern.FindAllSubmatch(src, -1) {
				actual[string(match[1])] = true
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if got := slices.Sorted(maps.Keys(actual)); !slices.Equal(got, codes) {
		t.Errorf("update web/tests/serverErrorCodes.json and its translations, backend codes %q, fixture %q", got, codes)
	}
}
