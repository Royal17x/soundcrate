package storage

import (
	"context"

	"soundcrate/internal/model"
)

// SavePlaylist stores an expanded playlist and all of its positions in one
// transaction. Re-expanding a playlist replaces its previous snapshot.
func (s *Store) SavePlaylist(ctx context.Context, p model.Playlist) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `INSERT INTO playlists(id, provider, source_id, canonical_url, title, author, artwork_url, track_count, complete, note, created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET title=excluded.title, author=excluded.author, artwork_url=excluded.artwork_url,
			track_count=excluded.track_count, complete=excluded.complete, note=excluded.note, canonical_url=excluded.canonical_url`,
		p.ID, p.Provider, p.SourceID, p.Canonical, p.Title, p.Author, p.ArtworkURL, p.Count, boolInt(p.Complete), p.Note, model.Now()); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM playlist_items WHERE playlist_id = ?`, p.ID); err != nil {
		return err
	}
	for _, e := range p.Entries {
		if _, err := tx.ExecContext(ctx, `INSERT INTO playlist_items(playlist_id, position, track_id, title, artist, duration_ms, url, available, reason)
			VALUES(?,?,?,?,?,?,?,?,?)`,
			p.ID, e.Position, e.Track.ID, e.Track.Title, e.Track.Artist, e.Track.DurationMs, e.Track.Canonical, boolInt(e.Available), e.Reason); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// GetPlaylist loads a stored playlist snapshot.
func (s *Store) GetPlaylist(ctx context.Context, id string) (*model.Playlist, error) {
	var p model.Playlist
	var complete int
	err := s.db.QueryRowContext(ctx, `SELECT id, provider, source_id, canonical_url, title, author, artwork_url, track_count, complete, note FROM playlists WHERE id = ?`, id).
		Scan(&p.ID, &p.Provider, &p.SourceID, &p.Canonical, &p.Title, &p.Author, &p.ArtworkURL, &p.Count, &complete, &p.Note)
	if err != nil {
		return nil, err
	}
	p.Complete = complete == 1
	rows, err := s.db.QueryContext(ctx, `SELECT position, track_id, title, artist, duration_ms, url, available, reason FROM playlist_items WHERE playlist_id = ? ORDER BY position ASC`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var e model.PlaylistEntry
		var available int
		if err := rows.Scan(&e.Position, &e.Track.ID, &e.Track.Title, &e.Track.Artist, &e.Track.DurationMs, &e.Track.Canonical, &available, &e.Reason); err != nil {
			return nil, err
		}
		e.Track.Provider = p.Provider
		e.Available = available == 1
		p.Entries = append(p.Entries, e)
	}
	return &p, rows.Err()
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
