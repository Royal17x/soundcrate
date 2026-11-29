// Package downloader runs the persistent download queue. Every state change is
// written to SQLite before it is reported to the UI, so closing the window does
// not lose work.
package downloader

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"math/big"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"soundcrate/internal/library"
	"soundcrate/internal/model"
	"soundcrate/internal/platform"
	"soundcrate/internal/source"
	"soundcrate/internal/storage"
	"soundcrate/internal/tools"
)

// Emitter publishes an event to the frontend.
type Emitter func(name string, data any)

// Engine owns the worker pool and the job lifecycle.
type Engine struct {
	store   *storage.Store
	tools   *tools.Manager
	paths   platform.AppPaths
	log     *slog.Logger
	emitter Emitter

	mu          sync.Mutex
	active      map[string]context.CancelFunc
	paused      bool
	parallelism int
	rootCtx     context.Context
	cancel      context.CancelFunc
	wg          sync.WaitGroup
	wake        chan struct{}
}

// New creates an idle engine.
func New(store *storage.Store, tm *tools.Manager, paths platform.AppPaths, log *slog.Logger, emit Emitter) *Engine {
	return &Engine{
		store:       store,
		tools:       tm,
		paths:       paths,
		log:         log,
		emitter:     emit,
		active:      map[string]context.CancelFunc{},
		parallelism: 2,
		wake:        make(chan struct{}, 1),
	}
}

// Start recovers interrupted jobs and starts the scheduler.
func (e *Engine) Start(parent context.Context) {
	e.mu.Lock()
	if e.rootCtx != nil {
		e.mu.Unlock()
		return
	}
	e.rootCtx, e.cancel = context.WithCancel(parent)
	e.mu.Unlock()

	if n, err := e.store.MarkInterrupted(context.Background()); err == nil && n > 0 {
		e.log.Info("recovered interrupted jobs", "count", n)
	}
	go e.loop(e.rootCtx)
	e.Notify()
}

// Stop cancels running downloads and waits briefly for their processes to end.
func (e *Engine) Stop() {
	e.mu.Lock()
	cancel := e.cancel
	e.cancel = nil
	e.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	done := make(chan struct{})
	go func() {
		e.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		e.log.Warn("timed out waiting for download workers to stop")
	}
}

// Notify wakes the scheduler without waiting for the next tick.
func (e *Engine) Notify() {
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

// SetParallelism updates the worker limit. Range 1–4.
func (e *Engine) SetParallelism(n int) {
	if n < 1 {
		n = 1
	}
	if n > 4 {
		n = 4
	}
	e.mu.Lock()
	e.parallelism = n
	e.mu.Unlock()
	e.Notify()
}

// SetPaused stops starting new jobs. Running downloads are not affected.
func (e *Engine) SetPaused(paused bool) {
	e.mu.Lock()
	e.paused = paused
	e.mu.Unlock()
	e.emitSummary()
	e.Notify()
}

// Paused reports the queue pause flag.
func (e *Engine) Paused() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.paused
}

func (e *Engine) loop(ctx context.Context) {
	ticker := time.NewTicker(750 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-e.wake:
		}
		e.dispatch(ctx)
	}
}

func (e *Engine) dispatch(ctx context.Context) {
	for {
		e.mu.Lock()
		paused := e.paused
		active := len(e.active)
		limit := e.parallelism
		e.mu.Unlock()
		if paused || active >= limit {
			return
		}
		job, err := e.store.NextQueued(ctx)
		if err != nil {
			if ctx.Err() == nil {
				e.log.Error("read queue", "error", err)
			}
			return
		}
		if job == nil {
			return
		}
		claimed, err := e.store.ClaimJob(ctx, job.ID, model.JobResolving)
		if err != nil {
			e.log.Error("claim job", "id", job.ID, "error", err)
			return
		}
		if !claimed {
			continue
		}
		job.State = model.JobResolving
		e.startJob(ctx, *job)
	}
}

func (e *Engine) startJob(parent context.Context, job model.Job) {
	ctx, cancel := context.WithCancel(parent)
	e.mu.Lock()
	e.active[job.ID] = cancel
	e.mu.Unlock()
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		defer func() {
			cancel()
			e.mu.Lock()
			delete(e.active, job.ID)
			e.mu.Unlock()
			e.emitSummary()
			e.Notify()
		}()
		e.run(ctx, job)
	}()
	e.emitJob(job)
	e.emitSummary()
}

func (e *Engine) run(ctx context.Context, job model.Job) {
	item, err := e.execute(ctx, job)
	if err == nil {
		if finishErr := e.store.FinishJob(context.Background(), job.ID, model.JobCompleted, "", item.ID); finishErr != nil {
			e.log.Error("finish job", "id", job.ID, "error", finishErr)
		}
		job.State = model.JobCompleted
		job.ResultID = item.ID
		job.Error = ""
		job.FinishedAt = model.Now()
		e.emitJob(job)
		e.emit("toast", model.Toast{Kind: "success", Message: "Скачано: " + item.Title})
		return
	}

	if e.rootCtx != nil && e.rootCtx.Err() != nil {
		e.finish(job, model.JobInterrupted, "Приложение закрыто до завершения загрузки")
		return
	}
	if errors.Is(err, context.Canceled) {
		e.finish(job, model.JobCanceled, "Отменено пользователем")
		return
	}

	retryable, message := classify(err)
	attempts := job.Attempts + 1
	if retryable && attempts < 3 {
		delay := retryDelay(attempts, err)
		if err := e.store.ScheduleRetry(context.Background(), job.ID, attempts, message, time.Now().Add(delay)); err != nil {
			e.log.Error("schedule retry", "id", job.ID, "error", err)
		}
		job.State = model.JobQueued
		job.Attempts = attempts
		job.Error = message
		e.emitJob(job)
		e.emit("toast", model.Toast{Kind: "warning", Message: fmt.Sprintf("%s. Повтор через %s", message, delay.Round(time.Second))})
		return
	}
	if retryable {
		message += ". Повторные попытки не помогли"
	}
	e.finish(job, model.JobFailed, message)
	e.emit("toast", model.Toast{Kind: "error", Message: "Ошибка: " + job.Title + " — " + message})
}

func (e *Engine) finish(job model.Job, state model.JobState, message string) {
	if err := e.store.FinishJob(context.Background(), job.ID, state, message, ""); err != nil {
		e.log.Error("finish job", "id", job.ID, "error", err)
	}
	job.State = state
	job.Error = message
	job.FinishedAt = model.Now()
	e.emitJob(job)
}

func (e *Engine) execute(ctx context.Context, job model.Job) (model.LibraryItem, error) {
	settings, err := e.store.LoadSettings(ctx)
	if err != nil {
		return model.LibraryItem{}, fmt.Errorf("не удалось прочитать настройки: %w", err)
	}
	destDir := strings.TrimSpace(job.DestDir)
	if destDir == "" {
		destDir = settings.DownloadDir
	}
	if err := platform.EnsureWritableDir(destDir, true); err != nil {
		return model.LibraryItem{}, fmt.Errorf("папка загрузки недоступна: %w", err)
	}
	if free, err := platform.FreeSpace(destDir); err == nil && free < 200<<20 {
		return model.LibraryItem{}, fmt.Errorf("на диске осталось меньше 200 МБ свободного места")
	}

	ytdlpPath, _, ytdlpErr := e.tools.Resolve(tools.YTDLP, settings.YTDLPPath)
	ffmpegPath, _, ffmpegErr := e.tools.Resolve(tools.FFmpeg, settings.FFmpegPath)
	ffprobePath, _, _ := e.tools.Resolve(tools.FFprobe, settings.FFprobePath)
	if job.Provider == model.ProviderSoundCloud && ytdlpErr != nil {
		return model.LibraryItem{}, fmt.Errorf("yt-dlp недоступен: %w", ytdlpErr)
	}
	if job.Provider == model.ProviderSoundCloud && ffmpegErr != nil {
		return model.LibraryItem{}, fmt.Errorf("FFmpeg недоступен: %w", ffmpegErr)
	}

	tmpDir := filepath.Join(e.paths.TempDir, "jobs", job.ID)
	if err := os.RemoveAll(tmpDir); err != nil {
		e.log.Warn("clean temp dir", "dir", tmpDir, "error", err)
	}
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		return model.LibraryItem{}, fmt.Errorf("не удалось создать временную папку: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	if err := e.store.UpdateJobState(ctx, job.ID, model.JobDownloading, ""); err != nil {
		return model.LibraryItem{}, err
	}
	job.State = model.JobDownloading
	e.emitJob(job)

	progress := e.progressReporter(job)
	var downloadedPath string
	switch job.Provider {
	case model.ProviderDirect:
		downloadedPath, err = e.downloadDirect(ctx, job, tmpDir, settings, progress)
	case model.ProviderSoundCloud:
		dl := &ytdlpDownloader{Path: ytdlpPath, FFmpegDir: tools.FFmpegDir(ffmpegPath), MaxFileMB: settings.MaxFileMB}
		downloadedPath, err = dl.Download(ctx, job.SourceURL, tmpDir, progress, func() {
			job.State = model.JobConverting
			e.emitJob(job)
		})
	default:
		return model.LibraryItem{}, fmt.Errorf("неизвестный источник: %s", job.Provider)
	}
	if err != nil {
		return model.LibraryItem{}, err
	}

	job.State = model.JobConverting
	_ = e.store.UpdateJobState(context.Background(), job.ID, model.JobConverting, "")
	e.emitJob(job)

	prober := library.Prober{FFprobe: ffprobePath}
	info, probeErr := prober.Probe(ctx, downloadedPath)
	if probeErr != nil && ffprobePath != "" {
		e.log.Warn("probe failed", "file", downloadedPath, "error", probeErr)
	}
	sha, size, err := library.HashFile(downloadedPath)
	if err != nil {
		return model.LibraryItem{}, fmt.Errorf("не удалось проверить файл: %w", err)
	}
	ext := filepath.Ext(downloadedPath)
	if info.Format != "" {
		if mapped := extensionForFormat(info.Format); mapped != "" {
			ext = mapped
		}
	}
	if ext == "" {
		ext = ".bin"
	}
	title, artist := job.Title, job.Artist
	if job.Provider == model.ProviderSoundCloud {
		for key, value := range info.Tags {
			if value = strings.TrimSpace(value); value == "" {
				continue
			}
			switch strings.ToLower(key) {
			case "title":
				title = value
			case "artist":
				artist = value
			}
		}
	}
	if artist == "" {
		artist = "Неизвестный исполнитель"
	}
	if title == "" {
		title = "Без названия"
	}
	name := platform.BuildFileName(artist, title, platform.ShortID(job.TrackID), ext, 110)
	finalPath, err := library.Publish(downloadedPath, destDir, name)
	if err != nil {
		return model.LibraryItem{}, err
	}
	album := job.Album
	if album == "" {
		album = job.PlaylistTitle
	}
	item := model.LibraryItem{
		ID:          newID("lib"),
		TrackID:     job.TrackID,
		Title:       title,
		Artist:      artist,
		Album:       album,
		TrackNumber: job.Position,
		Provider:    job.Provider,
		SourceURL:   job.SourceURL,
		Path:        finalPath,
		Format:      strings.TrimPrefix(ext, "."),
		Codec:       info.Codec,
		Bitrate:     info.Bitrate,
		DurationMs:  info.DurationMs,
		SizeBytes:   size,
		SHA256:      sha,
		SourceKind:  job.Provider,
		AddedAt:     model.Now(),
	}
	if err := e.store.InsertLibraryItem(ctx, item); err != nil {
		_ = os.Remove(finalPath)
		return model.LibraryItem{}, fmt.Errorf("не удалось добавить файл в библиотеку: %w", err)
	}
	return item, nil
}

func (e *Engine) downloadDirect(ctx context.Context, job model.Job, tmpDir string, settings model.Settings, progress func(done, total, speed, eta int64)) (string, error) {
	limit := int64(settings.MaxFileMB) << 20
	if limit <= 0 {
		limit = 1024 << 20
	}
	dl := source.NewDirect(limit)
	f, err := library.TempFileIn(tmpDir, "audio-*.part")
	if err != nil {
		return "", err
	}
	path := f.Name()
	ok := false
	defer func() {
		_ = f.Close()
		if !ok {
			_ = os.Remove(path)
		}
	}()
	var last time.Time
	var lastBytes int64
	wrapped := func(done, total int64) {
		var speed, eta int64
		now := time.Now()
		if !last.IsZero() && now.After(last) && done >= lastBytes {
			speed = int64(float64(done-lastBytes) / now.Sub(last).Seconds())
		}
		if speed > 0 && total > done {
			eta = int64(math.Ceil(float64(total-done) / float64(speed)))
		}
		last, lastBytes = now, done
		progress(done, total, speed, eta)
	}
	if _, err := dl.Download(ctx, job.SourceURL, f, wrapped); err != nil {
		return "", err
	}
	if err := f.Sync(); err != nil {
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	ok = true
	return path, nil
}

func (e *Engine) progressReporter(job model.Job) func(done, total, speed, eta int64) {
	var mu sync.Mutex
	lastDB := time.Time{}
	lastEmit := time.Time{}
	return func(done, total, speed, eta int64) {
		mu.Lock()
		defer mu.Unlock()
		now := time.Now()
		job.BytesDone = done
		if total > 0 {
			job.BytesTotal = total
		}
		job.SpeedBPS = speed
		job.ETASeconds = eta
		if now.Sub(lastDB) > time.Second {
			lastDB = now
			_ = e.store.UpdateJobProgress(context.Background(), job.ID, done, total)
		}
		if now.Sub(lastEmit) > 250*time.Millisecond {
			lastEmit = now
			e.emitJob(job)
		}
	}
}

func (e *Engine) emitJob(job model.Job) {
	view := model.JobView{Job: job}
	view.Indeterminate = job.State == model.JobDownloading && job.BytesTotal <= 0
	e.emit("job:update", view)
}

func (e *Engine) emitSummary() {
	summary, err := e.store.QueueSummary(context.Background())
	if err != nil {
		return
	}
	e.mu.Lock()
	summary.Paused = e.paused
	summary.Parallelism = e.parallelism
	e.mu.Unlock()
	e.emit("queue:changed", summary)
}

func (e *Engine) emit(name string, data any) {
	if e.emitter != nil {
		e.emitter(name, data)
	}
}

// Cancel stops a running job or cancels a queued one.
func (e *Engine) Cancel(id string) error {
	e.mu.Lock()
	cancel := e.active[id]
	e.mu.Unlock()
	if cancel != nil {
		cancel()
		return nil
	}
	ok, err := e.store.CancelQueuedJob(context.Background(), id)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("задание уже завершено")
	}
	e.emitSummary()
	e.Notify()
	return nil
}

// Retry requeues one finished or interrupted job.
func (e *Engine) Retry(id string) error {
	if err := e.store.RequeueJob(context.Background(), id); err != nil {
		return err
	}
	e.emitSummary()
	e.Notify()
	return nil
}

// RetryFailed requeues every failed, canceled or interrupted job.
func (e *Engine) RetryFailed() (int, error) {
	n, err := e.store.RequeueFailed(context.Background())
	if err != nil {
		return 0, err
	}
	e.emitSummary()
	e.Notify()
	return n, nil
}

// ClearFinished removes terminal jobs from the queue view.
func (e *Engine) ClearFinished() (int, error) {
	n, err := e.store.ClearFinished(context.Background())
	if err != nil {
		return 0, err
	}
	e.emitSummary()
	return n, nil
}

func classify(err error) (retryable bool, message string) {
	var statusErr *source.HTTPStatusError
	if errors.As(err, &statusErr) {
		msg := fmt.Sprintf("Сервер ответил %d", statusErr.StatusCode)
		if statusErr.StatusCode == 429 {
			return true, msg + " (слишком много запросов)"
		}
		if statusErr.StatusCode >= 500 {
			return true, msg + " (временная ошибка сервера)"
		}
		return false, msg
	}
	var ytErr *YTDLPError
	if errors.As(err, &ytErr) {
		low := strings.ToLower(ytErr.Stderr)
		switch {
		case strings.Contains(low, "http error 429") || strings.Contains(low, "too many requests"):
			return true, "Источник ограничил частоту запросов (429)"
		case strings.Contains(low, "http error 5") || strings.Contains(low, "internal server error") || strings.Contains(low, "bad gateway"):
			return true, "Временная ошибка сервера источника"
		case strings.Contains(low, "timed out") || strings.Contains(low, "timeout"):
			return true, "Истекло время ожидания источника"
		case strings.Contains(low, "connection reset") || strings.Contains(low, "connection aborted") || strings.Contains(low, "unable to download") || strings.Contains(low, "eof occurred"):
			return true, "Соединение с источником прервалось"
		case strings.Contains(low, "fragment") && strings.Contains(low, "retry"):
			return true, "Источник не отдал часть аудиопотока"
		case strings.Contains(low, "http error 403"):
			return false, "Источник отклонил загрузку (403)"
		case strings.Contains(low, "http error 404"):
			return false, "Файл больше не доступен (404)"
		case strings.Contains(low, "private") || strings.Contains(low, "not available"):
			return false, "Запись стала недоступной"
		case strings.Contains(low, "sign in") || strings.Contains(low, "login"):
			return false, "Источник требует вход"
		case strings.Contains(low, "unsupported url") || strings.Contains(low, "no suitable extractor"):
			return false, "Ссылка не поддерживается yt-dlp"
		case strings.Contains(low, "ffmpeg") || strings.Contains(low, "ffprobe"):
			return false, "FFmpeg не смог обработать аудио. Проверьте инструменты в настройках"
		}
		return false, firstLineOf(ytErr.Stderr, "yt-dlp не смог скачать файл")
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true, "Истекло время ожидания сети"
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return true, "Сетевая ошибка: " + urlErr.Err.Error()
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true, "Операция заняла слишком много времени"
	}
	if strings.Contains(strings.ToLower(err.Error()), "no space") || strings.Contains(strings.ToLower(err.Error()), "not enough space") {
		return false, "На диске закончилось место"
	}
	if strings.Contains(strings.ToLower(err.Error()), "permission denied") || strings.Contains(strings.ToLower(err.Error()), "access is denied") {
		return false, "Нет прав на запись в папку назначения"
	}
	return false, err.Error()
}

func retryDelay(attempt int, err error) time.Duration {
	base := 5 * time.Second
	var statusErr *source.HTTPStatusError
	if errors.As(err, &statusErr) && statusErr.StatusCode == 429 {
		base = 30 * time.Second
		if secs, parseErr := parseRetryAfter(statusErr.RetryAfter); parseErr == nil && secs > 0 {
			base = time.Duration(secs) * time.Second
		}
	}
	delay := time.Duration(float64(base) * math.Pow(2, float64(attempt-1)))
	if delay > 2*time.Minute {
		delay = 2 * time.Minute
	}
	jitter, _ := rand.Int(rand.Reader, big.NewInt(3000))
	return delay + time.Duration(jitter.Int64())*time.Millisecond
}

func parseRetryAfter(v string) (int, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0, errors.New("empty")
	}
	var n int
	if _, err := fmt.Sscanf(v, "%d", &n); err != nil {
		return 0, err
	}
	if n < 0 || n > 3600 {
		return 0, errors.New("out of range")
	}
	return n, nil
}

func extensionForFormat(format string) string {
	switch strings.ToLower(format) {
	case "mp3":
		return ".mp3"
	case "m4a", "mp4":
		return ".m4a"
	case "flac":
		return ".flac"
	case "ogg":
		return ".ogg"
	case "opus":
		return ".opus"
	case "wav":
		return ".wav"
	case "aac":
		return ".aac"
	default:
		return ""
	}
}

func firstLineOf(s, fallback string) string {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			if len(line) > 240 {
				line = line[:240]
			}
			return line
		}
	}
	return fallback
}

func newID(prefix string) string {
	b := make([]byte, 8)
	if _, err := io.ReadFull(rand.Reader, b); err != nil {
		return fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano())
	}
	return prefix + "_" + hex.EncodeToString(b)
}
