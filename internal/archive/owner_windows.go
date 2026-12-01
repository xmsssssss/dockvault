//go:build windows

package archive

import (
	"archive/tar"
	"os"
)

func fillNumericOwner(_ os.FileInfo, _ *tar.Header) {}
