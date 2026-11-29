package source

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"soundcrate/internal/platform"
)

type publicPlaylistData struct {
	ID         json.Number       `json:"id"`
	Kind       string            `json:"kind"`
	Title      string            `json:"title"`
	URL        string            `json:"permalink_url"`
	Artwork    string            `json:"artwork_url"`
	Public     bool              `json:"public"`
	Sharing    string            `json:"sharing"`
	TrackCount int               `json:"track_count"`
	User       publicProfile     `json:"user"`
	Tracks     []publicTrackData `json:"tracks"`
}

type publicProfile struct {
	Name string `json:"username"`
}

type publicTrackData struct {
	ID       json.Number   `json:"id"`
	URL      string        `json:"permalink_url"`
	Title    string        `json:"title"`
	Policy   string        `json:"policy"`
	Sharing  string        `json:"sharing"`
	Artwork  string        `json:"artwork_url"`
	Duration int64         `json:"duration"`
	User     publicProfile `json:"user"`
}

func fetchPublicPlaylist(ctx context.Context, canonical string) (ytdlpInfo, error) {
	client := platform.NewSafeHTTPClient(8*time.Second, false)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, canonical, nil)
	if err != nil {
		return ytdlpInfo{}, err
	}
	req.Header.Set("Accept", "text/html")
	resp, err := client.Do(req)
	if err != nil {
		return ytdlpInfo{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !IsSoundCloudHost(resp.Request.URL.Hostname()) {
		return ytdlpInfo{}, errors.New("публичная страница плейлиста недоступна")
	}
	const maxPageBytes = 12 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxPageBytes+1))
	if err != nil {
		return ytdlpInfo{}, err
	}
	if len(body) > maxPageBytes {
		return ytdlpInfo{}, errors.New("страница плейлиста слишком большая")
	}
	return parsePublicPlaylist(body, canonical)
}

func parsePublicPlaylist(body []byte, canonical string) (ytdlpInfo, error) {
	_, raw, ok := bytes.Cut(body, []byte("window.__sc_hydration"))
	if !ok {
		return ytdlpInfo{}, errors.New("на публичной странице нет данных плейлиста")
	}
	raw, ok = bytes.CutPrefix(bytes.TrimSpace(raw), []byte("="))
	if !ok {
		return ytdlpInfo{}, errors.New("формат публичной страницы SoundCloud изменился")
	}
	var sections []struct {
		Kind string          `json:"hydratable"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.NewDecoder(bytes.NewReader(raw)).Decode(&sections); err != nil {
		return ytdlpInfo{}, err
	}
	for _, section := range sections {
		if section.Kind != "playlist" {
			continue
		}
		var set publicPlaylistData
		if err := json.Unmarshal(section.Data, &set); err != nil {
			return ytdlpInfo{}, err
		}
		if set.Kind != "playlist" || !set.Public || set.Sharing != "public" || !strings.EqualFold(stripQuery(set.URL), canonical) || len(set.Tracks) == 0 {
			return ytdlpInfo{}, errors.New("публичный плейлист не найден")
		}
		return previewPublicPlaylist(set), nil
	}
	return ytdlpInfo{}, errors.New("на публичной странице нет данных плейлиста")
}

func previewPublicPlaylist(set publicPlaylistData) ytdlpInfo {
	info := ytdlpInfo{
		ID: set.ID.String(), Title: set.Title, Uploader: set.User.Name, Thumbnail: set.Artwork,
		PlaylistCount: set.TrackCount, Type: "playlist", ExtractorKey: "SoundcloudSet",
		Entries: make([]ytdlpEntry, 0, len(set.Tracks)),
	}
	for _, track := range set.Tracks {
		id := track.ID.String()
		entry := ytdlpEntry{
			ID: id, Title: track.Title, Uploader: track.User.Name, Thumbnail: track.Artwork,
			WebpageURL: track.URL, Type: "url_transparent", Duration: float64(track.Duration) / 1000,
		}
		if id != "" && strings.Trim(id, "0123456789") == "" {
			entry.URL = "https://api-v2.soundcloud.com/tracks/" + id
		}
		switch {
		case track.Sharing == "private":
			entry.Availability = "private"
		case track.Policy == "BLOCK":
			entry.Availability = "unavailable"
		case track.Policy == "SNIP":
			entry.Availability = "premium_only"
		}
		info.Entries = append(info.Entries, entry)
	}
	return info
}
