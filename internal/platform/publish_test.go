package platform

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPublishNeverReplacesExistingFile(t *testing.T) {
	dir := t.TempDir()
	source, target := filepath.Join(dir, "temporary"), filepath.Join(dir, "track.mp3")
	if err := os.WriteFile(source, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := PublishNewFile(source, target); err == nil {
		t.Fatal("unexpected overwrite")
	}
	body, err := os.ReadFile(target)
	if err != nil || string(body) != "existing" {
		t.Fatalf("foreign file changed: %q, %v", body, err)
	}
	if err := PublishNewFile(source, filepath.Join(dir, "other.mp3")); err != nil {
		t.Fatal(err)
	}
}
