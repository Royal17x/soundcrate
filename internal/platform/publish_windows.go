//go:build windows

package platform

import "golang.org/x/sys/windows"

// PublishNewFile moves a completed file without replacing an existing target.
func PublishNewFile(source, target string) error {
	from, err := windows.UTF16PtrFromString(source)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(from, to, 0)
}
