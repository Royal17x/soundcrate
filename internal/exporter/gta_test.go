package exporter

import (
	"os"
	"path/filepath"
	"testing"

	"soundcrate/internal/model"
	"soundcrate/internal/platform"
	"soundcrate/internal/storage"
)

func TestExportPreservesForeignAndModifiedFiles(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	store, err := storage.Open(filepath.Join(root, "state", "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	target := filepath.Join(root, "GTA test", "User Music")
	if err := ValidateTarget(target); err != nil {
		t.Fatalf("valid new User Music path: %v", err)
	}
	if err := os.MkdirAll(target, 0700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(root, "original.mp3")
	if err := os.WriteFile(source, []byte("test audio bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	item := model.LibraryItem{ID: "library-1", TrackID: "local:1", Title: "Кириллица", Artist: "Artist", Path: source, Format: "mp3", Provider: model.ProviderLocal, AddedAt: model.Now()}
	if err := store.InsertLibraryItem(ctx, item); err != nil {
		t.Fatal(err)
	}
	name := platform.BuildFileName(item.Artist, item.Title, platform.ShortID(item.TrackID), ".mp3", 110)
	foreign := filepath.Join(target, name)
	if err := os.WriteFile(foreign, []byte("foreign"), 0600); err != nil {
		t.Fatal(err)
	}
	exporter := &Exporter{Store: store}
	ids := []string{item.ID}
	if _, err := exporter.Export(ctx, ids, filepath.Dir(target), "custom", false, nil); err == nil {
		t.Fatal("export accepted a path other than User Music")
	}
	first, err := exporter.Export(ctx, ids, target, "custom", false, nil)
	if err != nil || first.Exported != 1 {
		t.Fatalf("first export: %+v, %v", first, err)
	}
	again, err := exporter.Export(ctx, ids, target, "custom", false, nil)
	if err != nil || again.Skipped != 1 {
		t.Fatalf("second export: %+v, %v", again, err)
	}
	record, err := store.GetExport(ctx, item.ID, "custom")
	if err != nil || record == nil || record.FileName == name {
		t.Fatalf("export ownership: %+v, %v", record, err)
	}
	files, err := os.ReadDir(target)
	if err != nil || len(files) != 2 {
		t.Fatalf("expected only two audio files in User Music, got %v, %v", files, err)
	}
	exported := filepath.Join(target, record.FileName)
	if err := os.WriteFile(exported, []byte("changed outside the app"), 0600); err != nil {
		t.Fatal(err)
	}
	removed, conflicts, failed, _, err := exporter.Remove(ctx, ids, "custom")
	if err != nil || removed != 0 || conflicts != 1 || failed != 0 {
		t.Fatalf("remove: %d, %d, %d, %v", removed, conflicts, failed, err)
	}
	for file, want := range map[string]string{foreign: "foreign", exported: "changed outside the app", source: "test audio bytes"} {
		got, err := os.ReadFile(file)
		if err != nil || string(got) != want {
			t.Fatalf("file %s: %q, %v", file, got, err)
		}
	}
}
