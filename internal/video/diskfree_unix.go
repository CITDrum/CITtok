//go:build !windows

package video

import "golang.org/x/sys/unix"

// DiskSpace returns the free space available to this process and the total
// size of dir's disk, in bytes.
func DiskSpace(dir string) (free, total uint64, err error) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return 0, 0, err
	}
	return st.Bavail * uint64(st.Bsize), st.Blocks * uint64(st.Bsize), nil
}

// FreeBytes returns the free space available to this process on dir's disk.
func FreeBytes(dir string) (uint64, error) {
	free, _, err := DiskSpace(dir)
	return free, err
}
