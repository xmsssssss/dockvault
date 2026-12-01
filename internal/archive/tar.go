package archive

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"
)

// SourceSpec describes a file or directory tree to include in the archive under Prefix.
type SourceSpec struct {
	Prefix          string // e.g. "units/app_data"
	SourcePath      string
	ExcludePatterns []string
}

// FileEntry represents one archived item stored in the index for UI browsing.
type FileEntry struct {
	Path    string `json:"path"`
	Size    int64  `json:"size"`
	IsDir   bool   `json:"is_dir"`
	ModTime int64  `json:"mod_time"`
}

// PackResult summarizes a completed archive build.
type PackResult struct {
	OriginalSize int64
	ArchiveSize  int64
	FileCount    int
	Fingerprint  string
	Index        []FileEntry
}

// ComputeFingerprint walks sources and computes a deterministic metadata hash without packing.
func ComputeFingerprint(sources []SourceSpec) (string, error) {
	var records []string
	for _, src := range sources {
		info, err := os.Stat(src.SourcePath)
		if err != nil {
			return "", err
		}
		if !info.IsDir() {
			records = append(records, fmt.Sprintf("%s|%d|%d", src.Prefix, info.Size(), info.ModTime().UnixNano()))
			continue
		}
		err = filepath.WalkDir(src.SourcePath, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			rel, err := filepath.Rel(src.SourcePath, p)
			if err != nil {
				return err
			}
			relSlash := filepath.ToSlash(rel)
			if relSlash == "." {
				return nil
			}
			if MatchesExclude(relSlash, d.IsDir(), src.ExcludePatterns) {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			fi, err := d.Info()
			if err != nil {
				return nil
			}
			if fi.Mode()&os.ModeSocket != 0 {
				return nil
			}
			records = append(records, fmt.Sprintf("%s/%s|%d|%d", src.Prefix, relSlash, fi.Size(), fi.ModTime().UnixNano()))
			return nil
		})
		if err != nil {
			return "", err
		}
	}
	sort.Strings(records)
	h := sha256.New()
	for _, r := range records {
		_, _ = io.WriteString(h, r+"\n")
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// MatchesExclude checks .gitignore-style exclusion patterns against a relative slash path.
func MatchesExclude(relPath string, isDir bool, patterns []string) bool {
	if len(patterns) == 0 {
		return false
	}
	base := path.Base(relPath)
	for _, raw := range patterns {
		pat := strings.TrimSpace(raw)
		if pat == "" || strings.HasPrefix(pat, "#") {
			continue
		}
		dirOnly := strings.HasSuffix(pat, "/")
		pat = strings.TrimSuffix(pat, "/")
		pat = strings.TrimPrefix(pat, "/")
		if dirOnly && !isDir {
			// Also skip files inside an excluded directory
			if strings.HasPrefix(relPath, pat+"/") {
				return true
			}
			continue
		}
		if matched, _ := path.Match(pat, base); matched {
			return true
		}
		if matched, _ := path.Match(pat, relPath); matched {
			return true
		}
		if strings.HasPrefix(relPath, pat+"/") {
			return true
		}
	}
	return false
}

// PackArchive writes all sources and optional extra in-memory files into a compressed tar archive.
func PackArchive(destPath, compression string, sources []SourceSpec, extraFiles map[string][]byte) (*PackResult, error) {
	outFile, err := os.Create(destPath)
	if err != nil {
		return nil, err
	}
	defer outFile.Close()

	bw := bufio.NewWriterSize(outFile, 256*1024)
	var compCloser io.WriteCloser
	switch strings.ToLower(compression) {
	case "gzip", "gz":
		gw, err := gzip.NewWriterLevel(bw, gzip.DefaultCompression)
		if err != nil {
			return nil, err
		}
		compCloser = gw
	default: // zstd
		zw, err := zstd.NewWriter(bw, zstd.WithEncoderLevel(zstd.SpeedDefault))
		if err != nil {
			return nil, err
		}
		compCloser = zw
	}

	tw := tar.NewWriter(compCloser)
	res := &PackResult{}
	var fpRecords []string

	// Write extra metadata files first (e.g. _meta/compose-reference.yaml)
	extraKeys := make([]string, 0, len(extraFiles))
	for k := range extraFiles {
		extraKeys = append(extraKeys, k)
	}
	sort.Strings(extraKeys)
	for _, k := range extraKeys {
		data := extraFiles[k]
		hdr := &tar.Header{
			Name:    strings.TrimPrefix(filepath.ToSlash(k), "/"),
			Mode:    0o644,
			Size:    int64(len(data)),
			ModTime: time.Now(),
			Format:  tar.FormatPAX,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return nil, err
		}
		if _, err := tw.Write(data); err != nil {
			return nil, err
		}
		res.OriginalSize += int64(len(data))
		res.FileCount++
		res.Index = append(res.Index, FileEntry{Path: hdr.Name, Size: hdr.Size, ModTime: hdr.ModTime.Unix()})
	}

	for _, src := range sources {
		prefix := strings.Trim(filepath.ToSlash(src.Prefix), "/")
		info, err := os.Lstat(src.SourcePath)
		if err != nil {
			return nil, fmt.Errorf("stat source %s: %w", src.SourcePath, err)
		}
		if !info.IsDir() {
			if err := writeSingleEntry(tw, src.SourcePath, prefix, info, res, &fpRecords); err != nil {
				return nil, err
			}
			continue
		}
		err = filepath.WalkDir(src.SourcePath, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			rel, err := filepath.Rel(src.SourcePath, p)
			if err != nil {
				return err
			}
			relSlash := filepath.ToSlash(rel)
			if relSlash == "." {
				return nil
			}
			if MatchesExclude(relSlash, d.IsDir(), src.ExcludePatterns) {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			fi, err := os.Lstat(p)
			if err != nil {
				return err
			}
			if fi.Mode()&os.ModeSocket != 0 {
				return nil
			}
			tarName := prefix + "/" + relSlash
			if prefix == "" {
				tarName = relSlash
			}
			return writeSingleEntry(tw, p, tarName, fi, res, &fpRecords)
		})
		if err != nil {
			return nil, err
		}
	}

	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := compCloser.Close(); err != nil {
		return nil, err
	}
	if err := bw.Flush(); err != nil {
		return nil, err
	}
	if err := outFile.Sync(); err != nil {
		return nil, err
	}
	fi, err := outFile.Stat()
	if err != nil {
		return nil, err
	}
	res.ArchiveSize = fi.Size()

	sort.Strings(fpRecords)
	h := sha256.New()
	for _, r := range fpRecords {
		_, _ = io.WriteString(h, r+"\n")
	}
	res.Fingerprint = hex.EncodeToString(h.Sum(nil))
	return res, nil
}

func writeSingleEntry(tw *tar.Writer, fullPath, tarName string, fi os.FileInfo, res *PackResult, fpRecords *[]string) error {
	var linkTarget string
	if fi.Mode()&os.ModeSymlink != 0 {
		t, err := os.Readlink(fullPath)
		if err != nil {
			return err
		}
		linkTarget = t
	}
	hdr, err := tar.FileInfoHeader(fi, linkTarget)
	if err != nil {
		return err
	}
	hdr.Name = tarName
	if fi.IsDir() && !strings.HasSuffix(hdr.Name, "/") {
		hdr.Name += "/"
	}
	hdr.Format = tar.FormatPAX
	fillNumericOwner(fi, hdr)

	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	if fi.Mode().IsRegular() {
		f, err := os.Open(fullPath)
		if err != nil {
			return err
		}
		n, copyErr := io.Copy(tw, io.LimitReader(f, hdr.Size))
		_ = f.Close()
		if copyErr != nil {
			return copyErr
		}
		res.OriginalSize += n
		*fpRecords = append(*fpRecords, fmt.Sprintf("%s|%d|%d", tarName, fi.Size(), fi.ModTime().UnixNano()))
	}
	res.FileCount++
	if len(res.Index) < 50000 { // Keep index bounded for massive trees
		res.Index = append(res.Index, FileEntry{
			Path:    strings.TrimSuffix(tarName, "/"),
			Size:    hdr.Size,
			IsDir:   fi.IsDir(),
			ModTime: fi.ModTime().Unix(),
		})
	}
	return nil
}
