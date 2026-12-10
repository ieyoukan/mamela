//go:build !linux && !darwin

package k3sexisting

import "errors"

// statDisk cannot tell the free space here: an upgrade is refused.
func statDisk(string) (avail, total int64, err error) {
	return 0, 0, errors.New("the free space cannot be read on this system")
}
