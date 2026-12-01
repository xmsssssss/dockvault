package archive

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/klauspost/compress/zstd"
)

func openTarReader(archivePath, compression string) (*tar.Reader, func(), error) {
	f, err := os.Open(archivePath)
	if err != nil {
		return nil, nil, err
	}

	comp := strings.ToLower(compression)
	if comp == "" {
		if strings.HasSuffix(strings.ToLower(archivePath), ".gz") || strings.HasSuffix(strings.ToLower(archivePath), ".tgz") {
			comp = "gzip"
		} else {
			comp = "zstd"
		}
	}

	switch comp {
	case "gzip", "gz":
		gr, err := gzip.NewReader(f)
		if err != nil {
			_ = f.Close()
			return nil, nil, err
		}
		return tar.NewReader(gr), func() {
			_ = gr.Close()
			_ = f.Close()
		}, nil
	default:
		zr, err := zstd.NewReader(f)
		if err != nil {
			_ = f.Close()
			return nil, nil, err
		}
		return tar.NewReader(zr), func() {
			zr.Close()
			_ = f.Close()
		}, nil
	}
}

// VerifyArchive walks the entire compressed tar stream to verify integrity and return entry count & bytes.
func VerifyArchive(archivePath, compression string) (int, int64, error) {
	tr, closeFn, err := openTarReader(archivePath, compression)
	if err != nil {
		return 0, 0, err
	}
	defer closeFn()

	var count int
	var totalBytes int64
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return count, totalBytes, err
		}
		count++
		if hdr.Typeflag == tar.TypeReg {
			n, err := io.Copy(io.Discard, tr)
			if err != nil {
				return count, totalBytes, err
			}
			totalBytes += n
		}
	}
	return count, totalBytes, nil
}

// IndexArchive walks a compressed tar archive, returning up to 5000 entries and _meta/compose-reference.yaml if present.
func IndexArchive(archivePath, compression string) ([]FileEntry, string, error) {
	tr, closeFn, err := openTarReader(archivePath, compression)
	if err != nil {
		return nil, "", err
	}
	defer closeFn()

	var entries []FileEntry
	var composeYAML string
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return entries, composeYAML, err
		}
		name := strings.Trim(filepath.ToSlash(hdr.Name), "/")
		if name == "_meta/compose-reference.yaml" && hdr.Typeflag == tar.TypeReg {
			b, _ := io.ReadAll(io.LimitReader(tr, 2*1024*1024))
			composeYAML = string(b)
		}
		if len(entries) < 5000 {
			entries = append(entries, FileEntry{
				Path:    name,
				Size:    hdr.Size,
				IsDir:   hdr.Typeflag == tar.TypeDir,
				ModTime: hdr.ModTime.Unix(),
			})
		}
	}
	return entries, composeYAML, nil
}

// ExtractSingleFile streams a single archived file matching targetPath into dst.
func ExtractSingleFile(archivePath, compression, targetPath string, dst io.Writer) (int64, error) {
	tr, closeFn, err := openTarReader(archivePath, compression)
	if err != nil {
		return 0, err
	}
	defer closeFn()

	want := strings.Trim(filepath.ToSlash(targetPath), "/")
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return 0, err
		}
		name := strings.Trim(filepath.ToSlash(hdr.Name), "/")
		if name == want && hdr.Typeflag == tar.TypeReg {
			return io.Copy(dst, tr)
		}
	}
	return 0, fmt.Errorf("file %q not found in archive", targetPath)
}

// ExtractSubtreeToTar extracts entries under unitPrefix (e.g. "units/app_data") into a plain .tar file
// with the prefix stripped so it can be restored cleanly at root.
func ExtractSubtreeToTar(archivePath, compression, unitPrefix, destTarPath string) (int, error) {
	tr, closeFn, err := openTarReader(archivePath, compression)
	if err != nil {
		return 0, err
	}
	defer closeFn()

	out, err := os.Create(destTarPath)
	if err != nil {
		return 0, err
	}
	defer out.Close()

	tw := tar.NewWriter(out)
	defer tw.Close()

	prefix := strings.Trim(filepath.ToSlash(unitPrefix), "/")
	matched := 0
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return matched, err
		}
		cleanName := strings.Trim(filepath.ToSlash(hdr.Name), "/")
		var rel string
		if cleanName == prefix {
			if hdr.Typeflag == tar.TypeReg {
				rel = filepath.Base(cleanName)
			} else {
				continue
			}
		} else if strings.HasPrefix(cleanName, prefix+"/") {
			rel = strings.TrimPrefix(cleanName, prefix+"/")
		} else {
			continue
		}
		if rel == "" {
			continue
		}

		newHdr := *hdr
		newHdr.Name = rel
		if hdr.Typeflag == tar.TypeDir && !strings.HasSuffix(newHdr.Name, "/") {
			newHdr.Name += "/"
		}
		if err := tw.WriteHeader(&newHdr); err != nil {
			return matched, err
		}
		if hdr.Typeflag == tar.TypeReg {
			if _, err := io.Copy(tw, tr); err != nil {
				return matched, err
			}
		}
		matched++
	}
	if matched == 0 {
		return 0, fmt.Errorf("no files matched prefix %q in archive", unitPrefix)
	}
	return matched, nil
}

// ExtractSubtreeToDir extracts entries under unitPrefix directly into a local directory safely (preventing path traversal).
func ExtractSubtreeToDir(archivePath, compression, unitPrefix, destDir string, cleanFirst bool) (int, error) {
	if cleanFirst {
		entries, err := os.ReadDir(destDir)
		if err == nil {
			for _, e := range entries {
				_ = os.RemoveAll(filepath.Join(destDir, e.Name()))
			}
		}
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return 0, err
	}

	tr, closeFn, err := openTarReader(archivePath, compression)
	if err != nil {
		return 0, err
	}
	defer closeFn()

	prefix := strings.Trim(filepath.ToSlash(unitPrefix), "/")
	cleanDest := filepath.Clean(destDir)
	count := 0

	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return count, err
		}
		cleanName := strings.Trim(filepath.ToSlash(hdr.Name), "/")
		var rel string
		if cleanName == prefix && hdr.Typeflag == tar.TypeReg {
			rel = filepath.Base(cleanName)
		} else if strings.HasPrefix(cleanName, prefix+"/") {
			rel = strings.TrimPrefix(cleanName, prefix+"/")
		} else {
			continue
		}
		if rel == "" {
			continue
		}

		targetPath := filepath.Join(cleanDest, filepath.FromSlash(rel))
		if !strings.HasPrefix(targetPath, cleanDest+string(filepath.Separator)) && targetPath != cleanDest {
			return count, fmt.Errorf("illegal path traversal in archive: %s", rel)
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(targetPath, os.FileMode(hdr.Mode)&0o777); err != nil {
				return count, err
			}
		case tar.TypeSymlink:
			_ = os.MkdirAll(filepath.Dir(targetPath), 0o755)
			_ = os.Remove(targetPath)
			_ = os.Symlink(hdr.Linkname, targetPath)
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
				return count, err
			}
			out, err := os.OpenFile(targetPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(hdr.Mode)&0o777)
			if err != nil {
				return count, err
			}
			_, copyErr := io.Copy(out, tr)
			_ = out.Close()
			if copyErr != nil {
				return count, copyErr
			}
		}
		count++
	}
	return count, nil
}
