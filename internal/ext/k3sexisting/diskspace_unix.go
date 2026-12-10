//go:build linux || darwin

package k3sexisting

import "golang.org/x/sys/unix"

// statDisk is how many bytes of the file system of dir may still be written, and its size.
func statDisk(dir string) (avail, total int64, err error) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return 0, 0, err
	}
	return int64(st.Bavail) * int64(st.Bsize), int64(st.Blocks) * int64(st.Bsize), nil
}
