package source

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"soundcrate/internal/model"
	"soundcrate/internal/platform"
)

// SoundCloud reads metadata through yt-dlp. It never downloads audio during
// analysis.
type SoundCloud struct {
	YTDLP     string
	FFmpegDir string
	// Timeout bounds a single metadata request.
	Timeout time.Duration
}

// NewSoundCloud builds an adapter for the given yt-dlp path.
func NewSoundCloud(ytdlp, ffmpegDir string) *SoundCloud {
	return &SoundCloud{YTDLP: ytdlp, FFmpegDir: ffmpegDir, Timeout: 45 * time.Second}
}

type ytdlpInfo struct {
	ID            string       `json:"id"`
	Title         string       `json:"title"`
	Uploader      string       `json:"uploader"`
	UploaderID    string       `json:"uploader_id"`
	Channel       string       `json:"channel"`
	Creator       string       `json:"creator"`
	Artist        string       `json:"artist"`
	Album         string       `json:"album"`
	Duration      float64      `json:"duration"`
	Thumbnail     string       `json:"thumbnail"`
	Thumbnails    []ytdlpThumb `json:"thumbnails"`
	WebpageURL    string       `json:"webpage_url"`
	OriginalURL   string       `json:"original_url"`
	TrackNumber   int          `json:"track_number"`
	PlaylistCount int          `json:"playlist_count"`
	Entries       []ytdlpEntry `json:"entries"`
	Type          string       `json:"_type"`
	ExtractorKey  string       `json:"extractor_key"`
	Availability  string       `json:"availability"`
}

type ytdlpEntry struct {
	ID           string       `json:"id"`
	Title        string       `json:"title"`
	Uploader     string       `json:"uploader"`
	Channel      string       `json:"channel"`
	Duration     float64      `json:"duration"`
	Thumbnail    string       `json:"thumbnail"`
	Thumbnails   []ytdlpThumb `json:"thumbnails"`
	WebpageURL   string       `json:"webpage_url"`
	URL          string       `json:"url"`
	Type         string       `json:"_type"`
	TrackNumber  int          `json:"track_number"`
	Availability string       `json:"availability"`
}

type ytdlpThumb struct {
	URL    string `json:"url"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

// Analyze expands a SoundCloud link into a track or a full playlist.
func (s *SoundCloud) Analyze(ctx context.Context, link Link) (model.Analysis, error) {
	if link.Kind == LinkPlaylist && strings.Contains(link.Canonical, "/sets/") {
		if info, err := fetchPublicPlaylist(ctx, link.Canonical); err == nil {
			return model.Analysis{
				Kind: model.KindPlaylist, URL: link.Canonical, Note: link.Note,
				SourceLabel: "SoundCloud", Playlist: buildPlaylist(&info, link),
			}, nil
		}
	}
	if s.YTDLP == "" {
		return model.Analysis{}, errors.New("yt-dlp не найден: проверьте диагностику инструментов")
	}
	args := []string{
		"--ignore-config",
		"--use-extractors", "Soundcloud.*",
		"--no-warnings",
		"--no-progress",
		"--no-mtime",
		"--socket-timeout", "25",
		"--retries", "2",
		"--extractor-retries", "2",
		"-J",
	}
	if link.Kind == LinkTrack {
		args = append(args, "--no-playlist")
	} else {
		args = append(args, "--flat-playlist")
	}
	if s.FFmpegDir != "" {
		args = append(args, "--ffmpeg-location", s.FFmpegDir)
	}
	args = append(args, "--", link.Canonical)

	timeout := s.Timeout
	if timeout <= 0 {
		timeout = 45 * time.Second
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, s.YTDLP, args...)
	platform.HideWindow(cmd)
	var stdout, stderr limitedBuffer
	stdout.limit = 192 << 20
	stderr.limit = 64 << 10
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		if runCtx.Err() == context.DeadlineExceeded {
			return model.Analysis{}, errors.New("источник не ответил вовремя. Попробуйте ещё раз или откройте ссылку в браузере")
		}
		if ctx.Err() != nil {
			return model.Analysis{}, ctx.Err()
		}
		return model.Analysis{}, errors.New(humanYTDLPError(stderr.String(), err))
	}
	var info ytdlpInfo
	if stdout.buf.Len() == 0 && strings.TrimSpace(stderr.String()) != "" {
		return model.Analysis{}, errors.New(humanYTDLPError(stderr.String(), errors.New("пустой ответ SoundCloud")))
	}
	if err := json.Unmarshal(stdout.Bytes(), &info); err != nil {
		return model.Analysis{}, fmt.Errorf("источник вернул неожиданный ответ. Обновите yt-dlp в настройках (%v)", err)
	}
	if !strings.HasPrefix(strings.ToLower(info.ExtractorKey), "soundcloud") {
		return model.Analysis{}, fmt.Errorf("ссылка обработана не SoundCloud (%s). Проверьте адрес", info.ExtractorKey)
	}

	analysis := model.Analysis{
		URL:         link.Canonical,
		Note:        link.Note,
		SourceLabel: "SoundCloud",
	}
	if link.Kind == LinkPlaylist && (info.Entries != nil || strings.EqualFold(info.Type, "playlist")) {
		analysis.Kind = model.KindPlaylist
		analysis.Playlist = buildPlaylist(&info, link)
		if len(analysis.Playlist.Entries) == 0 {
			return model.Analysis{}, errors.New("в плейлисте не нашлось доступных позиций")
		}
		return analysis, nil
	}
	if link.Kind == LinkPlaylist && len(info.Entries) == 0 && info.ID != "" {
		// A link that looked like a playlist turned out to be a single track.
		analysis.Note = strings.TrimSpace(analysis.Note + " Ссылка ведёт на отдельный трек.")
	}
	analysis.Kind = model.KindTrack
	analysis.Track = buildTrack(&info, link)
	return analysis, nil
}

func buildTrack(info *ytdlpInfo, link Link) *model.Track {
	id := strings.TrimSpace(info.ID)
	if id == "" {
		id = platform.ShortID(link.Canonical)
	}
	canonical := stripQuery(info.WebpageURL)
	if canonical == "" {
		canonical = link.Canonical
	}
	artist := firstNonEmpty(info.Artist, info.Uploader, info.Creator, info.Channel)
	artwork := info.Thumbnail
	if artwork == "" {
		artwork = bestThumb(info.Thumbnails)
	}
	return &model.Track{
		ID:          model.ProviderSoundCloud + ":" + id,
		Provider:    model.ProviderSoundCloud,
		SourceID:    id,
		Canonical:   canonical,
		Title:       strings.TrimSpace(info.Title),
		Artist:      strings.TrimSpace(artist),
		Album:       strings.TrimSpace(info.Album),
		ArtworkURL:  artwork,
		DurationMs:  secondsToMs(info.Duration),
		TrackNumber: info.TrackNumber,
	}
}

func buildPlaylist(info *ytdlpInfo, link Link) *model.Playlist {
	sourceID := strings.TrimSpace(info.ID)
	if sourceID == "" {
		sourceID = platform.ShortID(link.Canonical)
	}
	title := strings.TrimSpace(info.Title)
	p := &model.Playlist{
		ID:         model.ProviderSoundCloud + ":set:" + sourceID,
		Provider:   model.ProviderSoundCloud,
		SourceID:   sourceID,
		Canonical:  link.Canonical,
		Title:      title,
		Author:     strings.TrimSpace(firstNonEmpty(info.Uploader, info.Channel, info.Creator)),
		ArtworkURL: firstNonEmpty(info.Thumbnail, bestThumb(info.Thumbnails)),
		Count:      len(info.Entries),
		Entries:    make([]model.PlaylistEntry, 0, len(info.Entries)),
	}
	unavailable, pending := 0, 0
	for i, e := range info.Entries {
		entry := model.PlaylistEntry{Position: i + 1}
		entry.Track.Provider = model.ProviderSoundCloud
		entry.Track.Album = title
		entry.Track.TrackNumber = i + 1
		entry.Track.Title = strings.TrimSpace(e.Title)
		entry.Track.SourceID = strings.TrimSpace(e.ID)
		entry.Track.Artist = strings.TrimSpace(firstNonEmpty(e.Uploader, e.Channel))
		entry.Track.DurationMs = secondsToMs(e.Duration)
		for _, raw := range []string{e.WebpageURL, e.URL} {
			canonical := stripQuery(raw)
			if IsSoundCloudTrackURL(canonical, entry.Track.SourceID) {
				entry.Track.Canonical = canonical
				break
			}
		}
		if entry.Track.SourceID == "" && entry.Track.Canonical != "" {
			// yt-dlp did not expose the numeric ID, but the canonical URL is
			// stable enough to deduplicate this position.
			entry.Track.SourceID = "url-" + platform.ShortID(entry.Track.Canonical)
		}
		entry.Track.ID = model.ProviderSoundCloud + ":" + entry.Track.SourceID
		entry.Track.ArtworkURL = firstNonEmpty(e.Thumbnail, bestThumb(e.Thumbnails))
		switch {
		case entry.Track.SourceID == "":
			entry.Available = false
			entry.Reason = "Источник не вернул данные об этой позиции"
			entry.Track.ID = ""
		case entry.Track.Canonical == "":
			entry.Reason = "Источник не вернул публичную ссылку на трек"
		case strings.EqualFold(e.Availability, "private"):
			entry.Available = false
			entry.Reason = "Приватная запись"
		case strings.EqualFold(e.Availability, "unavailable"):
			entry.Reason = "Запись ограничена источником"
		case strings.EqualFold(e.Availability, "premium_only"):
			entry.Available = false
			entry.Reason = "Доступно только по подписке источника"
		default:
			entry.Available = true
		}
		if !entry.Available {
			unavailable++
		}
		if entry.Track.Title == "" {
			entry.Track.Title = previewTrackTitle(entry.Track.Canonical, entry.Position)
		}
		if entry.Available && (e.Type == "url" || e.Type == "url_transparent") {
			pending++
		}
		p.Entries = append(p.Entries, entry)
	}
	if info.PlaylistCount > 0 && info.PlaylistCount != len(info.Entries) {
		p.Complete = false
		p.Note = fmt.Sprintf("Источник сообщил о %d позициях, получено %d.", info.PlaylistCount, len(info.Entries))
	} else {
		p.Complete = true
	}
	if pending > 0 {
		p.Note = strings.TrimSpace(p.Note + " SoundCloud уточнит названия и доступность отдельных треков при скачивании.")
	}
	if unavailable > 0 {
		if p.Note != "" {
			p.Note += " "
		}
		p.Note += fmt.Sprintf("Недоступных позиций: %d — они показаны отдельно и не будут скачаны.", unavailable)
	}
	return p
}

func previewTrackTitle(raw string, position int) string {
	if raw != "" && IsSoundCloudHost(hostOf(raw)) {
		slug := raw[strings.LastIndexByte(raw, '/')+1:]
		if title := strings.TrimSpace(strings.ReplaceAll(slug, "-", " ")); title != "" {
			return title
		}
	}
	return fmt.Sprintf("Трек %d", position)
}

func secondsToMs(seconds float64) int64 {
	if seconds <= 0 {
		return 0
	}
	return int64(seconds*1000 + 0.5)
}

func bestThumb(thumbs []ytdlpThumb) string {
	best := ""
	bestArea := -1
	for _, t := range thumbs {
		if t.URL == "" {
			continue
		}
		area := t.Width * t.Height
		if area >= bestArea {
			bestArea = area
			best = t.URL
		}
	}
	return best
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func stripQuery(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if i := strings.IndexByte(raw, '?'); i >= 0 {
		raw = raw[:i]
	}
	if i := strings.IndexByte(raw, '#'); i >= 0 {
		raw = raw[:i]
	}
	return strings.TrimRight(raw, "/")
}

func hostOf(raw string) string {
	rest := raw
	if i := strings.Index(rest, "://"); i >= 0 {
		rest = rest[i+3:]
	}
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		rest = rest[:i]
	}
	if i := strings.IndexByte(rest, '@'); i >= 0 {
		rest = rest[i+1:]
	}
	if i := strings.IndexByte(rest, ':'); i >= 0 {
		rest = rest[:i]
	}
	return rest
}

func humanYTDLPError(stderr string, runErr error) string {
	low := strings.ToLower(stderr)
	switch {
	case strings.Contains(low, "http error 404") || strings.Contains(low, "not found"):
		return "Трек или плейлист не найден (404). Проверьте ссылку"
	case strings.Contains(low, "http error 403") || strings.Contains(low, "forbidden"):
		return "Источник отклонил запрос (403). Возможно, ссылка ограничена"
	case strings.Contains(low, "private") || strings.Contains(low, "not available"):
		return "Запись недоступна: она приватная, удалена или ограничена источником"
	case strings.Contains(low, "sign in") || strings.Contains(low, "login") || strings.Contains(low, "authentication"):
		return "Источник требует вход. SoundCrate не запрашивает пароль SoundCloud"
	case strings.Contains(low, "unsupported url") || strings.Contains(low, "no suitable extractor"):
		return "Ссылка не поддерживается текущей версией yt-dlp"
	case strings.Contains(low, "geo") || strings.Contains(low, "region"):
		return "Запись недоступна в вашем регионе"
	case strings.Contains(low, "timed out") || strings.Contains(low, "timeout"):
		return "Источник не ответил вовремя. Проверьте соединение и повторите"
	case strings.Contains(low, "unable to download webpage") || strings.Contains(low, "connection"):
		return "Не удалось связаться с источником. Проверьте соединение"
	}
	msg := strings.TrimSpace(stderr)
	if msg == "" {
		msg = runErr.Error()
	}
	if len(msg) > 300 {
		msg = msg[:300]
	}
	return "Не удалось получить данные источника: " + msg
}

type limitedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	remaining := l.limit - l.buf.Len()
	if remaining <= 0 {
		return len(p), nil
	}
	if len(p) > remaining {
		_, _ = l.buf.Write(p[:remaining])
		return len(p), nil
	}
	return l.buf.Write(p)
}

func (l *limitedBuffer) Bytes() []byte  { return l.buf.Bytes() }
func (l *limitedBuffer) String() string { return l.buf.String() }
