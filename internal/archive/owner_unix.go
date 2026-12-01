//go:build !windows

package archive

import (
	"archive/tar"
	"os"
	"syscall"
)

func fillNumericOwner(fi os.FileInfo, hdr *tar.Header) {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && st != nil {
		hdr.Uid = int(st.Uid)
		hdr.Gid = int(st.Gid)
	}
}
