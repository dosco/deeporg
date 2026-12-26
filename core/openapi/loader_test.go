package openapi

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadIgnoresSpecsOnDisk(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.MkdirAll("config/specs", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join("config", "specs", "stale.yaml"), []byte(inlineWidgetsSpec), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := Load(nil, nil)
	if err != nil || len(got.Registry.Specs) > 0 || len(got.Warnings) > 0 {
		t.Fatalf("implicit spec load: %+v %v", got, err)
	}
}
