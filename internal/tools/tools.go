// Package tools discovers and verifies the external executables SoundCrate
// depends on: yt-dlp, ffmpeg and ffprobe. Nothing here downloads binaries; the
// distribution bundles verified builds and scripts/fetch-tools.ps1 pins them.
package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"soundcrate/internal/model"
	"soundcrate/internal/platform"
)

// Names of the supported tools.
const (
	YTDLP   = "yt-dlp"
	FFmpeg  = "ffmpeg"
	FFprobe = "ffprobe"
)

// Pinned versions shipped with SoundCrate.
const (
	YTDLPVersion    = "2026.11.23"
	FFmpegVersion   = "8.1"
	FFmpegBuild     = "BtbN FFmpeg-Builds win64-lgpl-shared-8.1"
	YTDLPSourceURL  = "https://github.com/yt-dlp/yt-dlp/releases/tag/2026.11.23"
	FFmpegSourceURL = "https://github.com/FFmpeg-Builds/FFmpeg-Builds/releases"
)

// Manager resolves tool paths and probes their versions.
type Manager struct {
	dataDir string
	exeDir  string
}

// New creates a Manager. dataDir is the per-user application data directory;
// exeDir is the directory of the running SoundCrate executable.
func New(dataDir, exeDir string) *Manager {
	return &Manager{dataDir: dataDir, exeDir: exeDir}
}

// Resolve returns the executable path for name. Priority:
//  1. explicit override from settings (must exist),
//  2. bundled <exe dir>/tools,
//  3. per-user <data dir>/tools (portable installs),
//  4. PATH.
func (m *Manager) Resolve(name, override string) (path, source string, err error) {
	fileName := name
	if runtime.GOOS == "windows" && !strings.HasSuffix(strings.ToLower(fileName), ".exe") {
		fileName += ".exe"
	}
	if strings.TrimSpace(override) != "" {
		p := strings.TrimSpace(override)
		info, statErr := os.Stat(p)
		if statErr != nil || info.IsDir() {
			return "", "", fmt.Errorf("указанный путь к %s недоступен: %s", name, p)
		}
		return p, "настройки", nil
	}
	candidates := []struct {
		dir    string
		source string
	}{
		{filepath.Join(m.exeDir, "tools"), "в комплекте"},
		{filepath.Join(m.dataDir, "tools"), "локальные инструменты"},
	}
	for _, c := range candidates {
		p := filepath.Join(c.dir, fileName)
		if info, statErr := os.Stat(p); statErr == nil && !info.IsDir() {
			return p, c.source, nil
		}
	}
	if p, lookErr := exec.LookPath(fileName); lookErr == nil {
		return p, "PATH", nil
	}
	return "", "", fmt.Errorf("%s не найден. Переустановите SoundCrate или укажите путь в настройках", name)
}

// Probe runs a short version command and returns the first meaningful line.
func (m *Manager) Probe(ctx context.Context, name, path string) (string, error) {
	args := []string{"-version"}
	if name == YTDLP {
		args = []string{"--version"}
	}
	runCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, path, args...)
	platform.HideWindow(cmd)
	var out bytes.Buffer
	cmd.Stdout = &limitedWriter{w: &out, limit: 8 << 10}
	cmd.Stderr = &limitedWriter{w: &out, limit: 8 << 10}
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("проверка версии не удалась: %w", err)
	}
	line := firstLine(out.String())
	if line == "" {
		return "", errors.New("инструмент не сообщил версию")
	}
	if name == FFmpeg || name == FFprobe {
		// "ffmpeg version 8.1 ..." -> "8.1 ..."
		fields := strings.Fields(line)
		for i, f := range fields {
			if f == "version" && i+1 < len(fields) {
				line = strings.Join(fields[i+1:], " ")
				break
			}
		}
	}
	if len(line) > 160 {
		line = line[:160]
	}
	return line, nil
}

// Info resolves and probes every tool, producing the diagnostics payload.
func (m *Manager) Info(ctx context.Context, settings model.Settings) []model.ToolInfo {
	defs := []struct {
		name, label, override, license string
		required                       bool
	}{
		{YTDLP, "yt-dlp", settings.YTDLPPath, "https://github.com/yt-dlp/yt-dlp/blob/master/LICENSE", true},
		{FFmpeg, "FFmpeg", settings.FFmpegPath, "https://ffmpeg.org/legal.html", true},
		{FFprobe, "ffprobe", settings.FFprobePath, "https://ffmpeg.org/legal.html", true},
	}
	out := make([]model.ToolInfo, 0, len(defs))
	for _, d := range defs {
		info := model.ToolInfo{
			Name:       d.name,
			Label:      d.label,
			Required:   d.required,
			LicenseURL: d.license,
			FixHint:    "Скачайте проверенную сборку через scripts/fetch-tools.ps1 или укажите путь к файлу в настройках.",
		}
		path, source, err := m.Resolve(d.name, d.override)
		if err != nil {
			info.Error = err.Error()
			out = append(out, info)
			continue
		}
		info.Path = path
		info.Source = source
		info.Bundled = source == "в комплекте"
		version, probeErr := m.Probe(ctx, d.name, path)
		if probeErr != nil {
			info.Error = probeErr.Error()
			out = append(out, info)
			continue
		}
		info.Version = version
		info.OK = true
		out = append(out, info)
	}
	return out
}

// Ready reports whether all required tools resolved and responded.
func Ready(list []model.ToolInfo) bool {
	for _, t := range list {
		if t.Required && !t.OK {
			return false
		}
	}
	return true
}

// FFmpegDir returns the directory that should be passed to yt-dlp
// --ffmpeg-location, or an empty string when unknown.
func FFmpegDir(ffmpegPath string) string {
	if ffmpegPath == "" {
		return ""
	}
	return filepath.Dir(ffmpegPath)
}

func firstLine(s string) string {
	for _, line := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			return line
		}
	}
	return ""
}

type limitedWriter struct {
	w     *bytes.Buffer
	limit int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	remaining := l.limit - l.w.Len()
	if remaining <= 0 {
		return len(p), nil
	}
	if len(p) > remaining {
		_, _ = l.w.Write(p[:remaining])
		return len(p), nil
	}
	return l.w.Write(p)
}
