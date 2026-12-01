//go:build !windows

package engine

import "syscall"

func freeDiskMB(dir string) (int64, error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(dir, &stat); err != nil {
		return 0, err
	}
	freeBytes := stat.Bavail * uint64(stat.Bsize)
	return int64(freeBytes / (1024 * 1024)), nil
}
