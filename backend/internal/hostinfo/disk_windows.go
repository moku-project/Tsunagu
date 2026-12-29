//go:build windows

package hostinfo

import "golang.org/x/sys/windows"

// DiskStats gives the size of the disk holding path and the space left on it, in bytes.
func DiskStats(path string) (totalBytes, freeBytes int64, err error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, 0, err
	}
	var freeAvail, total, totalFree uint64
	if err := windows.GetDiskFreeSpaceEx(p, &freeAvail, &total, &totalFree); err != nil {
		return 0, 0, err
	}
	return int64(total), int64(freeAvail), nil
}
