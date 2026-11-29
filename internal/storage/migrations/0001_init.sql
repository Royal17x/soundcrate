CREATE TABLE IF NOT EXISTS settings (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS tracks (
    id            TEXT PRIMARY KEY,
    provider      TEXT NOT NULL,
    source_id     TEXT NOT NULL,
    canonical_url TEXT NOT NULL,
    title         TEXT NOT NULL DEFAULT '',
    artist        TEXT NOT NULL DEFAULT '',
    album         TEXT NOT NULL DEFAULT '',
    artwork_url   TEXT NOT NULL DEFAULT '',
    duration_ms   INTEGER NOT NULL DEFAULT 0,
    created_at    TEXT NOT NULL,
    UNIQUE (provider, source_id)
);

CREATE TABLE IF NOT EXISTS playlists (
    id            TEXT PRIMARY KEY,
    provider      TEXT NOT NULL,
    source_id     TEXT NOT NULL,
    canonical_url TEXT NOT NULL,
    title         TEXT NOT NULL DEFAULT '',
    author        TEXT NOT NULL DEFAULT '',
    artwork_url   TEXT NOT NULL DEFAULT '',
    track_count   INTEGER NOT NULL DEFAULT 0,
    complete      INTEGER NOT NULL DEFAULT 0,
    note          TEXT NOT NULL DEFAULT '',
    created_at    TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS playlist_items (
    playlist_id TEXT NOT NULL REFERENCES playlists(id) ON DELETE CASCADE,
    position    INTEGER NOT NULL,
    track_id    TEXT NOT NULL DEFAULT '',
    title       TEXT NOT NULL DEFAULT '',
    artist      TEXT NOT NULL DEFAULT '',
    duration_ms INTEGER NOT NULL DEFAULT 0,
    url         TEXT NOT NULL DEFAULT '',
    available   INTEGER NOT NULL DEFAULT 1,
    reason      TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (playlist_id, position)
);

CREATE TABLE IF NOT EXISTS jobs (
    id              TEXT PRIMARY KEY,
    track_id        TEXT NOT NULL,
    provider        TEXT NOT NULL,
    source_url      TEXT NOT NULL,
    title           TEXT NOT NULL DEFAULT '',
    artist          TEXT NOT NULL DEFAULT '',
    album           TEXT NOT NULL DEFAULT '',
    playlist_id     TEXT NOT NULL DEFAULT '',
    playlist_title  TEXT NOT NULL DEFAULT '',
    position        INTEGER NOT NULL DEFAULT 0,
    state           TEXT NOT NULL,
    attempts        INTEGER NOT NULL DEFAULT 0,
    error           TEXT NOT NULL DEFAULT '',
    result_id       TEXT NOT NULL DEFAULT '',
    dest_dir        TEXT NOT NULL DEFAULT '',
    bytes_total     INTEGER NOT NULL DEFAULT 0,
    bytes_done      INTEGER NOT NULL DEFAULT 0,
    next_attempt_at TEXT NOT NULL DEFAULT '',
    created_at      TEXT NOT NULL,
    updated_at      TEXT NOT NULL,
    finished_at     TEXT NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS jobs_state_idx ON jobs(state, created_at);
CREATE INDEX IF NOT EXISTS jobs_track_idx ON jobs(track_id);

CREATE TABLE IF NOT EXISTS library_items (
    id             TEXT PRIMARY KEY,
    track_id       TEXT NOT NULL,
    title          TEXT NOT NULL DEFAULT '',
    artist         TEXT NOT NULL DEFAULT '',
    album          TEXT NOT NULL DEFAULT '',
    track_no       INTEGER NOT NULL DEFAULT 0,
    provider       TEXT NOT NULL DEFAULT '',
    source_url     TEXT NOT NULL DEFAULT '',
    artwork_url    TEXT NOT NULL DEFAULT '',
    path           TEXT NOT NULL,
    rel_path       TEXT NOT NULL DEFAULT '',
    format         TEXT NOT NULL DEFAULT '',
    codec          TEXT NOT NULL DEFAULT '',
    bitrate        INTEGER NOT NULL DEFAULT 0,
    duration_ms    INTEGER NOT NULL DEFAULT 0,
    size_bytes     INTEGER NOT NULL DEFAULT 0,
    sha256         TEXT NOT NULL DEFAULT '',
    source_kind    TEXT NOT NULL DEFAULT '',
    added_at       TEXT NOT NULL,
    gta_exported_at TEXT NOT NULL DEFAULT ''
);

CREATE UNIQUE INDEX IF NOT EXISTS library_path_idx ON library_items(path);
CREATE INDEX IF NOT EXISTS library_track_idx ON library_items(track_id);
CREATE INDEX IF NOT EXISTS library_added_idx ON library_items(added_at);

CREATE TABLE IF NOT EXISTS gta_exports (
    id          TEXT PRIMARY KEY,
    library_id  TEXT NOT NULL,
    track_id    TEXT NOT NULL,
    profile     TEXT NOT NULL,
    target_dir  TEXT NOT NULL,
    file_name   TEXT NOT NULL,
    sha256      TEXT NOT NULL,
    size_bytes  INTEGER NOT NULL,
    exported_at TEXT NOT NULL,
    updated_at  TEXT NOT NULL,
    UNIQUE (library_id, profile)
);
