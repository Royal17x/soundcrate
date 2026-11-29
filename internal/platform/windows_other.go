//go:build !windows

package platform

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

// DocumentsDir returns the XDG documents directory on non-Windows systems.
func DocumentsDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Documents"), nil
}

// MusicDir returns the XDG music directory on non-Windows systems.
func MusicDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Music"), nil
}

// FreeSpace returns available bytes; the portable fallback returns a large
// value because statfs is platform-specific.
func FreeSpace(path string) (int64, error) { return 1 << 40, nil }

// IsReparsePoint reports whether path is a symlink.
func IsReparsePoint(path string) bool {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return false
	}
	if err != nil {
		return true
	}
	return info.Mode()&os.ModeSymlink != 0
}

// OpenFolder opens a directory using the platform opener.
func OpenFolder(path string, selectFile bool) error {
	cmd := exec.Command("xdg-open", path)
	return cmd.Start()
}

// WebView2Version is Windows-only.
func WebView2Version() string { return "" }

var _ = fmt.Sprintf
