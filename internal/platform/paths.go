package platform

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

// AppPaths are the user-writable locations used by SoundCrate. Nothing is
// stored inside the repository or Program Files.
type AppPaths struct {
	DataDir  string
	DBPath   string
	TempDir  string
	LogDir   string
	LogPath  string
	ToolsDir string
	GTADir   string
}

// DefaultAppPaths builds the standard layout under %APPDATA%\SoundCrate.
func DefaultAppPaths() (AppPaths, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return AppPaths{}, fmt.Errorf("не удалось определить папку данных пользователя: %w", err)
	}
	data := filepath.Join(base, "SoundCrate")
	p := AppPaths{
		DataDir:  data,
		DBPath:   filepath.Join(data, "soundcrate.db"),
		TempDir:  filepath.Join(data, "tmp"),
		LogDir:   filepath.Join(data, "logs"),
		LogPath:  filepath.Join(data, "logs", "soundcrate.log"),
		ToolsDir: filepath.Join(data, "tools"),
		GTADir:   filepath.Join(data, "gta"),
	}
	for _, dir := range []string{p.DataDir, p.TempDir, p.LogDir, p.ToolsDir, p.GTADir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return AppPaths{}, fmt.Errorf("не удалось создать %s: %w", dir, err)
		}
	}
	return p, nil
}

var reservedNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true,
	"COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true,
	"LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

// SanitizeName makes a single Windows-safe path component. It never returns a
// path separator, a reserved device name or a component ending in a dot/space.
func SanitizeName(name string) string {
	var b strings.Builder
	for _, r := range name {
		switch {
		case r < 32 || r == 127:
			b.WriteRune('_')
		case strings.ContainsRune(`<>:"/\|?*`, r):
			b.WriteRune('_')
		default:
			b.WriteRune(r)
		}
	}
	out := strings.TrimSpace(b.String())
	out = strings.TrimRight(out, " .")
	out = collapseSpaces(out)
	if out == "" {
		out = "Без названия"
	}
	base := out
	if idx := strings.IndexByte(base, '.'); idx > 0 {
		base = base[:idx]
	}
	if reservedNames[strings.ToUpper(strings.TrimSpace(base))] {
		out = "_" + out
	}
	return out
}

func collapseSpaces(s string) string {
	var b strings.Builder
	space := false
	for _, r := range s {
		if unicode.IsSpace(r) {
			if !space {
				b.WriteRune(' ')
				space = true
			}
			continue
		}
		space = false
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

// TruncateRunes cuts a string to at most n runes without splitting a rune.
func TruncateRunes(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	runes := []rune(s)
	return strings.TrimRight(string(runes[:n]), " .")
}

// BuildFileName produces a readable, collision-resistant file name:
// "Artist - Title [shortid].ext". The short ID is derived from the stable
// provider identity, not from the title.
func BuildFileName(artist, title, shortID, ext string, maxRunes int) string {
	artist = strings.TrimSpace(artist)
	title = strings.TrimSpace(title)
	if title == "" {
		title = "Без названия"
	}
	base := title
	if artist != "" && !strings.EqualFold(artist, "unknown") && !strings.EqualFold(artist, "неизвестный исполнитель") {
		base = artist + " - " + title
	}
	shortID = strings.TrimSpace(shortID)
	if shortID != "" {
		if len(shortID) > 8 {
			shortID = shortID[:8]
		}
		suffix := " [" + shortID + "]"
		if maxRunes <= 0 {
			maxRunes = 120
		}
		base = TruncateRunes(base, maxRunes-len(suffix)) + suffix
	}
	base = SanitizeName(base)
	ext = strings.ToLower(strings.TrimSpace(ext))
	if ext == "" {
		ext = ".bin"
	}
	if !strings.HasPrefix(ext, ".") {
		ext = "." + ext
	}
	return base + ext
}

// UniquePath returns a path inside dir that does not exist yet. Collisions are
// resolved with " (2)", " (3)" ... without creating the file.
func UniquePath(dir, name string) (string, error) {
	if dir == "" {
		return "", errors.New("пустая папка назначения")
	}
	if strings.ContainsAny(name, `/\`) {
		return "", fmt.Errorf("недопустимое имя файла: %q", name)
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	candidate := filepath.Join(dir, name)
	for i := 2; i < 1000; i++ {
		if _, err := os.Lstat(candidate); errors.Is(err, os.ErrNotExist) {
			return candidate, nil
		} else if err != nil {
			return "", err
		}
		candidate = filepath.Join(dir, fmt.Sprintf("%s (%d)%s", stem, i, ext))
	}
	return "", fmt.Errorf("не удалось подобрать свободное имя для %q", name)
}

// PathWithin reports whether target is inside root (or equals it).
func PathWithin(root, target string) bool {
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	targetAbs, err := filepath.Abs(target)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(rootAbs, targetAbs)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// EnsureWritableDir verifies that dir exists (or creates it when create is
// true) and that a temporary file can be written inside it.
func EnsureWritableDir(dir string, create bool) error {
	if strings.TrimSpace(dir) == "" {
		return errors.New("папка не выбрана")
	}
	info, err := os.Stat(dir)
	if errors.Is(err, os.ErrNotExist) {
		if !create {
			return fmt.Errorf("папка %s не существует", dir)
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("не удалось создать папку: %w", err)
		}
	} else if err != nil {
		return fmt.Errorf("не удалось проверить папку: %w", err)
	} else if !info.IsDir() {
		return fmt.Errorf("%s не является папкой", dir)
	}
	f, err := os.CreateTemp(dir, ".soundcrate-write-test-*")
	if err != nil {
		return fmt.Errorf("нет прав на запись в %s: %w", dir, err)
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return nil
}

// AudioExtensions lists extensions SoundCrate accepts for import and direct
// downloads. MP3 is the only format guaranteed to be GTA Self Radio compatible.
var AudioExtensions = map[string]bool{
	".mp3": true, ".m4a": true, ".aac": true, ".flac": true, ".wav": true,
	".ogg": true, ".opus": true, ".wma": true, ".aiff": true, ".aif": true,
}

// IsAudioExt reports whether ext (with a leading dot, any case) is an accepted
// audio extension.
func IsAudioExt(ext string) bool {
	return AudioExtensions[strings.ToLower(ext)]
}

// AudioFilterPattern builds a Windows file dialog pattern for audio files.
func AudioFilterPattern() string {
	return "*.mp3;*.m4a;*.aac;*.flac;*.wav;*.ogg;*.opus;*.wma;*.aiff;*.aif"
}

// ShortID derives a short, stable identifier from a long identity string. It is
// used in file names so that two different tracks with the same title do not
// collide.
func ShortID(identity string) string {
	sum := sha256.Sum256([]byte(identity))
	return hex.EncodeToString(sum[:])[:8]
}
