package main

import (
	"context"
	"embed"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync/atomic"

	"github.com/wailsapp/wails/v3/pkg/application"

	"soundcrate/internal/app"
	"soundcrate/internal/downloader"
	"soundcrate/internal/model"
	"soundcrate/internal/platform"
	"soundcrate/internal/storage"
	"soundcrate/internal/tools"
)

//go:embed all:frontend/dist
var assets embed.FS

func main() {
	paths, err := platform.DefaultAppPaths()
	if err != nil {
		fatal(err)
		return
	}
	logFile := openLog(paths.LogPath)
	defer logFile.Close()
	logger := slog.New(slog.NewTextHandler(io.MultiWriter(logFile), &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	store, err := storage.Open(paths.DBPath)
	if err != nil {
		logger.Error("open database", "error", err)
		fatal(err)
		return
	}
	defer store.Close()

	settings, err := store.LoadSettings(context.Background())
	if err != nil {
		logger.Warn("load settings", "error", err)
		settings = model.DefaultSettings()
	}
	if settings.DownloadDir == "" {
		music, musicErr := platform.MusicDir()
		if musicErr != nil || music == "" {
			music, _ = platform.DocumentsDir()
		}
		settings.DownloadDir = filepath.Join(music, "SoundCrate")
		if mkErr := os.MkdirAll(settings.DownloadDir, 0o755); mkErr != nil {
			logger.Warn("create default download dir", "error", mkErr)
		}
		if saveErr := store.SaveSettings(context.Background(), settings); saveErr != nil {
			logger.Warn("save default settings", "error", saveErr)
		}
	}

	exePath, _ := os.Executable()
	exeDir := filepath.Dir(exePath)
	tm := tools.New(paths.DataDir, exeDir)

	var wailsApp *application.App
	var ready atomic.Bool
	emit := func(name string, data any) {
		if ready.Load() && wailsApp != nil {
			wailsApp.Event.Emit(name, data)
		}
	}

	engine := downloader.New(store, tm, paths, logger, emit)
	engine.SetParallelism(settings.Parallelism)
	service := app.New(store, paths, tm, engine, logger, exeDir)

	wailsApp = application.New(application.Options{
		Name:           "SoundCrate",
		Description:    "Загрузчик треков и плейлистов SoundCloud",
		SingleInstance: &application.SingleInstanceOptions{UniqueID: "app.soundcrate.desktop"},
		Services: []application.Service{
			application.NewService(service),
		},
		Assets: application.AssetOptions{
			Handler: application.AssetFileServerFS(assets),
		},
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: true,
		},
	})
	service.Attach(wailsApp)

	wailsApp.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:            "SoundCrate",
		Width:            1180,
		Height:           780,
		MinWidth:         900,
		MinHeight:        620,
		BackgroundColour: application.NewRGB(11, 13, 16),
		URL:              "/",
		EnableFileDrop:   true,
		Mac: application.MacWindow{
			InvisibleTitleBarHeight: 36,
			Backdrop:                application.MacBackdropTranslucent,
			TitleBar:                application.MacTitleBarHiddenInset,
		},
	})

	engine.Start(context.Background())
	ready.Store(true)

	wailsApp.OnShutdown(func() {
		ready.Store(false)
		engine.Stop()
		logger.Info("SoundCrate stopped")
	})

	if err := wailsApp.Run(); err != nil {
		logger.Error("application run", "error", err)
		fatal(err)
	}
}

func openLog(path string) *os.File {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return os.Stderr
	}
	if info, err := os.Stat(path); err == nil && info.Size() > 5<<20 {
		_ = os.Remove(path)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return os.Stderr
	}
	return f
}

func fatal(err error) {
	slog.Error("fatal", "error", err)
	os.Exit(1)
}
