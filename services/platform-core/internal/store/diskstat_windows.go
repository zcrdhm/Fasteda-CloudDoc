//go:build windows

package store

import "errors"

func DiskUsage(path string) (total, free int64, err error) {
	return 0, 0, errors.New("disk usage not supported on this platform")
}
