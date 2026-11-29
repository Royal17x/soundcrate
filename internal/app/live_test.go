package app

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"soundcrate/internal/downloader"
	"soundcrate/internal/model"
	"soundcrate/internal/platform"
	"soundcrate/internal/storage"
	"soundcrate/internal/tools"
)

func TestLiveSoundCloudFlow(t *testing.T) {
	trackURL, playlistURL, toolDir := os.Getenv("SOUNDCRATE_TEST_TRACK"), os.Getenv("SOUNDCRATE_TEST_PLAYLIST"), os.Getenv("SOUNDCRATE_TEST_TOOLS")
	if trackURL == "" || playlistURL == "" || toolDir == "" {
		t.Skip("set SOUNDCRATE_TEST_TRACK, SOUNDCRATE_TEST_PLAYLIST and SOUNDCRATE_TEST_TOOLS")
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	root := t.TempDir()
	store, err := storage.Open(filepath.Join(root, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	settings := model.DefaultSettings()
	settings.DownloadDir = filepath.Join(root, "Audio")
	settings.YTDLPPath = filepath.Join(toolDir, "yt-dlp.exe")
	settings.FFmpegPath = filepath.Join(toolDir, "ffmpeg.exe")
	settings.FFprobePath = filepath.Join(toolDir, "ffprobe.exe")
	if err := store.SaveSettings(t.Context(), settings); err != nil {
		t.Fatal(err)
	}
	paths := platform.AppPaths{DataDir: root, TempDir: filepath.Join(root, "tmp")}
	manager := tools.New(root, root)
	engine := downloader.New(store, manager, paths, logger, nil)
	service := New(store, paths, manager, engine, logger, root)

	playlist, err := service.AnalyzeLink(playlistURL)
	if err != nil || playlist.Playlist == nil || len(playlist.Playlist.Entries) < 2 {
		t.Fatalf("playlist: kind %s, error %v", playlist.Kind, err)
	}
	total, available := len(playlist.Playlist.Entries), 0
	for _, entry := range playlist.Playlist.Entries {
		if entry.Available {
			available++
		}
	}
	if available < 2 {
		t.Fatalf("available entries: %d of %d", available, total)
	}
	t.Logf("playlist has %d positions, %d available, complete=%t", total, available, playlist.Playlist.Complete)

	track, err := service.AnalyzeLink(trackURL)
	if err != nil || track.Track == nil {
		t.Fatalf("track: kind %s, error %v", track.Kind, err)
	}
	engine.Start(t.Context())
	defer engine.Stop()
	enqueue, err := service.Enqueue(model.EnqueueRequest{Tracks: []model.Track{*track.Track}, DestDir: settings.DownloadDir})
	if err != nil || enqueue.Added != 1 {
		t.Fatalf("enqueue: %+v, %v", enqueue, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 80*time.Second)
	defer cancel()
	tick := time.NewTicker(300 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			t.Fatalf("download timed out: %v", ctx.Err())
		case <-tick.C:
			job, err := store.GetJob(ctx, enqueue.JobIDs[0])
			if err != nil {
				t.Fatal(err)
			}
			if job.State == model.JobFailed {
				t.Fatalf("download failed: %s", job.Error)
			}
			if job.State == model.JobCompleted {
				items, err := service.ListLibrary("", "")
				if err != nil || len(items) != 1 || items[0].SizeBytes <= 0 {
					t.Fatalf("read downloaded file from library: %+v, %v", items, err)
				}
				if _, err := os.Stat(items[0].Path); err != nil {
					t.Fatal(err)
				}
				t.Logf("downloaded %s with %d bytes", items[0].Format, items[0].SizeBytes)
				target := filepath.Join(root, "test GTA", "User Music")
				if _, err := service.SetGTATarget(target); err != nil {
					t.Fatal(err)
				}
				request := model.ExportRequest{LibraryIDs: []string{items[0].ID}, CreateDir: true}
				exported, err := service.ExportToGTA(request)
				if err != nil || exported.Exported != 1 {
					t.Fatalf("GTA export: %+v, %v", exported, err)
				}
				again, err := service.ExportToGTA(request)
				if err != nil || again.Skipped != 1 {
					t.Fatalf("repeated GTA export: %+v, %v", again, err)
				}
				if os.Getenv("SOUNDCRATE_TEST_BULK") == "1" {
					checkFullPlaylist(t, service, store, playlist.Playlist, settings.DownloadDir)
				}
				return
			}
		}
	}
}

func checkFullPlaylist(t *testing.T, service *Service, store *storage.Store, playlist *model.Playlist, dest string) {
	t.Helper()
	tracks := make([]model.Track, 0, len(playlist.Entries))
	for _, entry := range playlist.Entries {
		if entry.Available {
			tracks = append(tracks, entry.Track)
		}
	}
	result, err := service.Enqueue(model.EnqueueRequest{Tracks: tracks, PlaylistID: playlist.ID, PlaylistTitle: playlist.Title, DestDir: dest})
	if err != nil || result.Added != len(tracks) {
		t.Fatalf("enqueue full playlist: %+v, %v", result, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			t.Fatalf("bulk download timed out: %v", ctx.Err())
		case <-tick.C:
			done := 0
			for _, id := range result.JobIDs {
				job, err := store.GetJob(ctx, id)
				if err != nil {
					t.Fatal(err)
				}
				if job.State == model.JobFailed {
					t.Fatalf("track %q failed: %s", job.Title, job.Error)
				}
				if job.State == model.JobCompleted {
					item, err := store.GetLibraryItem(ctx, job.ResultID)
					if err != nil {
						t.Fatal(err)
					}
					info, err := os.Stat(item.Path)
					if err != nil || info.Size() < 1 {
						t.Fatalf("downloaded file %s: %v", item.Path, err)
					}
					done++
				}
			}
			if done == len(tracks) {
				t.Logf("downloaded every available track in the playlist: %d of %d", done, len(playlist.Entries))
				return
			}
		}
	}
}
