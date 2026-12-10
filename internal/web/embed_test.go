package web

import (
	"io/fs"
	"path/filepath"
	"testing"
)

func TestAllAssetFilesAreEmbedded(t *testing.T) {
	sub, err := SubFS()
	if err != nil {
		t.Fatalf("SubFS: %v", err)
	}
	err = filepath.WalkDir("assets", func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return walkErr
		}
		rel, err := filepath.Rel("assets", path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if _, err := fs.Stat(sub, rel); err != nil {
			t.Fatalf("embedded FS missing %s (hint: go:embed all:assets required for underscore/dot files): %v", rel, err)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("WalkDir(assets): %v", err)
	}
}
