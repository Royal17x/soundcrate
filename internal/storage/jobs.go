package storage

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"soundcrate/internal/model"
)

const jobColumns = `id, track_id, provider, source_url, title, artist, album, playlist_id,
	playlist_title, position, state, attempts, error, result_id, dest_dir, bytes_total,
	bytes_done, next_attempt_at, created_at, updated_at, finished_at`

func scanJob(sc interface{ Scan(...any) error }) (model.Job, error) {
	var j model.Job
	err := sc.Scan(&j.ID, &j.TrackID, &j.Provider, &j.SourceURL, &j.Title, &j.Artist,
		&j.Album, &j.PlaylistID, &j.PlaylistTitle, &j.Position, &j.State, &j.Attempts,
		&j.Error, &j.ResultID, &j.DestDir, &j.BytesTotal, &j.BytesDone,
		&j.NextAttemptAt, &j.CreatedAt, &j.UpdatedAt, &j.FinishedAt)
	return j, err
}

// InsertJob persists a new queued job. Jobs with the same ID are ignored.
func (s *Store) InsertJob(ctx context.Context, j model.Job) error {
	now := model.Now()
	if j.CreatedAt == "" {
		j.CreatedAt = now
	}
	if j.UpdatedAt == "" {
		j.UpdatedAt = now
	}
	if j.State == "" {
		j.State = model.JobQueued
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO jobs(`+jobColumns+`)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO NOTHING`,
		j.ID, j.TrackID, j.Provider, j.SourceURL, j.Title, j.Artist, j.Album,
		j.PlaylistID, j.PlaylistTitle, j.Position, j.State, j.Attempts, j.Error,
		j.ResultID, j.DestDir, j.BytesTotal, j.BytesDone, j.NextAttemptAt,
		j.CreatedAt, j.UpdatedAt, j.FinishedAt)
	return err
}

// GetJob loads one job.
func (s *Store) GetJob(ctx context.Context, id string) (model.Job, error) {
	return scanJob(s.db.QueryRowContext(ctx, `SELECT `+jobColumns+` FROM jobs WHERE id = ?`, id))
}

// ListJobs returns jobs ordered newest first.
func (s *Store) ListJobs(ctx context.Context, limit int) ([]model.Job, error) {
	if limit <= 0 || limit > 2000 {
		limit = 500
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+jobColumns+` FROM jobs ORDER BY created_at DESC, rowid DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]model.Job, 0, limit)
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// NextQueued returns the oldest queued job that is due for an attempt.
func (s *Store) NextQueued(ctx context.Context) (*model.Job, error) {
	now := model.Now()
	row := s.db.QueryRowContext(ctx, `SELECT `+jobColumns+` FROM jobs
		WHERE state = ? AND (next_attempt_at = '' OR next_attempt_at <= ?)
		ORDER BY created_at ASC, rowid ASC LIMIT 1`, model.JobQueued, now)
	j, err := scanJob(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &j, nil
}

// UpdateJobState persists a state transition.
func (s *Store) UpdateJobState(ctx context.Context, id string, state model.JobState, errText string) error {
	now := model.Now()
	finished := ""
	if state.Terminal() {
		finished = now
	}
	_, err := s.db.ExecContext(ctx, `UPDATE jobs SET state = ?, error = ?, updated_at = ?, finished_at = ? WHERE id = ?`,
		state, errText, now, finished, id)
	return err
}

// UpdateJobProgress stores byte counters without touching the state.
func (s *Store) UpdateJobProgress(ctx context.Context, id string, done, total int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE jobs SET bytes_done = ?, bytes_total = ?, updated_at = ? WHERE id = ?`,
		done, total, model.Now(), id)
	return err
}

// ScheduleRetry puts a job back in the queue with a delay.
func (s *Store) ScheduleRetry(ctx context.Context, id string, attempts int, errText string, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE jobs SET state = ?, attempts = ?, error = ?, next_attempt_at = ?, updated_at = ?, finished_at = '' WHERE id = ?`,
		model.JobQueued, attempts, errText, at.UTC().Format(time.RFC3339), model.Now(), id)
	return err
}

// FinishJob records a terminal state and the resulting library item.
func (s *Store) FinishJob(ctx context.Context, id string, state model.JobState, errText, resultID string) error {
	now := model.Now()
	_, err := s.db.ExecContext(ctx, `UPDATE jobs SET state = ?, error = ?, result_id = ?, updated_at = ?, finished_at = ? WHERE id = ?`,
		state, errText, resultID, now, now, id)
	return err
}

// RequeueJob resets a finished job so it can run again.
func (s *Store) RequeueJob(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE jobs SET state = ?, error = '', next_attempt_at = '', finished_at = '', updated_at = ? WHERE id = ?`,
		model.JobQueued, model.Now(), id)
	return err
}

// RequeueFailed requeues every failed, canceled or interrupted job.
func (s *Store) RequeueFailed(ctx context.Context) (int, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE jobs SET state = ?, error = '', next_attempt_at = '', finished_at = '', updated_at = ?
		WHERE state IN (?, ?, ?)`, model.JobQueued, model.Now(), model.JobFailed, model.JobCanceled, model.JobInterrupted)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// MarkInterrupted converts jobs that were actively running when the previous
// process ended. Queued jobs stay queued and resume automatically.
func (s *Store) MarkInterrupted(ctx context.Context) (int, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE jobs SET state = ?, error = ?, updated_at = ?
		WHERE state IN (?, ?, ?)`, model.JobInterrupted, "Загрузка была прервана закрытием приложения", model.Now(),
		model.JobResolving, model.JobDownloading, model.JobConverting)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// ClaimJob atomically moves a queued job into a running state. It returns false
// when another worker already claimed it.
func (s *Store) ClaimJob(ctx context.Context, id string, state model.JobState) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE jobs SET state = ?, error = '', updated_at = ? WHERE id = ? AND state = ?`,
		state, model.Now(), id, model.JobQueued)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// CancelQueuedJob cancels a job that has not started yet.
func (s *Store) CancelQueuedJob(ctx context.Context, id string) (bool, error) {
	now := model.Now()
	res, err := s.db.ExecContext(ctx, `UPDATE jobs SET state = ?, error = ?, updated_at = ?, finished_at = ?
		WHERE id = ? AND state = ?`, model.JobCanceled, "Отменено пользователем", now, now, id, model.JobQueued)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// ClearFinished removes completed, failed, canceled and interrupted jobs.
func (s *Store) ClearFinished(ctx context.Context) (int, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM jobs WHERE state IN (?, ?, ?, ?)`,
		model.JobCompleted, model.JobFailed, model.JobCanceled, model.JobInterrupted)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// QueueSummary counts jobs by state.
func (s *Store) QueueSummary(ctx context.Context) (model.QueueSummary, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT state, COUNT(*) FROM jobs GROUP BY state`)
	if err != nil {
		return model.QueueSummary{}, err
	}
	defer rows.Close()
	var sum model.QueueSummary
	for rows.Next() {
		var state string
		var n int
		if err := rows.Scan(&state, &n); err != nil {
			return sum, err
		}
		switch model.JobState(state) {
		case model.JobQueued:
			sum.Queued = n
		case model.JobResolving, model.JobDownloading, model.JobConverting:
			sum.Active += n
		case model.JobCompleted:
			sum.Completed = n
		case model.JobFailed:
			sum.Failed = n
		case model.JobCanceled:
			sum.Canceled = n
		case model.JobInterrupted:
			sum.Interrupted = n
		}
	}
	return sum, rows.Err()
}

// ActiveJobCount returns the number of jobs occupying a worker slot.
func (s *Store) ActiveJobCount(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM jobs WHERE state IN (?, ?, ?)`,
		model.JobResolving, model.JobDownloading, model.JobConverting).Scan(&n)
	return n, err
}

// JobIDsForTrack returns job IDs for a track in a given playlist (or globally
// when playlistID is empty).
func (s *Store) JobIDsForTrack(ctx context.Context, trackID, playlistID string) ([]string, error) {
	q := `SELECT id FROM jobs WHERE track_id = ?`
	args := []any{trackID}
	if playlistID != "" {
		q += ` AND playlist_id = ?`
		args = append(args, playlistID)
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// EnsureJobUnique is a helper for tests and callers that need a readable error.
func (s *Store) EnsureJobUnique(ctx context.Context, id string) error {
	var existing string
	err := s.db.QueryRowContext(ctx, `SELECT id FROM jobs WHERE id = ?`, id).Scan(&existing)
	if err == nil {
		return fmt.Errorf("job %s already exists", id)
	}
	if err == sql.ErrNoRows {
		return nil
	}
	return err
}

// LibraryTrackIDs returns a set of track IDs that already have library rows.
func (s *Store) LibraryTrackIDs(ctx context.Context, trackIDs []string) (map[string]int, error) {
	out := map[string]int{}
	if len(trackIDs) == 0 {
		return out, nil
	}
	placeholders := make([]string, len(trackIDs))
	args := make([]any, len(trackIDs))
	for i, id := range trackIDs {
		placeholders[i] = "?"
		args[i] = id
	}
	rows, err := s.db.QueryContext(ctx, `SELECT track_id, COUNT(*) FROM library_items WHERE track_id IN (`+strings.Join(placeholders, ",")+`) GROUP BY track_id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

// ActiveTrackIDs returns track IDs that already have a queued or running job.
func (s *Store) ActiveTrackIDs(ctx context.Context, trackIDs []string) (map[string]int, error) {
	out := map[string]int{}
	if len(trackIDs) == 0 {
		return out, nil
	}
	placeholders := make([]string, len(trackIDs))
	args := make([]any, 0, len(trackIDs)+4)
	for i, id := range trackIDs {
		placeholders[i] = "?"
		args = append(args, id)
	}
	args = append(args, model.JobQueued, model.JobResolving, model.JobDownloading, model.JobConverting)
	rows, err := s.db.QueryContext(ctx, `SELECT track_id, COUNT(*) FROM jobs
		WHERE track_id IN (`+strings.Join(placeholders, ",")+`)
		AND state IN (?, ?, ?, ?) GROUP BY track_id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}
