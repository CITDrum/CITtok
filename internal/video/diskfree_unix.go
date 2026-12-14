//go:build !windows

package video

import "golang.org/x/sys/unix"

// FreeBytes returns the free space available to this process on dir's disk.
func FreeBytes(dir string) (uint64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return 0, err
	}
	return st.Bavail * uint64(st.Bsize), nil
}
