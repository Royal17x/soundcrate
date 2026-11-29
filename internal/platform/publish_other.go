//go:build !windows

package platform

import "os"

// PublishNewFile publishes a completed file without replacing an existing target.
func PublishNewFile(source, target string) error {
	if err := os.Link(source, target); err != nil {
		return err
	}
	_ = os.Remove(source)
	return nil
}
