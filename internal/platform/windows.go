//go:build windows

package platform

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// DocumentsDir returns the real Documents known folder, including redirected
// and OneDrive locations. It never concatenates the user name manually.
func DocumentsDir() (string, error) {
	p, err := windows.KnownFolderPath(windows.FOLDERID_Documents, windows.KF_FLAG_DEFAULT)
	if err != nil {
		return "", fmt.Errorf("не удалось получить папку «Документы»: %w", err)
	}
	return p, nil
}

// MusicDir returns the real Music known folder.
func MusicDir() (string, error) {
	p, err := windows.KnownFolderPath(windows.FOLDERID_Music, windows.KF_FLAG_DEFAULT)
	if err != nil {
		return "", fmt.Errorf("не удалось получить папку «Музыка»: %w", err)
	}
	return p, nil
}

// FreeSpace returns available bytes on the volume containing path.
func FreeSpace(path string) (int64, error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	var free, total, totalFree uint64
	if err := windows.GetDiskFreeSpaceEx(p, &free, &total, &totalFree); err != nil {
		return 0, err
	}
	return int64(free), nil
}

// IsReparsePoint reports whether path is a symlink, junction or other reparse
// point. SoundCrate refuses to delete through one.
func IsReparsePoint(path string) bool {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return true
	}
	attrs, err := windows.GetFileAttributes(p)
	if os.IsNotExist(err) {
		return false
	}
	if err != nil {
		return true
	}
	return attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
}

// OpenFolder opens a directory in Explorer. When selectFile is true the
// containing folder is opened with the file selected.
func OpenFolder(path string, selectFile bool) error {
	explorer := filepath.Join(os.Getenv("SystemRoot"), "explorer.exe")
	if _, err := os.Stat(explorer); err != nil {
		explorer = "explorer.exe"
	}
	var args []string
	if selectFile {
		args = []string{"/select," + path}
	} else {
		args = []string{path}
	}
	cmd := exec.Command(explorer, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Start()
}

// WebView2Version reads the installed Evergreen runtime version from the
// registry. An empty string means it was not found.
func WebView2Version() string {
	keys := []struct {
		root registry.Key
		path string
	}{
		{registry.LOCAL_MACHINE, `SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}`},
		{registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}`},
		{registry.CURRENT_USER, `SOFTWARE\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}`},
	}
	for _, k := range keys {
		key, err := registry.OpenKey(k.root, k.path, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		v, _, err := key.GetStringValue("pv")
		_ = key.Close()
		if err == nil && v != "" && v != "0.0.0.0" {
			return v
		}
	}
	return ""
}
