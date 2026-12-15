//go:build windows

package video

import "golang.org/x/sys/windows"

// DiskSpace returns the free space available to this process and the total
// size of dir's disk, in bytes.
func DiskSpace(dir string) (free, total uint64, err error) {
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return 0, 0, err
	}
	if err := windows.GetDiskFreeSpaceEx(p, &free, &total, nil); err != nil {
		return 0, 0, err
	}
	return free, total, nil
}

// FreeBytes returns the free space available to this process on dir's disk.
func FreeBytes(dir string) (uint64, error) {
	free, _, err := DiskSpace(dir)
	return free, err
}
