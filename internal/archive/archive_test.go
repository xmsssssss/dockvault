package archive

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestPackVerifyAndExtract(t *testing.T) {
	tmp := t.TempDir()
	srcDir := filepath.Join(tmp, "app")
	_ = os.MkdirAll(filepath.Join(srcDir, "logs"), 0o755)
	_ = os.MkdirAll(filepath.Join(srcDir, "conf"), 0o755)
	_ = os.WriteFile(filepath.Join(srcDir, "conf", "app.conf"), []byte("port=8080\n"), 0o644)
	_ = os.WriteFile(filepath.Join(srcDir, "logs", "debug.log"), []byte("ignore me"), 0o644)

	for _, comp := range []string{"zstd", "gzip"} {
		archPath := filepath.Join(tmp, "out."+comp+".tar")
		res, err := PackArchive(archPath, comp, []SourceSpec{
			{
				Prefix:          "units/01_app",
				SourcePath:      srcDir,
				ExcludePatterns: []string{"logs/", "*.log"},
			},
		}, map[string][]byte{"_meta/compose.yaml": []byte("services: {}")})
		if err != nil {
			t.Fatalf("PackArchive (%s): %v", comp, err)
		}
		if res.OriginalSize == 0 || res.ArchiveSize == 0 {
			t.Fatalf("unexpected sizes for %s: %+v", comp, res)
		}

		cnt, totalBytes, err := VerifyArchive(archPath, comp)
		if err != nil {
			t.Fatalf("VerifyArchive (%s): %v", comp, err)
		}
		if cnt < 2 || totalBytes == 0 {
			t.Fatalf("unexpected verify result (%s): cnt=%d bytes=%d", comp, cnt, totalBytes)
		}

		var single bytes.Buffer
		if _, err := ExtractSingleFile(archPath, comp, "units/01_app/conf/app.conf", &single); err != nil {
			t.Fatalf("ExtractSingleFile (%s): %v", comp, err)
		}
		if single.String() != "port=8080\n" {
			t.Fatalf("single file mismatch: %q", single.String())
		}

		var excluded bytes.Buffer
		if err := func() error {
			_, err := ExtractSingleFile(archPath, comp, "units/01_app/logs/debug.log", &excluded)
			return err
		}(); err == nil {
			t.Fatalf("expected excluded log file not to be in archive (%s)", comp)
		}

		restoreDir := filepath.Join(tmp, "restored_"+comp)
		if _, err := ExtractSubtreeToDir(archPath, comp, "units/01_app", restoreDir, true); err != nil {
			t.Fatalf("ExtractSubtreeToDir (%s): %v", comp, err)
		}
		got, err := os.ReadFile(filepath.Join(restoreDir, "conf", "app.conf"))
		if err != nil || string(got) != "port=8080\n" {
			t.Fatalf("restored file mismatch: %q err=%v", string(got), err)
		}
	}
}
