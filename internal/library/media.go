// Package library owns local audio files: probing, hashing, publishing and
// optional MP3 preparation for GTA Self Radio. It never modifies a user's
// original file in place.
package library

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"soundcrate/internal/platform"
)

// Info describes the audio stream of a file.
type Info struct {
	Format     string
	Codec      string
	Bitrate    int64
	DurationMs int64
	SizeBytes  int64
	Tags       map[string]string
}

// Prober reads audio metadata with ffprobe.
type Prober struct {
	FFprobe string
}

// Probe inspects path. When ffprobe is unavailable it degrades to extension and
// size information instead of failing the whole download.
func (p *Prober) Probe(ctx context.Context, path string) (Info, error) {
	stat, err := os.Stat(path)
	if err != nil {
		return Info{}, err
	}
	info := Info{
		Format:    strings.TrimPrefix(strings.ToLower(filepath.Ext(path)), "."),
		SizeBytes: stat.Size(),
	}
	if p.FFprobe == "" {
		return info, nil
	}
	runCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, p.FFprobe,
		"-v", "error",
		"-print_format", "json",
		"-show_format",
		"-show_streams",
		"-select_streams", "a:0",
		path,
	)
	platform.HideWindow(cmd)
	var out limitedBuffer
	out.limit = 4 << 20
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return info, fmt.Errorf("ffprobe не смог прочитать файл: %w", err)
	}
	var parsed ffprobeOutput
	if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
		return info, fmt.Errorf("ffprobe вернул неожиданный ответ: %w", err)
	}
	if parsed.Format.FormatName != "" {
		info.Format = normalizeFormat(parsed.Format.FormatName)
	}
	if d, err := strconv.ParseFloat(parsed.Format.Duration, 64); err == nil && d > 0 {
		info.DurationMs = int64(d*1000 + 0.5)
	}
	if b, err := strconv.ParseInt(parsed.Format.BitRate, 10, 64); err == nil {
		info.Bitrate = b
	}
	if len(parsed.Streams) > 0 {
		stream := parsed.Streams[0]
		if stream.CodecName != "" {
			info.Codec = stream.CodecName
		}
		if info.Bitrate == 0 {
			if b, err := strconv.ParseInt(stream.BitRate, 10, 64); err == nil {
				info.Bitrate = b
			}
		}
	}
	info.Tags = parsed.Format.Tags
	return info, nil
}

func normalizeFormat(name string) string {
	switch strings.ToLower(name) {
	case "mp3":
		return "mp3"
	case "mov,mp4,m4a,3gp,3g2,mj2", "mp4":
		return "m4a"
	case "flac":
		return "flac"
	case "ogg":
		return "ogg"
	case "wav":
		return "wav"
	case "matroska,webm":
		return "webm"
	default:
		return strings.ToLower(name)
	}
}

type ffprobeOutput struct {
	Streams []struct {
		CodecName  string `json:"codec_name"`
		CodecType  string `json:"codec_type"`
		BitRate    string `json:"bit_rate"`
		SampleRate string `json:"sample_rate"`
	} `json:"streams"`
	Format struct {
		FormatName string            `json:"format_name"`
		Duration   string            `json:"duration"`
		BitRate    string            `json:"bit_rate"`
		Size       string            `json:"size"`
		Tags       map[string]string `json:"tags"`
	} `json:"format"`
}

// HashFile returns the SHA-256 hex digest and size of path.
func HashFile(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// Publish moves a fully written temporary file into destDir under a
// collision-free name. It tries an atomic rename and falls back to a verified
// copy across volumes. The destination is never overwritten.
func Publish(tempPath, destDir, name string) (string, error) {
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return "", fmt.Errorf("не удалось создать папку назначения: %w", err)
	}
	finalPath, err := platform.UniquePath(destDir, name)
	if err != nil {
		return "", err
	}
	if err := platform.PublishNewFile(tempPath, finalPath); err == nil {
		return finalPath, nil
	}
	staging, err := os.CreateTemp(destDir, ".soundcrate-download-*.partial")
	if err != nil {
		return "", err
	}
	defer os.Remove(staging.Name())
	defer staging.Close()
	input, err := os.Open(tempPath)
	if err != nil {
		return "", err
	}
	defer input.Close()
	if _, err := io.Copy(staging, input); err != nil {
		return "", err
	}
	if err := staging.Sync(); err != nil {
		return "", err
	}
	if err := staging.Close(); err != nil {
		return "", err
	}
	if err := platform.PublishNewFile(staging.Name(), finalPath); err != nil {
		return "", fmt.Errorf("не удалось сохранить файл: %w", err)
	}
	return finalPath, nil
}

// CopyFile copies src to dst, creating dst exclusively and syncing it.
func CopyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			_ = out.Close()
			_ = os.Remove(dst)
		}
	}()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	if err := out.Sync(); err != nil {
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	ok = true
	return nil
}

// TempFileIn creates an exclusive temporary file inside dir. It is used so the
// final rename stays on the same volume as the destination.
func TempFileIn(dir, pattern string) (*os.File, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	return os.CreateTemp(dir, pattern)
}

type limitedBuffer struct {
	buf   []byte
	limit int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	remaining := l.limit - len(l.buf)
	if remaining <= 0 {
		return len(p), nil
	}
	if len(p) > remaining {
		l.buf = append(l.buf, p[:remaining]...)
		return len(p), nil
	}
	l.buf = append(l.buf, p...)
	return len(p), nil
}

func (l *limitedBuffer) Bytes() []byte { return l.buf }
