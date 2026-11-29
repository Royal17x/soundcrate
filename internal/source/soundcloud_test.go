package source

import (
	"os"
	"testing"
	"time"
)

func TestPlaylistPreviewWithUnresolvedTracks(t *testing.T) {
	t.Parallel()
	playlist := buildPlaylist(&ytdlpInfo{
		ID: "42", PlaylistCount: 5,
		Entries: []ytdlpEntry{
			{ID: "123", URL: "https://soundcloud.com/author/first-track", Type: "url_transparent"},
			{ID: "234", URL: "https://api-v2.soundcloud.com/tracks/234", Type: "url_transparent"},
			{ID: "345", URL: "https://api-v2.soundcloud.com/tracks/other", Type: "url_transparent"},
			{ID: "456", URL: "https://soundcloud.com/author/private-track", Availability: "private"},
			{},
		},
	}, Link{Canonical: "https://soundcloud.com/author/sets/album"})
	if !playlist.Complete || len(playlist.Entries) != 5 || playlist.Note == "" {
		t.Fatalf("unexpected preview: %+v", playlist)
	}
	for i, entry := range playlist.Entries {
		if entry.Available != (i < 2) || entry.Position != i+1 || entry.Track.Title == "" {
			t.Errorf("position %d: %+v", i+1, entry)
		}
	}
	if got := playlist.Entries[1].Track.Canonical; got != "https://api-v2.soundcloud.com/tracks/234" {
		t.Errorf("track by ID: %q", got)
	}
}

func TestPublicPlaylistPreviewDoesNotRequireCompleteTrackMetadata(t *testing.T) {
	t.Parallel()
	const url = "https://soundcloud.com/author/sets/album"
	const page = `<script>window.__sc_hydration = [
		{"hydratable":"anonymousId","data":"unused"},
		{"hydratable":"playlist","data":{"id":42,"kind":"playlist","title":"Album",
		 "permalink_url":"https://soundcloud.com/author/sets/album","public":true,"sharing":"public",
		 "track_count":2,"tracks":[{"id":123,"permalink_url":"https://soundcloud.com/author/song","title":"Song"},
		 {"id":234,"policy":"BLOCK"}]}}
	];</script>`
	info, err := parsePublicPlaylist([]byte(page), url)
	if err != nil {
		t.Fatal(err)
	}
	result := buildPlaylist(&info, Link{Canonical: url})
	if !result.Complete || len(result.Entries) != 2 || !result.Entries[0].Available || result.Entries[1].Available {
		t.Fatalf("unexpected playlist preview: %+v", result)
	}
	if _, err := parsePublicPlaylist([]byte(page), url+"-other"); err == nil {
		t.Fatal("preview accepted a different playlist")
	}
}

func TestLiveSoundCloudPlaylistPreview(t *testing.T) {
	exe, raw := os.Getenv("SOUNDCRATE_TEST_YTDLP"), os.Getenv("SOUNDCRATE_TEST_PREVIEW")
	if exe == "" || raw == "" {
		t.Skip("set SOUNDCRATE_TEST_YTDLP and SOUNDCRATE_TEST_PREVIEW")
	}
	start := time.Now()
	link, err := ParseLink(t.Context(), raw, nil)
	if err != nil {
		t.Fatal(err)
	}
	result, err := NewSoundCloud(exe, "").Analyze(t.Context(), link)
	if err != nil {
		t.Fatal(err)
	}
	if result.Playlist == nil || !result.Playlist.Complete || len(result.Playlist.Entries) < 400 {
		t.Fatalf("expected a complete large playlist, got %q", result.Kind)
	}
	available := 0
	for _, entry := range result.Playlist.Entries {
		if entry.Available {
			available++
		}
	}
	if available < 400 {
		t.Fatalf("too few entries eligible for the queue: %d", available)
	}
	t.Logf("playlist %q: %d positions, %d eligible for the queue, took %s", result.Playlist.Title, len(result.Playlist.Entries), available, time.Since(start))
}
