// Package exporter prepares GTA Self Radio compatible copies and copies them
// into a user-selected folder. It never touches game binaries, configs or saves,
// and it never overwrites files it does not own.
package exporter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"soundcrate/internal/library"
	"soundcrate/internal/model"
	"soundcrate/internal/platform"
	"soundcrate/internal/storage"
)

// Exporter performs safe exports.
type Exporter struct {
	Store     *storage.Store
	FFmpeg    string
	Documents string
}

// DetectProfiles lists plausible Self Radio folders using the real Documents
// known folder (which may be redirected to OneDrive).
func (x *Exporter) DetectProfiles() ([]model.GTAProfile, error) {
	docs := x.Documents
	if docs == "" {
		var err error
		docs, err = platform.DocumentsDir()
		if err != nil {
			return nil, err
		}
	}
	rockstar := filepath.Join(docs, "Rockstar Games")
	profiles := []model.GTAProfile{
		{
			ID:        "legacy",
			Label:     "GTA V (Legacy)",
			Path:      filepath.Join(rockstar, "GTA V", "User Music"),
			Documents: docs,
			Note:      "Классическая версия GTA V для PC.",
		},
		{
			ID:        "enhanced",
			Label:     "GTA V Enhanced",
			Path:      filepath.Join(rockstar, "GTA V Enhanced", "User Music"),
			Documents: docs,
			Note:      "Ориентир для Enhanced. Путь не подтверждён, пока папка не найдена на этом компьютере.",
		},
	}
	seen := map[string]bool{}
	for i := range profiles {
		profiles[i].Exists = dirExists(profiles[i].Path)
		profiles[i].Writable = writable(profiles[i].Path)
		profiles[i].Verified = profiles[i].Exists
		if profiles[i].Verified {
			profiles[i].Note = "Папка найдена на этом компьютере."
		}
		seen[strings.ToLower(profiles[i].Path)] = true
	}
	// Also accept other GTA folders under Documents/Rockstar Games, for example
	// localized or future profile names. They are shown as unverified.
	if entries, err := os.ReadDir(rockstar); err == nil {
		for _, e := range entries {
			if !e.IsDir() || !strings.Contains(strings.ToLower(e.Name()), "gta") {
				continue
			}
			userMusic := filepath.Join(rockstar, e.Name(), "User Music")
			if seen[strings.ToLower(userMusic)] {
				continue
			}
			profiles = append(profiles, model.GTAProfile{
				ID:        "found-" + platform.ShortID(e.Name()),
				Label:     e.Name(),
				Path:      userMusic,
				Documents: docs,
				Exists:    dirExists(userMusic),
				Writable:  writable(userMusic),
				Verified:  dirExists(userMusic),
				Note:      "Найдена папка Rockstar Games с именем, содержащим GTA.",
			})
		}
	}
	sort.SliceStable(profiles, func(i, j int) bool {
		if profiles[i].Verified != profiles[j].Verified {
			return profiles[i].Verified
		}
		return profiles[i].Label < profiles[j].Label
	})
	return profiles, nil
}

// Export copies compatible MP3 files into targetDir and records ownership.
func (x *Exporter) Export(ctx context.Context, libraryIDs []string, targetDir, profile string, createDir bool, onProgress func(done, total int, title string)) (model.ExportResult, error) {
	result := model.ExportResult{Dir: targetDir}
	if strings.TrimSpace(profile) == "" {
		profile = "custom"
	}
	if strings.TrimSpace(targetDir) == "" {
		return result, errors.New("папка экспорта не выбрана")
	}
	if err := ValidateTarget(targetDir); err != nil {
		return result, err
	}
	if err := platform.EnsureWritableDir(targetDir, createDir); err != nil {
		return result, err
	}
	items, err := x.loadItems(ctx, libraryIDs)
	if err != nil {
		return result, err
	}
	if len(items) == 0 {
		return result, errors.New("не выбрано ни одного трека")
	}
	manifest := x.readManifest(targetDir)
	for i, item := range items {
		if onProgress != nil {
			onProgress(i, len(items), item.Title)
		}
		if err := ctx.Err(); err != nil {
			return result, err
		}
		record, err := x.Store.GetExport(ctx, item.ID, profile)
		if err != nil {
			result.Failed++
			result.Messages = append(result.Messages, item.Title+": не удалось прочитать manifest")
			continue
		}
		if record != nil {
			existing := filepath.Join(record.TargetDir, record.FileName)
			if !platform.PathWithin(targetDir, existing) {
				result.Conflicts++
				result.Messages = append(result.Messages, item.Title+": прошлый экспорт указывает за пределы выбранной папки — файл не тронут")
				continue
			}
			if platform.IsReparsePoint(existing) {
				result.Conflicts++
				result.Messages = append(result.Messages, item.Title+": обнаружена ссылка — файл оставлен")
				continue
			}
			if info, statErr := os.Stat(existing); statErr == nil && !info.IsDir() {
				if info.Size() == record.SizeBytes && fileHashMatches(existing, record.SHA256) {
					result.Skipped++
					continue
				}
				result.Conflicts++
				result.Messages = append(result.Messages, item.Title+": файл в GTA был изменён — оставлен без изменений")
				continue
			}
		}
		exported, err := x.exportOne(ctx, item, targetDir, profile, record)
		if err != nil {
			result.Failed++
			result.Messages = append(result.Messages, item.Title+": "+err.Error())
			continue
		}
		result.Exported++
		manifest.upsert(exported)
	}
	if err := x.writeManifest(targetDir, manifest); err != nil {
		result.Messages = append(result.Messages, "Не удалось обновить manifest: "+err.Error())
	}
	if onProgress != nil {
		onProgress(len(items), len(items), "")
	}
	return result, nil
}

type exportOneResult struct {
	LibraryID  string
	TrackID    string
	Title      string
	Artist     string
	FileName   string
	SHA256     string
	SizeBytes  int64
	ExportedAt string
}

func (x *Exporter) exportOne(ctx context.Context, item model.LibraryItem, targetDir, profile string, previous *storage.ExportRecord) (exportOneResult, error) {
	info, err := os.Stat(item.Path)
	if err != nil || info.IsDir() {
		return exportOneResult{}, errors.New("исходный файл не найден")
	}
	if platform.IsReparsePoint(item.Path) {
		return exportOneResult{}, errors.New("исходный файл является ссылкой — экспорт отменён")
	}
	temp, err := library.TempFileIn(targetDir, ".soundcrate-export-*.partial")
	if err != nil {
		return exportOneResult{}, fmt.Errorf("нет прав на запись в папку экспорта: %w", err)
	}
	tempPath := temp.Name()
	defer temp.Close()
	defer os.Remove(tempPath)

	ext := strings.ToLower(filepath.Ext(item.Path))
	alreadyMP3 := ext == ".mp3"
	if alreadyMP3 {
		in, err := os.Open(item.Path)
		if err != nil {
			return exportOneResult{}, err
		}
		defer in.Close()
		if _, err := io.Copy(temp, in); err != nil {
			return exportOneResult{}, fmt.Errorf("не удалось скопировать файл: %w", err)
		}
		if err := temp.Sync(); err != nil {
			return exportOneResult{}, err
		}
	}
	if err := temp.Close(); err != nil {
		return exportOneResult{}, err
	}
	if !alreadyMP3 {
		if x.FFmpeg == "" {
			return exportOneResult{}, errors.New("FFmpeg не найден: конвертация в MP3 невозможна")
		}
		if err := x.convertToMP3(ctx, item, tempPath); err != nil {
			return exportOneResult{}, err
		}
	}
	sha, size, err := library.HashFile(tempPath)
	if err != nil {
		return exportOneResult{}, err
	}
	name := platform.BuildFileName(item.Artist, item.Title, platform.ShortID(item.TrackID), ".mp3", 110)
	if previous != nil && previous.FileName != "" {
		candidate := filepath.Join(targetDir, previous.FileName)
		if _, statErr := os.Lstat(candidate); errors.Is(statErr, os.ErrNotExist) {
			name = previous.FileName
		}
	}
	finalPath, err := platform.UniquePath(targetDir, name)
	if err != nil {
		return exportOneResult{}, err
	}
	if err := platform.PublishNewFile(tempPath, finalPath); err != nil {
		// Different volume is impossible here because temp lives in targetDir,
		// but antivirus locks can still cause a transient failure.
		return exportOneResult{}, fmt.Errorf("не удалось опубликовать файл: %w", err)
	}

	now := model.Now()
	record := storage.ExportRecord{
		ID:         "exp_" + platform.ShortID(item.ID+profile),
		LibraryID:  item.ID,
		TrackID:    item.TrackID,
		Profile:    profile,
		TargetDir:  targetDir,
		FileName:   filepath.Base(finalPath),
		SHA256:     sha,
		SizeBytes:  size,
		ExportedAt: now,
	}
	if err := x.Store.UpsertExport(ctx, record); err != nil {
		return exportOneResult{}, fmt.Errorf("файл записан, но manifest не обновлён: %w", err)
	}
	if err := x.Store.MarkGTAExported(ctx, item.ID); err != nil {
		// The export itself succeeded; a failed timestamp update must not
		// remove or hide the file.
		return exportOneResult{
			LibraryID: item.ID, TrackID: item.TrackID, Title: item.Title,
			Artist: item.Artist, FileName: record.FileName, SHA256: sha,
			SizeBytes: size, ExportedAt: now,
		}, nil
	}
	return exportOneResult{
		LibraryID:  item.ID,
		TrackID:    item.TrackID,
		Title:      item.Title,
		Artist:     item.Artist,
		FileName:   record.FileName,
		SHA256:     sha,
		SizeBytes:  size,
		ExportedAt: now,
	}, nil
}

func (x *Exporter) convertToMP3(ctx context.Context, item model.LibraryItem, dest string) error {
	bitrate := 192
	if item.Bitrate > 0 {
		sourceKbps := int(item.Bitrate / 1000)
		if sourceKbps > 0 && sourceKbps < bitrate {
			bitrate = sourceKbps
		}
		if bitrate < 96 {
			bitrate = 96
		}
	}
	args := []string{
		"-hide_banner", "-nostdin", "-y",
		"-i", item.Path,
		"-vn",
		"-map_metadata", "0",
		"-c:a", "libmp3lame",
		"-b:a", strconv.Itoa(bitrate) + "k",
		"-id3v2_version", "3", "-f", "mp3",
		dest,
	}
	cmd := exec.CommandContext(ctx, x.FFmpeg, args...)
	platform.HideWindow(cmd)
	var stderr limitedBuffer
	stderr.limit = 16 << 10
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("FFmpeg не смог подготовить MP3: %s", firstLine(stderr.String()))
	}
	return nil
}

// Remove deletes only files this app exported and whose content is unchanged.
func (x *Exporter) Remove(ctx context.Context, libraryIDs []string, profile string) (removed, conflicts, failed int, messages []string, err error) {
	if strings.TrimSpace(profile) == "" {
		profile = "custom"
	}
	affected := map[string]bool{}
	for _, id := range libraryIDs {
		record, getErr := x.Store.GetExport(ctx, id, profile)
		if getErr != nil {
			failed++
			messages = append(messages, "Не удалось прочитать manifest")
			continue
		}
		if record == nil {
			continue
		}
		affected[record.TargetDir] = true
		target := filepath.Join(record.TargetDir, record.FileName)
		if ValidateTarget(record.TargetDir) != nil || !platform.PathWithin(record.TargetDir, target) || platform.IsReparsePoint(target) {
			conflicts++
			messages = append(messages, record.FileName+": путь небезопасен — файл оставлен")
			continue
		}
		info, statErr := os.Stat(target)
		if errors.Is(statErr, os.ErrNotExist) {
			_ = x.Store.DeleteExport(ctx, id, profile)
			removed++
			continue
		}
		if statErr != nil {
			failed++
			messages = append(messages, record.FileName+": "+statErr.Error())
			continue
		}
		if info.Size() != record.SizeBytes || !fileHashMatches(target, record.SHA256) {
			conflicts++
			messages = append(messages, record.FileName+": файл изменён пользователем — оставлен")
			continue
		}
		if removeErr := os.Remove(target); removeErr != nil {
			failed++
			messages = append(messages, record.FileName+": "+removeErr.Error())
			continue
		}
		_ = x.Store.DeleteExport(ctx, id, profile)
		removed++
	}
	if err := x.rebuildManifests(ctx, affected); err != nil {
		messages = append(messages, "Manifest не обновлён: "+err.Error())
	}
	return removed, conflicts, failed, messages, nil
}

func (x *Exporter) loadItems(ctx context.Context, ids []string) ([]model.LibraryItem, error) {
	items := make([]model.LibraryItem, 0, len(ids))
	for _, id := range ids {
		item, err := x.Store.GetLibraryItem(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("трек не найден в библиотеке: %s", id)
		}
		items = append(items, item)
	}
	return items, nil
}

func (x *Exporter) rebuildManifests(ctx context.Context, dirs map[string]bool) error {
	records, err := x.Store.ListExports(ctx)
	if err != nil {
		return err
	}
	byDir := map[string]*manifestFile{}
	for dir := range dirs {
		byDir[dir] = &manifestFile{App: "SoundCrate", Version: 1}
	}
	for _, r := range records {
		m := byDir[r.TargetDir]
		if m == nil {
			m = &manifestFile{App: "SoundCrate", Version: 1}
			byDir[r.TargetDir] = m
		}
		item, _ := x.Store.GetLibraryItem(ctx, r.LibraryID)
		m.upsert(exportOneResult{
			LibraryID: r.LibraryID, TrackID: r.TrackID, Title: item.Title,
			Artist: item.Artist, FileName: r.FileName, SHA256: r.SHA256,
			SizeBytes: r.SizeBytes, ExportedAt: r.ExportedAt,
		})
	}
	for dir, m := range byDir {
		if err := x.writeManifest(dir, m); err != nil {
			return err
		}
	}
	return nil
}

type manifestFile struct {
	App       string          `json:"app"`
	Version   int             `json:"version"`
	UpdatedAt string          `json:"updatedAt"`
	Entries   []manifestEntry `json:"entries"`
}

type manifestEntry struct {
	LibraryID  string `json:"libraryId"`
	TrackID    string `json:"trackId"`
	Title      string `json:"title"`
	Artist     string `json:"artist"`
	File       string `json:"file"`
	SHA256     string `json:"sha256"`
	SizeBytes  int64  `json:"sizeBytes"`
	ExportedAt string `json:"exportedAt"`
}

func (m *manifestFile) upsert(r exportOneResult) {
	for i := range m.Entries {
		if m.Entries[i].LibraryID == r.LibraryID {
			m.Entries[i] = entryFrom(r)
			return
		}
	}
	m.Entries = append(m.Entries, entryFrom(r))
}

func entryFrom(r exportOneResult) manifestEntry {
	return manifestEntry{
		LibraryID: r.LibraryID, TrackID: r.TrackID, Title: r.Title, Artist: r.Artist,
		File: r.FileName, SHA256: r.SHA256, SizeBytes: r.SizeBytes, ExportedAt: r.ExportedAt,
	}
}

func (x *Exporter) manifestPath(dir string) string {
	return filepath.Join(filepath.Dir(x.Store.Path()), "gta", platform.ShortID(strings.ToLower(filepath.Clean(dir)))+".json")
}

func (x *Exporter) readManifest(dir string) *manifestFile {
	m := &manifestFile{App: "SoundCrate", Version: 1}
	body, err := os.ReadFile(x.manifestPath(dir))
	if err != nil {
		return m
	}
	if err := json.Unmarshal(body, m); err != nil || m.App != "SoundCrate" {
		return &manifestFile{App: "SoundCrate", Version: 1}
	}
	return m
}

func (x *Exporter) writeManifest(dir string, m *manifestFile) error {
	m.App = "SoundCrate"
	m.Version = 1
	m.UpdatedAt = model.Now()
	if m.Entries == nil {
		m.Entries = []manifestEntry{}
	}
	sort.Slice(m.Entries, func(i, j int) bool { return m.Entries[i].File < m.Entries[j].File })
	body, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	manifestDir := filepath.Dir(x.manifestPath(dir))
	if err := os.MkdirAll(manifestDir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(manifestDir, "manifest-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := tmp.Write(body); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpPath, x.manifestPath(dir))
}

func fileHashMatches(path, expected string) bool {
	if expected == "" {
		return false
	}
	sha, _, err := library.HashFile(path)
	return err == nil && strings.EqualFold(sha, expected)
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// ValidateTarget restricts exports and removals to an actual User Music path.
func ValidateTarget(path string) error {
	path = filepath.Clean(path)
	if !filepath.IsAbs(path) || !strings.EqualFold(filepath.Base(path), "User Music") {
		return errors.New("выберите папку User Music для Self Radio")
	}
	for current := path; ; current = filepath.Dir(current) {
		if platform.IsReparsePoint(current) {
			return errors.New("папка Self Radio проходит через ссылку или точку перенаправления")
		}
		if filepath.Dir(current) == current {
			break
		}
	}
	return nil
}

func writable(path string) bool {
	return dirExists(path) && ValidateTarget(path) == nil
}

func firstLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			if len(line) > 240 {
				return line[:240]
			}
			return line
		}
	}
	return "неизвестная ошибка FFmpeg"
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

func (l *limitedBuffer) String() string { return strings.TrimSpace(string(l.buf)) }
