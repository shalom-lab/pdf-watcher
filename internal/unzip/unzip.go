package unzip

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Extract unpacks zipPath into destDir (creating subfolders as needed).
// Returns absolute paths of regular files written. Zip-slip and junk entries are skipped.
func Extract(zipPath, destDir string) ([]string, error) {
	destDir, err := filepath.Abs(destDir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return nil, err
	}

	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return nil, fmt.Errorf("open zip: %w", err)
	}
	defer zr.Close()

	var written []string
	for _, zf := range zr.File {
		name := strings.ReplaceAll(zf.Name, "\\", "/")
		if name == "" || strings.HasSuffix(name, "/") {
			continue
		}
		if junkZipEntry(name) {
			continue
		}
		rel := filepath.FromSlash(name)
		if !filepath.IsLocal(rel) {
			continue
		}
		target := filepath.Join(destDir, rel)
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return written, err
		}
		if err := writeFile(zf, target); err != nil {
			return written, err
		}
		written = append(written, target)
	}
	return written, nil
}

func junkZipEntry(name string) bool {
	base := filepath.Base(name)
	if base == "" || base == "." || base == ".." {
		return true
	}
	if strings.HasPrefix(base, ".") || strings.EqualFold(base, "thumbs.db") {
		return true
	}
	for _, p := range strings.Split(name, "/") {
		if p == "__MACOSX" || strings.EqualFold(p, ".DS_Store") {
			return true
		}
	}
	return false
}

func writeFile(zf *zip.File, dest string) error {
	rc, err := zf.Open()
	if err != nil {
		return err
	}
	defer rc.Close()

	out, err := os.OpenFile(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer out.Close()

	_, err = io.Copy(out, rc)
	return err
}
