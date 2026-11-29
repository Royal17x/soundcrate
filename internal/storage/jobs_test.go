package storage

import (
	"path/filepath"
	"testing"

	"soundcrate/internal/model"
)

func TestInterruptedQueueRecovery(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "queue.db")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, job := range []model.Job{
		{ID: "active", TrackID: "sc:one", State: model.JobDownloading},
		{ID: "queued", TrackID: "sc:two", State: model.JobQueued},
		{ID: "finished", TrackID: "sc:three", State: model.JobCompleted},
	} {
		if err := store.InsertJob(ctx, job); err != nil {
			_ = store.Close()
			t.Fatal(err)
		}
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	got, err := store.MarkInterrupted(ctx)
	if err != nil || got != 1 {
		t.Fatalf("recovered %d jobs, error %v", got, err)
	}
	for id, want := range map[string]model.JobState{
		"active":   model.JobInterrupted,
		"queued":   model.JobQueued,
		"finished": model.JobCompleted,
	} {
		job, err := store.GetJob(ctx, id)
		if err != nil || job.State != want {
			t.Fatalf("%s state %q, want %q, error %v", id, job.State, want, err)
		}
	}
}
