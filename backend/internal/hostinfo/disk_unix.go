//go:build !windows

package hostinfo

import "golang.org/x/sys/unix"

// DiskStats gives the size of the disk holding path and the space left on it, in bytes.
func DiskStats(path string) (totalBytes, freeBytes int64, err error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return 0, 0, err
	}
	return int64(st.Blocks) * int64(st.Bsize), int64(st.Bavail) * int64(st.Bsize), nil
}
