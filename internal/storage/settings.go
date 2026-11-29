package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"

	"soundcrate/internal/model"
)

func osMkdirAll(dir string) error { return os.MkdirAll(dir, 0o755) }

const settingsKey = "app.settings"

// LoadSettings returns persisted settings, merged over safe defaults so new
// fields get sensible values after an update.
func (s *Store) LoadSettings(ctx context.Context) (model.Settings, error) {
	settings := model.DefaultSettings()
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, settingsKey).Scan(&raw)
	if err == sql.ErrNoRows {
		return settings, nil
	}
	if err != nil {
		return settings, err
	}
	if err := json.Unmarshal([]byte(raw), &settings); err != nil {
		return model.DefaultSettings(), fmt.Errorf("decode settings: %w", err)
	}
	if settings.Parallelism < 1 || settings.Parallelism > 4 {
		settings.Parallelism = 2
	}
	if settings.ConvertParallelism < 1 || settings.ConvertParallelism > 2 {
		settings.ConvertParallelism = 1
	}
	if settings.Theme == "" {
		settings.Theme = "dark"
	}
	if settings.MaxFileMB <= 0 {
		settings.MaxFileMB = 1024
	}
	return settings, nil
}

// SaveSettings persists the full settings object atomically.
func (s *Store) SaveSettings(ctx context.Context, settings model.Settings) error {
	body, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO settings(key, value) VALUES(?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, settingsKey, string(body))
	return err
}
