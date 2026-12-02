// Package rootfs pins caller-owned rootfs directories and prepares child mounts.
package rootfs

import "os"

// Resource pins and locks a caller-owned rootfs until the child is reaped.
type Resource struct {
	Source *os.File
}

// Close releases the source lock without deleting any caller-owned files.
// The caller must first terminate and reap the namespace child.
func (r *Resource) Close() error {
	var result error
	if r.Source != nil {
		result = r.Source.Close()
		r.Source = nil
	}
	return result
}
