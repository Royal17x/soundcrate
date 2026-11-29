package storage

import (
	"context"
	"database/sql"
	"strings"

	"soundcrate/internal/model"
)

const libraryColumns = `id, track_id, title, artist, album, track_no, provider, source_url,
	artwork_url, path, rel_path, format, codec, bitrate, duration_ms, size_bytes, sha256,
	source_kind, added_at, gta_exported_at`

func scanLibrary(sc interface{ Scan(...any) error }) (model.LibraryItem, error) {
	var it model.LibraryItem
	var relativePath string
	err := sc.Scan(&it.ID, &it.TrackID, &it.Title, &it.Artist, &it.Album, &it.TrackNumber,
		&it.Provider, &it.SourceURL, &it.ArtworkURL, &it.Path, &relativePath, &it.Format, &it.Codec,
		&it.Bitrate, &it.DurationMs, &it.SizeBytes, &it.SHA256, &it.SourceKind,
		&it.AddedAt, &it.GTAExported)
	return it, err
}

// InsertLibraryItem adds a published file to the library.
func (s *Store) InsertLibraryItem(ctx context.Context, it model.LibraryItem) error {
	if it.AddedAt == "" {
		it.AddedAt = model.Now()
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO library_items(`+libraryColumns+`)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		it.ID, it.TrackID, it.Title, it.Artist, it.Album, it.TrackNumber, it.Provider,
		it.SourceURL, it.ArtworkURL, it.Path, "", it.Format, it.Codec, it.Bitrate,
		it.DurationMs, it.SizeBytes, it.SHA256, it.SourceKind, it.AddedAt, it.GTAExported)
	return err
}

// GetLibraryItem loads one item by ID.
func (s *Store) GetLibraryItem(ctx context.Context, id string) (model.LibraryItem, error) {
	return scanLibrary(s.db.QueryRowContext(ctx, `SELECT `+libraryColumns+` FROM library_items WHERE id = ?`, id))
}

// ListLibrary searches and sorts the library.
func (s *Store) ListLibrary(ctx context.Context, search, sortKey string, limit int) ([]model.LibraryItem, error) {
	if limit <= 0 || limit > 5000 {
		limit = 1000
	}
	order := "added_at DESC"
	switch sortKey {
	case "title":
		order = "title COLLATE NOCASE ASC"
	case "artist":
		order = "artist COLLATE NOCASE ASC, title COLLATE NOCASE ASC"
	case "size":
		order = "size_bytes DESC"
	case "duration":
		order = "duration_ms DESC"
	case "format":
		order = "format ASC, title COLLATE NOCASE ASC"
	}
	q := `SELECT ` + libraryColumns + ` FROM library_items`
	args := []any{}
	search = strings.TrimSpace(search)
	if search != "" {
		like := "%" + strings.ToLower(search) + "%"
		q += ` WHERE lower(title) LIKE ? OR lower(artist) LIKE ? OR lower(album) LIKE ? OR lower(provider) LIKE ?`
		args = append(args, like, like, like, like)
	}
	q += ` ORDER BY ` + order + ` LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]model.LibraryItem, 0, 64)
	for rows.Next() {
		it, err := scanLibrary(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// CountLibrary returns the number of library rows.
func (s *Store) CountLibrary(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM library_items`).Scan(&n)
	return n, err
}

// LibraryByTrack returns all library items for a logical track.
func (s *Store) LibraryByTrack(ctx context.Context, trackID string) ([]model.LibraryItem, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+libraryColumns+` FROM library_items WHERE track_id = ? ORDER BY added_at ASC`, trackID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.LibraryItem
	for rows.Next() {
		it, err := scanLibrary(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// LibraryBySHA returns a library item with the given content hash.
func (s *Store) LibraryBySHA(ctx context.Context, sha string) (*model.LibraryItem, error) {
	if strings.TrimSpace(sha) == "" {
		return nil, nil
	}
	it, err := scanLibrary(s.db.QueryRowContext(ctx, `SELECT `+libraryColumns+` FROM library_items WHERE sha256 = ? LIMIT 1`, sha))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &it, nil
}

// MarkGTAExported records the last successful export time.
func (s *Store) MarkGTAExported(ctx context.Context, libraryID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE library_items SET gta_exported_at = ? WHERE id = ?`, model.Now(), libraryID)
	return err
}

// DeleteLibraryItem removes a row only; the file is left on disk on purpose.
func (s *Store) DeleteLibraryItem(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM library_items WHERE id = ?`, id)
	return err
}

// ExportRecord is the persisted ownership record for a GTA export.
type ExportRecord struct {
	ID         string
	LibraryID  string
	TrackID    string
	Profile    string
	TargetDir  string
	FileName   string
	SHA256     string
	SizeBytes  int64
	ExportedAt string
	UpdatedAt  string
}

// UpsertExport writes or replaces an export record.
func (s *Store) UpsertExport(ctx context.Context, r ExportRecord) error {
	now := model.Now()
	if r.ExportedAt == "" {
		r.ExportedAt = now
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO gta_exports(id, library_id, track_id, profile, target_dir, file_name, sha256, size_bytes, exported_at, updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(library_id, profile) DO UPDATE SET
			target_dir = excluded.target_dir,
			file_name = excluded.file_name,
			sha256 = excluded.sha256,
			size_bytes = excluded.size_bytes,
			updated_at = excluded.updated_at`,
		r.ID, r.LibraryID, r.TrackID, r.Profile, r.TargetDir, r.FileName, r.SHA256, r.SizeBytes, r.ExportedAt, now)
	return err
}

// GetExport returns the record for a library item and profile.
func (s *Store) GetExport(ctx context.Context, libraryID, profile string) (*ExportRecord, error) {
	var r ExportRecord
	err := s.db.QueryRowContext(ctx, `SELECT id, library_id, track_id, profile, target_dir, file_name, sha256, size_bytes, exported_at, updated_at
		FROM gta_exports WHERE library_id = ? AND profile = ?`, libraryID, profile).
		Scan(&r.ID, &r.LibraryID, &r.TrackID, &r.Profile, &r.TargetDir, &r.FileName, &r.SHA256, &r.SizeBytes, &r.ExportedAt, &r.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// ListExports returns all export records.
func (s *Store) ListExports(ctx context.Context) ([]ExportRecord, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, library_id, track_id, profile, target_dir, file_name, sha256, size_bytes, exported_at, updated_at FROM gta_exports ORDER BY exported_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ExportRecord
	for rows.Next() {
		var r ExportRecord
		if err := rows.Scan(&r.ID, &r.LibraryID, &r.TrackID, &r.Profile, &r.TargetDir, &r.FileName, &r.SHA256, &r.SizeBytes, &r.ExportedAt, &r.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// DeleteExport removes one export record.
func (s *Store) DeleteExport(ctx context.Context, libraryID, profile string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM gta_exports WHERE library_id = ? AND profile = ?`, libraryID, profile)
	return err
}

// ExportCount returns the number of tracked export records.
func (s *Store) ExportCount(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM gta_exports`).Scan(&n)
	return n, err
}

// LastExportAt returns the most recent export timestamp.
func (s *Store) LastExportAt(ctx context.Context) (string, error) {
	var v sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT MAX(exported_at) FROM gta_exports`).Scan(&v)
	return v.String, err
}
