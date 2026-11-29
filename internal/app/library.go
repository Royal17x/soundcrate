package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"soundcrate/internal/exporter"
	"soundcrate/internal/library"
	"soundcrate/internal/model"
	"soundcrate/internal/platform"
	"soundcrate/internal/tools"
)

// ImportFiles copies local audio into the library folder, probes tags and adds
// library rows. Original files are never moved or modified.
func (s *Service) ImportFiles(paths []string) (model.EnqueueResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Minute)
	defer cancel()
	settings, err := s.store.LoadSettings(ctx)
	if err != nil {
		return model.EnqueueResult{}, err
	}
	if settings.DownloadDir == "" {
		return model.EnqueueResult{}, errors.New("сначала выберите папку для загрузок в настройках")
	}
	destDir := filepath.Join(settings.DownloadDir, "Импорт")
	if err := platform.EnsureWritableDir(destDir, true); err != nil {
		return model.EnqueueResult{}, err
	}
	files, err := expandAudioPaths(paths, 3)
	if err != nil {
		return model.EnqueueResult{}, err
	}
	if len(files) == 0 {
		return model.EnqueueResult{}, errors.New("в выборе нет поддерживаемых аудиофайлов")
	}
	ffprobe, _, _ := s.tools.Resolve(tools.FFprobe, settings.FFprobePath)
	prober := library.Prober{FFprobe: ffprobe}
	limit := int64(settings.MaxFileMB) << 20
	result := model.EnqueueResult{}
	for _, src := range files {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		info, statErr := os.Stat(src)
		if statErr != nil || info.IsDir() {
			result.Skipped++
			result.Duplicates = append(result.Duplicates, filepath.Base(src)+": файл недоступен")
			continue
		}
		if platform.IsReparsePoint(src) {
			result.Skipped++
			result.Duplicates = append(result.Duplicates, filepath.Base(src)+": символические ссылки не импортируются")
			continue
		}
		if info.Size() == 0 || info.Size() > limit {
			result.Skipped++
			result.Duplicates = append(result.Duplicates, filepath.Base(src)+": размер вне допустимого диапазона")
			continue
		}
		temp, err := library.TempFileIn(destDir, ".soundcrate-import-*.tmp")
		if err != nil {
			result.Skipped++
			result.Duplicates = append(result.Duplicates, filepath.Base(src)+": нет прав на запись")
			continue
		}
		tempPath := temp.Name()
		_ = temp.Close()
		if err := library.CopyFile(src, tempPath); err != nil {
			_ = os.Remove(tempPath)
			result.Skipped++
			result.Duplicates = append(result.Duplicates, filepath.Base(src)+": "+err.Error())
			continue
		}
		sha, size, err := library.HashFile(tempPath)
		if err != nil {
			_ = os.Remove(tempPath)
			result.Skipped++
			result.Duplicates = append(result.Duplicates, filepath.Base(src)+": не удалось проверить файл")
			continue
		}
		existing, err := s.store.LibraryBySHA(ctx, sha)
		if err != nil {
			_ = os.Remove(tempPath)
			result.Skipped++
			continue
		}
		if existing != nil {
			_ = os.Remove(tempPath)
			result.Skipped++
			result.Duplicates = append(result.Duplicates, filepath.Base(src)+": уже есть в библиотеке")
			continue
		}
		media, probeErr := prober.Probe(ctx, tempPath)
		if probeErr != nil {
			s.log.Warn("import probe failed", "file", src, "error", probeErr)
		}
		title := tagValue(media.Tags, "title")
		artist := tagValue(media.Tags, "artist", "album_artist")
		album := tagValue(media.Tags, "album")
		if title == "" {
			title = strings.TrimSuffix(filepath.Base(src), filepath.Ext(src))
		}
		if artist == "" {
			artist = "Неизвестный исполнитель"
		}
		ext := strings.ToLower(filepath.Ext(src))
		if ext == "" {
			ext = ".bin"
		}
		name := platform.BuildFileName(artist, title, sha[:8], ext, 110)
		finalPath, err := library.Publish(tempPath, destDir, name)
		if err != nil {
			_ = os.Remove(tempPath)
			result.Skipped++
			result.Duplicates = append(result.Duplicates, filepath.Base(src)+": "+err.Error())
			continue
		}
		item := model.LibraryItem{
			ID:         "lib_" + sha[:16],
			TrackID:    model.ProviderLocal + ":" + sha[:16],
			Title:      title,
			Artist:     artist,
			Album:      album,
			Provider:   model.ProviderLocal,
			SourceURL:  "",
			Path:       finalPath,
			Format:     strings.TrimPrefix(ext, "."),
			Codec:      media.Codec,
			Bitrate:    media.Bitrate,
			DurationMs: media.DurationMs,
			SizeBytes:  size,
			SHA256:     sha,
			SourceKind: model.ProviderLocal,
			AddedAt:    model.Now(),
		}
		if err := s.store.InsertLibraryItem(ctx, item); err != nil {
			_ = os.Remove(finalPath)
			result.Skipped++
			result.Duplicates = append(result.Duplicates, filepath.Base(src)+": не удалось добавить в библиотеку")
			continue
		}
		result.Added++
	}
	switch {
	case result.Added > 0 && result.Skipped > 0:
		result.Message = fmt.Sprintf("Импортировано: %d. Пропущено: %d.", result.Added, result.Skipped)
	case result.Added > 0:
		result.Message = fmt.Sprintf("Импортировано файлов: %d.", result.Added)
	default:
		result.Message = "Новых файлов нет: всё выбранное уже есть в библиотеке."
	}
	return result, nil
}

// GTAState returns the integration status.
func (s *Service) GTAState() (model.GTAState, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	settings, err := s.store.LoadSettings(ctx)
	if err != nil {
		return model.GTAState{}, err
	}
	return s.gtaState(ctx, settings)
}

// SelectGTAProfile switches the target profile to a detected folder.
func (s *Service) SelectGTAProfile(id string) (model.GTAState, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	settings, err := s.store.LoadSettings(ctx)
	if err != nil {
		return model.GTAState{}, err
	}
	profiles, err := (&exporter.Exporter{Store: s.store}).DetectProfiles()
	if err != nil {
		return model.GTAState{}, err
	}
	found := false
	for _, p := range profiles {
		if p.ID == id {
			settings.GTAProfile = p.ID
			settings.GTATargetDir = p.Path
			found = true
			break
		}
	}
	if !found {
		return model.GTAState{}, errors.New("профиль не найден")
	}
	if err := s.store.SaveSettings(ctx, settings); err != nil {
		return model.GTAState{}, err
	}
	return s.gtaState(ctx, settings)
}

// SetGTATarget stores a manually chosen export folder.
func (s *Service) SetGTATarget(path string) (model.GTAState, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	path = strings.TrimSpace(path)
	if err := exporter.ValidateTarget(path); err != nil {
		return model.GTAState{}, err
	}
	if info, err := os.Stat(path); err == nil && !info.IsDir() {
		return model.GTAState{}, errors.New("выбранный путь не является папкой")
	}
	settings, err := s.store.LoadSettings(ctx)
	if err != nil {
		return model.GTAState{}, err
	}
	settings.GTATargetDir = path
	settings.GTAProfile = "custom"
	if err := s.store.SaveSettings(ctx, settings); err != nil {
		return model.GTAState{}, err
	}
	return s.gtaState(ctx, settings)
}

// ExportToGTA prepares MP3 copies and copies them into the Self Radio folder.
func (s *Service) ExportToGTA(req model.ExportRequest) (model.ExportResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
	defer cancel()
	settings, err := s.store.LoadSettings(ctx)
	if err != nil {
		return model.ExportResult{}, err
	}
	target := strings.TrimSpace(settings.GTATargetDir)
	if target == "" {
		return model.ExportResult{}, errors.New("сначала выберите папку GTA Self Radio в настройках → Интеграции")
	}
	profile := settings.GTAProfile
	if profile == "" {
		profile = "custom"
	}
	ffmpeg, _, _ := s.tools.Resolve(tools.FFmpeg, settings.FFmpegPath)
	exp := &exporter.Exporter{Store: s.store, FFmpeg: ffmpeg}
	result, err := exp.Export(ctx, req.LibraryIDs, target, profile, req.CreateDir, func(done, total int, title string) {
		s.emit("gta:progress", map[string]any{"done": done, "total": total, "title": title})
	})
	if err != nil {
		return result, err
	}
	result.FirstRun = !settings.GTAOnboardingDone && (result.Exported > 0 || result.Skipped > 0)
	if result.Exported > 0 || result.Skipped > 0 {
		settings.GTAOnboardingDone = true
		if saveErr := s.store.SaveSettings(ctx, settings); saveErr != nil {
			s.log.Warn("save onboarding flag", "error", saveErr)
		}
	}
	s.mu.Lock()
	s.lastExport = fmt.Sprintf("Экспортировано: %d, пропущено: %d, конфликтов: %d, ошибок: %d.",
		result.Exported, result.Skipped, result.Conflicts, result.Failed)
	s.mu.Unlock()
	s.emit("gta:done", result)
	return result, nil
}

// RemoveFromGTA deletes only unchanged files exported by SoundCrate.
func (s *Service) RemoveFromGTA(ids []string) (model.ExportResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	settings, err := s.store.LoadSettings(ctx)
	if err != nil {
		return model.ExportResult{}, err
	}
	profile := settings.GTAProfile
	if profile == "" {
		profile = "custom"
	}
	exp := &exporter.Exporter{Store: s.store}
	removed, conflicts, failed, messages, err := exp.Remove(ctx, ids, profile)
	if err != nil {
		return model.ExportResult{}, err
	}
	result := model.ExportResult{
		Exported: removed, Conflicts: conflicts, Failed: failed,
		Dir: settings.GTATargetDir, Messages: messages,
	}
	s.mu.Lock()
	s.lastExport = fmt.Sprintf("Убрано из GTA: %d, конфликтов: %d, ошибок: %d.", removed, conflicts, failed)
	s.mu.Unlock()
	return result, nil
}

func (s *Service) emit(name string, data any) {
	app := s.app()
	if app != nil {
		app.Event.Emit(name, data)
	}
}

func expandAudioPaths(paths []string, maxDepth int) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	var walk func(path string, depth int) error
	walk = func(path string, depth int) error {
		path = strings.TrimSpace(path)
		if path == "" || seen[strings.ToLower(path)] {
			return nil
		}
		seen[strings.ToLower(path)] = true
		info, err := os.Lstat(path)
		if err != nil {
			return nil
		}
		if platform.IsReparsePoint(path) {
			return nil
		}
		if info.IsDir() {
			if depth <= 0 {
				return nil
			}
			entries, err := os.ReadDir(path)
			if err != nil {
				return nil
			}
			for _, e := range entries {
				if strings.HasPrefix(e.Name(), ".") {
					continue
				}
				if err := walk(filepath.Join(path, e.Name()), depth-1); err != nil {
					return err
				}
			}
			return nil
		}
		if platform.IsAudioExt(filepath.Ext(path)) {
			out = append(out, path)
		}
		return nil
	}
	for _, p := range paths {
		_ = walk(p, maxDepth)
	}
	if len(out) > 5000 {
		return nil, errors.New("слишком много файлов в выбранной папке (больше 5000)")
	}
	return out, nil
}

func tagValue(tags map[string]string, keys ...string) string {
	for _, want := range keys {
		for k, v := range tags {
			if strings.EqualFold(k, want) && strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		}
	}
	return ""
}
