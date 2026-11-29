package source

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"soundcrate/internal/model"
	"soundcrate/internal/platform"
)

// Direct downloads a public HTTPS audio file without any site-specific
// extractor. The HTTP client must already enforce public addresses and
// redirect limits; NewDirect does that.
type Direct struct {
	Client   *http.Client
	MaxBytes int64
}

// NewDirect creates a direct-download adapter with a safe client.
func NewDirect(maxBytes int64) *Direct {
	if maxBytes <= 0 {
		maxBytes = 1024 << 20
	}
	return &Direct{
		Client:   platform.NewSafeHTTPClient(30*time.Minute, false),
		MaxBytes: maxBytes,
	}
}

// HTTPStatusError reports a non-success HTTP response so callers can decide
// whether the failure is worth retrying.
type HTTPStatusError struct {
	Status     string
	StatusCode int
	RetryAfter string
}

func (e *HTTPStatusError) Error() string {
	if e.Status == "" {
		return fmt.Sprintf("сервер ответил %d", e.StatusCode)
	}
	return "сервер ответил " + e.Status
}

// Analyze verifies that the URL actually serves audio and reads its size.
func (d *Direct) Analyze(ctx context.Context, link Link) (model.Analysis, error) {
	if d.Client == nil {
		d.Client = platform.NewSafeHTTPClient(30*time.Minute, false)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link.Canonical, nil)
	if err != nil {
		return model.Analysis{}, err
	}
	req.Header.Set("User-Agent", "SoundCrate/1.0 (+local desktop app)")
	req.Header.Set("Accept", "audio/*,application/octet-stream;q=0.9,*/*;q=0.1")
	req.Header.Set("Range", "bytes=0-65535")
	resp, err := d.Client.Do(req)
	if err != nil {
		return model.Analysis{}, fmt.Errorf("не удалось получить файл: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		return model.Analysis{}, &HTTPStatusError{Status: resp.Status, StatusCode: resp.StatusCode, RetryAfter: resp.Header.Get("Retry-After")}
	}
	head, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return model.Analysis{}, fmt.Errorf("не удалось прочитать начало файла: %w", err)
	}
	contentType := resp.Header.Get("Content-Type")
	if isHTML(contentType, head) {
		return model.Analysis{}, errors.New("по ссылке находится веб-страница, а не аудиофайл")
	}
	ext, _, ok := SniffAudio(head)
	if !ok {
		return model.Analysis{}, errors.New("ответ не похож на поддерживаемый аудиофайл (MP3, M4A, FLAC, WAV, OGG, OPUS)")
	}
	size := responseSize(resp, len(head))
	if size > d.MaxBytes {
		return model.Analysis{}, fmt.Errorf("файл больше лимита %d МБ, заданного в настройках", d.MaxBytes>>20)
	}
	name := fileNameFromResponse(resp, link.Canonical, ext)
	title := strings.TrimSuffix(name, filepath.Ext(name))
	title = strings.TrimSpace(title)
	if title == "" {
		title = "Аудиофайл"
	}
	track := &model.Track{
		ID:         model.ProviderDirect + ":" + platform.ShortID(link.Canonical),
		Provider:   model.ProviderDirect,
		SourceID:   platform.ShortID(link.Canonical),
		Canonical:  link.Canonical,
		Title:      title,
		DurationMs: 0,
	}
	note := fmt.Sprintf("Прямая ссылка. Формат: %s.", strings.ToUpper(strings.TrimPrefix(ext, ".")))
	if size > 0 {
		note += " Размер: " + humanBytes(size) + "."
	} else {
		note += " Размер неизвестен: сервер не сообщил Content-Length."
	}
	return model.Analysis{
		Kind:        model.KindDirect,
		URL:         link.Canonical,
		Track:       track,
		Note:        note,
		DirectHint:  ext,
		SourceLabel: "Прямая ссылка",
	}, nil
}

// Download streams the file into w. It reports progress and verifies that the
// stream is audio. The caller owns w and must remove partial output on error.
func (d *Direct) Download(ctx context.Context, rawURL string, w io.Writer, progress func(done, total int64)) (int64, error) {
	if d.Client == nil {
		d.Client = platform.NewSafeHTTPClient(30*time.Minute, false)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", "SoundCrate/1.0 (+local desktop app)")
	req.Header.Set("Accept", "audio/*,application/octet-stream;q=0.9,*/*;q=0.1")
	resp, err := d.Client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("не удалось скачать файл: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, &HTTPStatusError{Status: resp.Status, StatusCode: resp.StatusCode, RetryAfter: resp.Header.Get("Retry-After")}
	}
	if isHTML(resp.Header.Get("Content-Type"), nil) {
		return 0, errors.New("по ссылке находится веб-страница, а не аудиофайл")
	}
	total := resp.ContentLength
	if total > d.MaxBytes {
		return 0, fmt.Errorf("файл больше лимита %d МБ", d.MaxBytes>>20)
	}
	sniffer := &sniffWriter{}
	writer := io.MultiWriter(w, sniffer)
	reader := io.LimitReader(resp.Body, d.MaxBytes+1)
	buf := make([]byte, 128<<10)
	var done int64
	last := time.Now()
	for {
		if err := ctx.Err(); err != nil {
			return done, err
		}
		n, readErr := reader.Read(buf)
		if n > 0 {
			if _, err := writer.Write(buf[:n]); err != nil {
				return done, fmt.Errorf("ошибка записи файла: %w", err)
			}
			done += int64(n)
			if done > d.MaxBytes {
				return done, fmt.Errorf("файл превысил лимит %d МБ", d.MaxBytes>>20)
			}
			if progress != nil && time.Since(last) > 250*time.Millisecond {
				progress(done, total)
				last = time.Now()
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return done, fmt.Errorf("соединение прервалось: %w", readErr)
		}
	}
	if progress != nil {
		progress(done, total)
	}
	if total > 0 && done != total {
		return done, fmt.Errorf("получено %d из %d байт: файл неполный", done, total)
	}
	if _, _, ok := SniffAudio(sniffer.head); !ok {
		return done, errors.New("полученный файл не является поддерживаемым аудио")
	}
	return done, nil
}

// SniffAudio identifies an audio container from its first bytes. It returns an
// extension with a leading dot and a human codec name.
func SniffAudio(head []byte) (ext, codec string, ok bool) {
	if len(head) < 4 {
		return "", "", false
	}
	switch {
	case len(head) >= 3 && string(head[:3]) == "ID3":
		return ".mp3", "MP3", true
	case head[0] == 0xFF && head[1]&0xE0 == 0xE0:
		return ".mp3", "MP3", true
	case string(head[:4]) == "fLaC":
		return ".flac", "FLAC", true
	case string(head[:4]) == "OggS":
		return ".ogg", "Ogg", true
	case string(head[:4]) == "RIFF" && len(head) >= 12 && string(head[8:12]) == "WAVE":
		return ".wav", "WAV", true
	case len(head) >= 12 && string(head[4:8]) == "ftyp":
		return ".m4a", "M4A/AAC", true
	case string(head[:4]) == "ADIF":
		return ".aac", "AAC", true
	case len(head) >= 6 && string(head[:6]) == "#!AMR\n":
		return ".amr", "AMR", false
	}
	return "", "", false
}

func isHTML(contentType string, head []byte) bool {
	mt, _, _ := mime.ParseMediaType(contentType)
	if strings.EqualFold(mt, "text/html") || strings.EqualFold(mt, "application/xhtml+xml") {
		return true
	}
	trimmed := strings.TrimSpace(strings.ToLower(string(head)))
	return strings.HasPrefix(trimmed, "<!doctype html") || strings.HasPrefix(trimmed, "<html")
}

func responseSize(resp *http.Response, read int) int64 {
	if cr := resp.Header.Get("Content-Range"); cr != "" {
		if i := strings.LastIndexByte(cr, '/'); i >= 0 {
			if n, err := strconv.ParseInt(strings.TrimSpace(cr[i+1:]), 10, 64); err == nil && n > 0 {
				return n
			}
		}
	}
	if resp.ContentLength > 0 {
		return resp.ContentLength
	}
	return 0
}

func fileNameFromResponse(resp *http.Response, rawURL, ext string) string {
	if cd := resp.Header.Get("Content-Disposition"); cd != "" {
		if _, params, err := mime.ParseMediaType(cd); err == nil {
			if name := strings.TrimSpace(params["filename"]); name != "" {
				name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
				if filepath.Ext(name) == "" {
					name += ext
				}
				return platform.SanitizeName(name)
			}
		}
	}
	if u, err := url.Parse(rawURL); err == nil {
		base := filepath.Base(strings.TrimSuffix(u.Path, "/"))
		if decoded, derr := url.PathUnescape(base); derr == nil {
			base = decoded
		}
		if base != "" && base != "." && base != "/" {
			if filepath.Ext(base) == "" {
				base += ext
			}
			return platform.SanitizeName(base)
		}
	}
	return "audio" + ext
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d Б", n)
	}
	units := []string{"КБ", "МБ", "ГБ", "ТБ"}
	value := float64(n)
	i := -1
	for value >= unit && i < len(units)-1 {
		value /= unit
		i++
	}
	return fmt.Sprintf("%.1f %s", value, units[i])
}

type sniffWriter struct {
	head []byte
}

func (s *sniffWriter) Write(p []byte) (int, error) {
	if len(s.head) < 512 {
		need := 512 - len(s.head)
		if len(p) < need {
			need = len(p)
		}
		s.head = append(s.head, p[:need]...)
	}
	return len(p), nil
}
