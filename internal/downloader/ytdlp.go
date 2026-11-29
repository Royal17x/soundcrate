package downloader

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"soundcrate/internal/platform"
)

// YTDLPError carries the exit status and a bounded stderr tail.
type YTDLPError struct {
	ExitCode int
	Stderr   string
	Err      error
}

func (e *YTDLPError) Error() string {
	if e.Stderr != "" {
		return "yt-dlp: " + e.Stderr
	}
	if e.Err != nil {
		return "yt-dlp: " + e.Err.Error()
	}
	return "yt-dlp завершился с ошибкой"
}

func (e *YTDLPError) Unwrap() error { return e.Err }

type progressPayload struct {
	Status             string  `json:"status"`
	DownloadedBytes    float64 `json:"downloaded_bytes"`
	TotalBytes         float64 `json:"total_bytes"`
	TotalBytesEstimate float64 `json:"total_bytes_estimate"`
	Speed              float64 `json:"speed"`
	ETA                float64 `json:"eta"`
	Filename           string  `json:"filename"`
}

type ytdlpDownloader struct {
	Path      string
	FFmpegDir string
	MaxFileMB int
}

// Download fetches the best available audio into tmpDir and returns the path of
// the finished file. Progress comes from yt-dlp's machine-readable template.
func (y *ytdlpDownloader) Download(
	ctx context.Context,
	rawURL, tmpDir string,
	onProgress func(done, total, speed, eta int64),
	onPostprocess func(),
) (string, error) {
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		return "", err
	}
	args := []string{
		"--ignore-config",
		"--use-extractors", "Soundcloud.*",
		"--no-warnings",
		"--newline",
		"--no-simulate",
		"--no-continue",
		"--no-playlist",
		"--socket-timeout", "25",
		"--retries", "3",
		"--extractor-retries", "2",
		"--progress-template", "download:PROGRESS:%(progress)j",
		"--print", "after_move:SOUNDCRATE_FILE:%(filepath)s",
		"--paths", "home:" + tmpDir,
		"--output", "audio.%(ext)s",
		"--format", "bestaudio/best",
		"--embed-metadata",
	}
	if y.MaxFileMB > 0 {
		args = append(args, "--max-filesize", strconv.Itoa(y.MaxFileMB)+"M")
	}
	if y.FFmpegDir != "" {
		args = append(args, "--ffmpeg-location", y.FFmpegDir)
	}
	args = append(args, "--", rawURL)

	proc, err := platform.StartProcess(ctx, platform.CmdSpec{Path: y.Path, Args: args, Dir: tmpDir})
	if err != nil {
		return "", fmt.Errorf("не удалось запустить yt-dlp: %w", err)
	}
	var stderr tailBuffer
	stderr.limit = 64 << 10
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(&stderr, proc.Stderr())
	}()

	var filePath string
	scanner := bufio.NewScanner(proc.Stdout())
	scanner.Buffer(make([]byte, 64<<10), 1<<20)
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case strings.HasPrefix(line, "PROGRESS:"):
			var p progressPayload
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "PROGRESS:")), &p); err != nil {
				continue
			}
			total := int64(p.TotalBytes)
			if total <= 0 {
				total = int64(p.TotalBytesEstimate)
			}
			if onProgress != nil {
				onProgress(int64(p.DownloadedBytes), total, int64(p.Speed), int64(p.ETA))
			}
			if p.Status == "finished" && onPostprocess != nil {
				onPostprocess()
			}
		case strings.HasPrefix(line, "SOUNDCRATE_FILE:"):
			filePath = strings.TrimSpace(strings.TrimPrefix(line, "SOUNDCRATE_FILE:"))
		}
	}
	scanErr := scanner.Err()
	if scanErr != nil {
		_ = proc.Kill()
	}
	waitErr := proc.Wait()
	wg.Wait()

	if waitErr != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", &YTDLPError{ExitCode: exitCode(waitErr), Stderr: stderr.String(), Err: waitErr}
	}
	if scanErr != nil {
		return "", fmt.Errorf("не удалось прочитать вывод yt-dlp: %w", scanErr)
	}
	if filePath == "" {
		// Fall back to the only audio.* file in the temporary directory.
		matches, _ := filepath.Glob(filepath.Join(tmpDir, "audio.*"))
		if len(matches) == 1 {
			filePath = matches[0]
		}
	}
	if filePath == "" {
		return "", errors.New("yt-dlp не получил готовый файл: проверьте доступность трека и ограничение размера")
	}
	if !filepath.IsAbs(filePath) {
		filePath = filepath.Join(tmpDir, filePath)
	}
	if !platform.PathWithin(tmpDir, filePath) || !platform.IsAudioExt(filepath.Ext(filePath)) || platform.IsReparsePoint(filePath) {
		return "", errors.New("yt-dlp вернул неподходящий путь к аудиофайлу")
	}
	info, err := os.Stat(filePath)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return "", errors.New("yt-dlp не создал аудиофайл")
	}
	if y.MaxFileMB > 0 && info.Size() > int64(y.MaxFileMB)<<20 {
		return "", fmt.Errorf("аудиофайл превышает лимит %d МБ", y.MaxFileMB)
	}
	return filePath, nil
}

func exitCode(err error) int {
	var exitErr interface{ ExitCode() int }
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return -1
}

type tailBuffer struct {
	mu    sync.Mutex
	data  []byte
	limit int
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.data = append(t.data, p...)
	if len(t.data) > t.limit {
		t.data = t.data[len(t.data)-t.limit:]
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(string(t.data))
}

var _ = strconv.Itoa
