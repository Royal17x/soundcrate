// Package model contains the data types shared by the SoundCrate backend and
// its Wails bridge. It intentionally has no dependencies on infrastructure.
package model

import "time"

// Provider identifiers. The identity of a track is Provider + SourceID, never
// its title.
const (
	ProviderSoundCloud = "soundcloud"
	ProviderDirect     = "direct"
	ProviderLocal      = "local"
)

// JobState is the persisted lifecycle state of a download job.
type JobState string

const (
	JobQueued      JobState = "queued"
	JobResolving   JobState = "resolving"
	JobDownloading JobState = "downloading"
	JobConverting  JobState = "converting"
	JobCompleted   JobState = "completed"
	JobFailed      JobState = "failed"
	JobCanceled    JobState = "canceled"
	JobInterrupted JobState = "interrupted"
)

// Terminal reports whether the state is final.
func (s JobState) Terminal() bool {
	switch s {
	case JobCompleted, JobFailed, JobCanceled:
		return true
	default:
		return false
	}
}

// Active reports whether the job currently occupies a worker slot.
func (s JobState) Active() bool {
	switch s {
	case JobResolving, JobDownloading, JobConverting:
		return true
	default:
		return false
	}
}

// SourceKind describes what an analyzed link points to.
type SourceKind string

const (
	KindTrack    SourceKind = "track"
	KindPlaylist SourceKind = "playlist"
	KindDirect   SourceKind = "direct"
)

// Track is a logical piece of audio. ID is stable: provider + ":" + source ID.
type Track struct {
	ID          string `json:"id"`
	Provider    string `json:"provider"`
	SourceID    string `json:"sourceId"`
	Canonical   string `json:"canonical"`
	Title       string `json:"title"`
	Artist      string `json:"artist"`
	Album       string `json:"album"`
	ArtworkURL  string `json:"artworkUrl"`
	DurationMs  int64  `json:"durationMs"`
	TrackNumber int    `json:"trackNumber"`
}

// PlaylistEntry is one position of a playlist. Unavailable entries are kept so
// the user sees them with a reason instead of silently losing them.
type PlaylistEntry struct {
	Position   int    `json:"position"`
	Track      Track  `json:"track"`
	Available  bool   `json:"available"`
	Reason     string `json:"reason"`
	SourceNote string `json:"sourceNote"`
}

// Playlist is the result of expanding a playlist link once.
type Playlist struct {
	ID         string          `json:"id"`
	Provider   string          `json:"provider"`
	SourceID   string          `json:"sourceId"`
	Canonical  string          `json:"canonical"`
	Title      string          `json:"title"`
	Author     string          `json:"author"`
	ArtworkURL string          `json:"artworkUrl"`
	Count      int             `json:"count"`
	Complete   bool            `json:"complete"`
	Note       string          `json:"note"`
	Entries    []PlaylistEntry `json:"entries"`
}

// Analysis is returned to the UI after checking a link.
type Analysis struct {
	Kind        SourceKind `json:"kind"`
	URL         string     `json:"url"`
	Track       *Track     `json:"track,omitempty"`
	Playlist    *Playlist  `json:"playlist,omitempty"`
	Note        string     `json:"note"`
	DirectHint  string     `json:"directHint"`
	SourceLabel string     `json:"sourceLabel"`
}

// Job is the persisted download task.
type Job struct {
	ID            string   `json:"id"`
	TrackID       string   `json:"trackId"`
	Provider      string   `json:"provider"`
	SourceURL     string   `json:"sourceUrl"`
	Title         string   `json:"title"`
	Artist        string   `json:"artist"`
	Album         string   `json:"album"`
	PlaylistID    string   `json:"playlistId"`
	PlaylistTitle string   `json:"playlistTitle"`
	Position      int      `json:"position"`
	State         JobState `json:"state"`
	Attempts      int      `json:"attempts"`
	Error         string   `json:"error"`
	ResultID      string   `json:"resultId"`
	DestDir       string   `json:"destDir"`
	BytesTotal    int64    `json:"bytesTotal"`
	BytesDone     int64    `json:"bytesDone"`
	SpeedBPS      int64    `json:"speedBps"`
	ETASeconds    int64    `json:"etaSeconds"`
	NextAttemptAt string   `json:"nextAttemptAt"`
	CreatedAt     string   `json:"createdAt"`
	UpdatedAt     string   `json:"updatedAt"`
	FinishedAt    string   `json:"finishedAt"`
}

// JobView adds transient UI-only fields.
type JobView struct {
	Job
	Indeterminate bool `json:"indeterminate"`
}

// LibraryItem is a downloaded (or imported) file tracked by SoundCrate.
type LibraryItem struct {
	ID          string `json:"id"`
	TrackID     string `json:"trackId"`
	Title       string `json:"title"`
	Artist      string `json:"artist"`
	Album       string `json:"album"`
	TrackNumber int    `json:"trackNumber"`
	Provider    string `json:"provider"`
	SourceURL   string `json:"sourceUrl"`
	ArtworkURL  string `json:"artworkUrl"`
	Path        string `json:"path"`
	Format      string `json:"format"`
	Codec       string `json:"codec"`
	Bitrate     int64  `json:"bitrate"`
	DurationMs  int64  `json:"durationMs"`
	SizeBytes   int64  `json:"sizeBytes"`
	SHA256      string `json:"sha256"`
	SourceKind  string `json:"sourceKind"`
	AddedAt     string `json:"addedAt"`
	GTAExported string `json:"gtaExported"`
}

// QueueSummary is the aggregate state of the queue.
type QueueSummary struct {
	Queued      int  `json:"queued"`
	Active      int  `json:"active"`
	Completed   int  `json:"completed"`
	Failed      int  `json:"failed"`
	Canceled    int  `json:"canceled"`
	Interrupted int  `json:"interrupted"`
	Paused      bool `json:"paused"`
	Parallelism int  `json:"parallelism"`
}

// Settings is the persisted application configuration.
type Settings struct {
	DownloadDir        string `json:"downloadDir"`
	Parallelism        int    `json:"parallelism"`
	ConvertParallelism int    `json:"convertParallelism"`
	Theme              string `json:"theme"`
	YTDLPPath          string `json:"ytdlpPath"`
	FFmpegPath         string `json:"ffmpegPath"`
	FFprobePath        string `json:"ffprobePath"`
	GTAProfile         string `json:"gtaProfile"`
	GTATargetDir       string `json:"gtaTargetDir"`
	GTAOnboardingDone  bool   `json:"gtaOnboardingDone"`
	MaxFileMB          int    `json:"maxFileMb"`
}

// DefaultSettings returns safe defaults for a first run.
func DefaultSettings() Settings {
	return Settings{
		Parallelism:        2,
		ConvertParallelism: 1,
		Theme:              "dark",
		MaxFileMB:          1024,
	}
}

// ToolInfo describes one external executable.
type ToolInfo struct {
	Name       string `json:"name"`
	Label      string `json:"label"`
	Path       string `json:"path"`
	Version    string `json:"version"`
	OK         bool   `json:"ok"`
	Error      string `json:"error"`
	Source     string `json:"source"`
	Required   bool   `json:"required"`
	FixHint    string `json:"fixHint"`
	Bundled    bool   `json:"bundled"`
	LicenseURL string `json:"licenseUrl"`
}

// Diagnostics is the tool + environment report shown in settings.
type Diagnostics struct {
	Tools       []ToolInfo `json:"tools"`
	AppVersion  string     `json:"appVersion"`
	GoVersion   string     `json:"goVersion"`
	DataDir     string     `json:"dataDir"`
	LogPath     string     `json:"logPath"`
	DBPath      string     `json:"dbPath"`
	OS          string     `json:"os"`
	WebView2    string     `json:"webview2"`
	FreeSpaceMB int64      `json:"freeSpaceMb"`
	DownloadDir string     `json:"downloadDir"`
	CheckedAt   string     `json:"checkedAt"`
}

// GTAProfile describes a possible Self Radio music folder.
type GTAProfile struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	Path      string `json:"path"`
	Exists    bool   `json:"exists"`
	Writable  bool   `json:"writable"`
	Documents string `json:"documents"`
	Verified  bool   `json:"verified"`
	Note      string `json:"note"`
}

// GTAState is the integration status shown in settings.
type GTAState struct {
	Profiles       []GTAProfile `json:"profiles"`
	SelectedID     string       `json:"selectedId"`
	SelectedPath   string       `json:"selectedPath"`
	TargetReady    bool         `json:"targetReady"`
	TargetWritable bool         `json:"targetWritable"`
	ExportedCount  int          `json:"exportedCount"`
	LastExportAt   string       `json:"lastExportAt"`
	LastResult     string       `json:"lastResult"`
	Onboarding     bool         `json:"onboarding"`
	DocumentsDir   string       `json:"documentsDir"`
	Note           string       `json:"note"`
}

// ExportRequest asks for one or more library items to be exported.
type ExportRequest struct {
	LibraryIDs []string `json:"libraryIds"`
	CreateDir  bool     `json:"createDir"`
}

// ExportResult is the outcome of a GTA export.
type ExportResult struct {
	Exported  int      `json:"exported"`
	Skipped   int      `json:"skipped"`
	Conflicts int      `json:"conflicts"`
	Failed    int      `json:"failed"`
	Dir       string   `json:"dir"`
	Messages  []string `json:"messages"`
	FirstRun  bool     `json:"firstRun"`
}

// EnqueueRequest asks the queue to add tracks.
type EnqueueRequest struct {
	Tracks          []Track `json:"tracks"`
	PlaylistID      string  `json:"playlistId"`
	PlaylistTitle   string  `json:"playlistTitle"`
	DestDir         string  `json:"destDir"`
	DuplicatePolicy string  `json:"duplicatePolicy"` // skip | version
	SourceKind      string  `json:"sourceKind"`
}

// EnqueueResult reports what happened when adding work.
type EnqueueResult struct {
	Added      int      `json:"added"`
	Skipped    int      `json:"skipped"`
	Duplicates []string `json:"duplicates"`
	JobIDs     []string `json:"jobIds"`
	Message    string   `json:"message"`
}

// LocalImport is a local file selected for import.
type LocalImport struct {
	Path  string `json:"path"`
	Title string `json:"title"`
}

// DuplicateInfo is a track that already exists in the library.
type DuplicateInfo struct {
	TrackID string `json:"trackId"`
	Title   string `json:"title"`
	Count   int    `json:"count"`
}

// Bootstrap is the initial payload for the UI.
type Bootstrap struct {
	Version   string       `json:"version"`
	Settings  Settings     `json:"settings"`
	Tools     []ToolInfo   `json:"tools"`
	Queue     QueueSummary `json:"queue"`
	Library   int          `json:"library"`
	GTA       GTAState     `json:"gta"`
	DataDir   string       `json:"dataDir"`
	StartedAt string       `json:"startedAt"`
}

// Toast is emitted to the UI for non-blocking feedback.
type Toast struct {
	Kind    string `json:"kind"` // info | success | warning | error
	Message string `json:"message"`
}

// Now returns an RFC3339 UTC timestamp used across persisted rows.
func Now() string {
	return time.Now().UTC().Format(time.RFC3339)
}
