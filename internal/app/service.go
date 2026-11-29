// Package app is the Wails-facing service layer. It validates input, calls the
// domain packages and returns plain data structures to the React UI.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"soundcrate/internal/downloader"
	"soundcrate/internal/exporter"
	"soundcrate/internal/model"
	"soundcrate/internal/platform"
	"soundcrate/internal/source"
	"soundcrate/internal/storage"
	"soundcrate/internal/tools"
)

// Version is the application version shown in the UI and diagnostics.
const Version = "1.0.0"

// Service is registered with Wails as a bound service.
type Service struct {
	store   *storage.Store
	paths   platform.AppPaths
	tools   *tools.Manager
	engine  *downloader.Engine
	log     *slog.Logger
	exeDir  string
	started time.Time

	mu         sync.Mutex
	enqueueMu  sync.Mutex
	wails      *application.App
	lastExport string
}

// New builds the service. Attach must be called after the Wails app exists.
func New(store *storage.Store, paths platform.AppPaths, tm *tools.Manager, engine *downloader.Engine, log *slog.Logger, exeDir string) *Service {
	return &Service{
		store:   store,
		paths:   paths,
		tools:   tm,
		engine:  engine,
		log:     log,
		exeDir:  exeDir,
		started: time.Now(),
	}
}

// Attach gives the service access to dialogs and the system browser.
func (s *Service) Attach(app *application.App) {
	s.mu.Lock()
	s.wails = app
	s.mu.Unlock()
}

// Bootstrap returns everything the UI needs for its first paint.
func (s *Service) Bootstrap() (model.Bootstrap, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	settings, err := s.store.LoadSettings(ctx)
	if err != nil {
		return model.Bootstrap{}, err
	}
	queue, _ := s.store.QueueSummary(ctx)
	queue.Paused = s.engine.Paused()
	queue.Parallelism = settings.Parallelism
	count, _ := s.store.CountLibrary(ctx)
	gta, _ := s.gtaState(ctx, settings)
	return model.Bootstrap{
		Version:   Version,
		Settings:  settings,
		Tools:     s.tools.Info(ctx, settings),
		Queue:     queue,
		Library:   count,
		GTA:       gta,
		DataDir:   s.paths.DataDir,
		StartedAt: s.started.Format(time.RFC3339),
	}, nil
}

// GetSettings returns the persisted settings.
func (s *Service) GetSettings() (model.Settings, error) {
	return s.store.LoadSettings(context.Background())
}

// SaveSettings validates and persists settings.
func (s *Service) SaveSettings(in model.Settings) (model.Settings, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	current, err := s.store.LoadSettings(ctx)
	if err != nil {
		return in, err
	}
	in.DownloadDir = strings.TrimSpace(in.DownloadDir)
	if in.DownloadDir == "" {
		return current, errors.New("выберите папку для загрузок")
	}
	if err := platform.EnsureWritableDir(in.DownloadDir, true); err != nil {
		return current, fmt.Errorf("папка загрузок недоступна: %w", err)
	}
	if in.Parallelism < 1 || in.Parallelism > 4 {
		return current, errors.New("параллельных загрузок должно быть от 1 до 4")
	}
	if in.ConvertParallelism < 1 || in.ConvertParallelism > 2 {
		in.ConvertParallelism = 1
	}
	if in.Theme != "light" {
		in.Theme = "dark"
	}
	if in.MaxFileMB < 16 || in.MaxFileMB > 10240 {
		in.MaxFileMB = 1024
	}
	for label, p := range map[string]string{
		"yt-dlp": in.YTDLPPath, "FFmpeg": in.FFmpegPath, "ffprobe": in.FFprobePath,
	} {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		info, statErr := os.Stat(p)
		if statErr != nil || info.IsDir() {
			return current, fmt.Errorf("путь к %s не найден: %s", label, p)
		}
	}
	if err := s.store.SaveSettings(ctx, in); err != nil {
		return current, err
	}
	s.engine.SetParallelism(in.Parallelism)
	return in, nil
}

// RunDiagnostics probes tools and the environment.
func (s *Service) RunDiagnostics() (model.Diagnostics, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	settings, err := s.store.LoadSettings(ctx)
	if err != nil {
		return model.Diagnostics{}, err
	}
	diag := model.Diagnostics{
		Tools:       s.tools.Info(ctx, settings),
		AppVersion:  Version,
		GoVersion:   runtime.Version(),
		DataDir:     s.paths.DataDir,
		LogPath:     s.paths.LogPath,
		DBPath:      s.paths.DBPath,
		OS:          runtime.GOOS + "/" + runtime.GOARCH,
		WebView2:    platform.WebView2Version(),
		DownloadDir: settings.DownloadDir,
		CheckedAt:   model.Now(),
	}
	if settings.DownloadDir != "" {
		if free, freeErr := platform.FreeSpace(settings.DownloadDir); freeErr == nil {
			diag.FreeSpaceMB = free >> 20
		}
	}
	return diag, nil
}

// AnalyzeLink validates a link and expands it through the right adapter.
func (s *Service) AnalyzeLink(raw string) (model.Analysis, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Minute)
	defer cancel()
	settings, err := s.store.LoadSettings(ctx)
	if err != nil {
		return model.Analysis{}, err
	}
	client := platform.NewSafeHTTPClient(60*time.Second, false)
	link, err := source.ParseLink(ctx, raw, client)
	if err != nil {
		return model.Analysis{}, err
	}
	var analysis model.Analysis
	if link.Kind == source.LinkDirect {
		analysis, err = source.NewDirect(int64(settings.MaxFileMB)<<20).Analyze(ctx, link)
	} else {
		ytdlp, _, resolveErr := s.tools.Resolve(tools.YTDLP, settings.YTDLPPath)
		if resolveErr != nil {
			return model.Analysis{}, fmt.Errorf("yt-dlp недоступен: %w", resolveErr)
		}
		ffmpeg, _, _ := s.tools.Resolve(tools.FFmpeg, settings.FFmpegPath)
		sc := source.NewSoundCloud(ytdlp, tools.FFmpegDir(ffmpeg))
		analysis, err = sc.Analyze(ctx, link)
	}
	if err != nil {
		return model.Analysis{}, err
	}
	if analysis.Playlist != nil {
		// Persist the snapshot once so individual downloads never re-expand it.
		_ = s.store.SavePlaylist(ctx, *analysis.Playlist)
	}
	return analysis, nil
}

// Enqueue adds tracks to the persistent queue.
func (s *Service) Enqueue(req model.EnqueueRequest) (model.EnqueueResult, error) {
	s.enqueueMu.Lock()
	defer s.enqueueMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	settings, err := s.store.LoadSettings(ctx)
	if err != nil {
		return model.EnqueueResult{}, err
	}
	destDir := strings.TrimSpace(req.DestDir)
	if destDir == "" {
		destDir = settings.DownloadDir
	}
	if err := platform.EnsureWritableDir(destDir, true); err != nil {
		return model.EnqueueResult{}, fmt.Errorf("папка загрузки недоступна: %w", err)
	}
	if len(req.Tracks) == 0 {
		return model.EnqueueResult{}, errors.New("не выбрано ни одного трека")
	}
	policy := req.DuplicatePolicy
	if policy != "version" {
		policy = "skip"
	}
	ids := make([]string, 0, len(req.Tracks))
	for _, t := range req.Tracks {
		ids = append(ids, t.ID)
	}
	inLibrary, err := s.store.LibraryTrackIDs(ctx, ids)
	if err != nil {
		return model.EnqueueResult{}, err
	}
	active, err := s.store.ActiveTrackIDs(ctx, ids)
	if err != nil {
		return model.EnqueueResult{}, err
	}

	result := model.EnqueueResult{}
	now := model.Now()
	for i, t := range req.Tracks {
		if err := validateTrack(t); err != nil {
			result.Skipped++
			result.Duplicates = append(result.Duplicates, t.Title+": "+err.Error())
			continue
		}
		if active[t.ID] > 0 || (inLibrary[t.ID] > 0 && policy == "skip") {
			result.Skipped++
			result.Duplicates = append(result.Duplicates, t.Title)
			continue
		}
		album := t.Album
		if album == "" {
			album = req.PlaylistTitle
		}
		job := model.Job{
			ID:            newJobID(t.ID),
			TrackID:       t.ID,
			Provider:      t.Provider,
			SourceURL:     t.Canonical,
			Title:         t.Title,
			Artist:        t.Artist,
			Album:         album,
			PlaylistID:    req.PlaylistID,
			PlaylistTitle: req.PlaylistTitle,
			Position:      t.TrackNumber,
			State:         model.JobQueued,
			DestDir:       destDir,
			CreatedAt:     now,
			UpdatedAt:     now,
		}
		if job.Position == 0 {
			job.Position = i + 1
		}
		if err := s.store.InsertJob(ctx, job); err != nil {
			result.Skipped++
			result.Duplicates = append(result.Duplicates, t.Title+": не удалось добавить в очередь")
			continue
		}
		result.Added++
		active[t.ID]++
		result.JobIDs = append(result.JobIDs, job.ID)
	}
	switch {
	case result.Added > 0 && result.Skipped > 0:
		result.Message = fmt.Sprintf("Добавлено в очередь: %d. Пропущено: %d.", result.Added, result.Skipped)
	case result.Added > 0:
		result.Message = fmt.Sprintf("Добавлено в очередь: %d.", result.Added)
	default:
		result.Message = "Новых заданий нет: выбранные треки уже есть в библиотеке или в очереди."
	}
	s.engine.Notify()
	return result, nil
}

// ListJobs returns the queue, newest first.
func (s *Service) ListJobs() ([]model.Job, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return s.store.ListJobs(ctx, 1000)
}

// GetQueue returns aggregate queue counters.
func (s *Service) GetQueue() (model.QueueSummary, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	summary, err := s.store.QueueSummary(ctx)
	if err != nil {
		return summary, err
	}
	settings, _ := s.store.LoadSettings(ctx)
	summary.Paused = s.engine.Paused()
	summary.Parallelism = settings.Parallelism
	return summary, nil
}

// PauseQueue stops starting new jobs without interrupting running downloads.
func (s *Service) PauseQueue(paused bool) error {
	s.engine.SetPaused(paused)
	return nil
}

// CancelJob stops one running job or cancels a queued one.
func (s *Service) CancelJob(id string) error {
	return s.engine.Cancel(id)
}

// RetryJob requeues one job.
func (s *Service) RetryJob(id string) error {
	return s.engine.Retry(id)
}

// RetryFailedJobs requeues all failed, canceled and interrupted jobs.
func (s *Service) RetryFailedJobs() (int, error) {
	return s.engine.RetryFailed()
}

// ClearFinishedJobs removes terminal jobs from the queue.
func (s *Service) ClearFinishedJobs() (int, error) {
	return s.engine.ClearFinished()
}

// ListLibrary returns library items filtered by a text query.
func (s *Service) ListLibrary(search, sortKey string) ([]model.LibraryItem, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return s.store.ListLibrary(ctx, search, sortKey, 2000)
}

// LibraryCount returns the number of library rows.
func (s *Service) LibraryCount() (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return s.store.CountLibrary(ctx)
}

// ChooseDownloadFolder opens a native folder picker.
func (s *Service) ChooseDownloadFolder() (string, error) {
	app := s.app()
	if app == nil {
		return "", errors.New("окно приложения ещё не готово")
	}
	return app.Dialog.OpenFile().
		SetTitle("Выберите папку для скачивания").
		CanChooseDirectories(true).
		CanChooseFiles(false).
		CanCreateDirectories(true).
		PromptForSingleSelection()
}

// ChooseImportFiles opens a native multi-file picker for audio.
func (s *Service) ChooseImportFiles() ([]string, error) {
	app := s.app()
	if app == nil {
		return nil, errors.New("окно приложения ещё не готово")
	}
	return app.Dialog.OpenFile().
		SetTitle("Выберите аудиофайлы").
		CanChooseDirectories(false).
		CanChooseFiles(true).
		AddFilter("Аудиофайлы", platform.AudioFilterPattern()).
		PromptForMultipleSelection()
}

// ChooseImportFolder opens a native folder picker for local import.
func (s *Service) ChooseImportFolder() (string, error) {
	app := s.app()
	if app == nil {
		return "", errors.New("окно приложения ещё не готово")
	}
	return app.Dialog.OpenFile().
		SetTitle("Выберите папку с аудио").
		CanChooseDirectories(true).
		CanChooseFiles(false).
		PromptForSingleSelection()
}

// ChooseGTATarget opens a native folder picker for a GTA test export.
func (s *Service) ChooseGTATarget() (string, error) {
	app := s.app()
	if app == nil {
		return "", errors.New("окно приложения ещё не готово")
	}
	return app.Dialog.OpenFile().
		SetTitle("Выберите папку Self Radio").
		CanChooseDirectories(true).
		CanChooseFiles(false).
		CanCreateDirectories(true).
		PromptForSingleSelection()
}

// OpenFolder opens a directory in Explorer.
func (s *Service) OpenFolder(path string) error {
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return errors.New("папка не найдена")
	}
	return platform.OpenFolder(path, false)
}

// RevealFile opens the containing folder with the file selected.
func (s *Service) RevealFile(path string) error {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return errors.New("файл не найден")
	}
	return platform.OpenFolder(path, true)
}

// OpenExternal opens an http(s) URL in the default browser.
func (s *Service) OpenExternal(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return errors.New("можно открыть только ссылку http или https")
	}
	app := s.app()
	if app == nil {
		return errors.New("окно приложения ещё не готово")
	}
	return app.Browser.OpenURL(u.String())
}

// OpenLibraryItem reveals a library file in Explorer.
func (s *Service) OpenLibraryItem(id string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	item, err := s.store.GetLibraryItem(ctx, id)
	if err != nil {
		return err
	}
	return s.RevealFile(item.Path)
}

// RemoveLibraryItem forgets a library row. The audio file stays on disk.
func (s *Service) RemoveLibraryItem(id string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return s.store.DeleteLibraryItem(ctx, id)
}

func (s *Service) app() *application.App {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.wails
}

func (s *Service) gtaState(ctx context.Context, settings model.Settings) (model.GTAState, error) {
	exp := &exporter.Exporter{Store: s.store}
	profiles, err := exp.DetectProfiles()
	if err != nil {
		return model.GTAState{}, err
	}
	target := settings.GTATargetDir
	profile := settings.GTAProfile
	if target == "" {
		for _, p := range profiles {
			if p.Exists {
				target = p.Path
				if profile == "" {
					profile = p.ID
				}
				break
			}
		}
	}
	state := model.GTAState{
		Profiles:     profiles,
		SelectedID:   profile,
		SelectedPath: target,
		Onboarding:   !settings.GTAOnboardingDone,
		Note:         "Экспорт — дополнительная функция. Скачивание и библиотека работают без установленной GTA.",
		LastResult:   s.lastExportMessage(),
	}
	if len(profiles) > 0 {
		state.DocumentsDir = profiles[0].Documents
	}
	if target != "" {
		if info, statErr := os.Stat(target); statErr == nil && info.IsDir() {
			state.TargetReady = true
			state.TargetWritable = exporter.ValidateTarget(target) == nil
		}
	}
	state.ExportedCount, _ = s.store.ExportCount(ctx)
	state.LastExportAt, _ = s.store.LastExportAt(ctx)
	return state, nil
}

func (s *Service) lastExportMessage() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastExport
}

func validateTrack(t model.Track) error {
	if strings.TrimSpace(t.ID) == "" {
		return errors.New("у трека нет идентификатора")
	}
	if strings.TrimSpace(t.Canonical) == "" {
		return errors.New("у трека нет исходной ссылки")
	}
	switch t.Provider {
	case model.ProviderSoundCloud:
		u, err := url.Parse(t.Canonical)
		if err != nil || u.Scheme != "https" || !source.IsSoundCloudHost(u.Hostname()) || u.User != nil || u.Port() != "" {
			return errors.New("некорректная ссылка SoundCloud")
		}
	case model.ProviderDirect:
		if _, err := platform.ValidateHTTPSURL(t.Canonical, false); err != nil {
			return err
		}
	default:
		return fmt.Errorf("неизвестный источник: %s", t.Provider)
	}
	return nil
}

func newJobID(trackID string) string {
	return "job_" + platform.ShortID(trackID) + "_" + fmt.Sprintf("%d", time.Now().UnixNano())
}
