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
	root, err := os.OpenRoot(destDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	var written []string
	for _, zf := range zr.File {
		name := strings.ReplaceAll(zf.Name, "\\", "/")
		if !zf.Mode().IsRegular() || name == "" || strings.HasSuffix(name, "/") {
			continue
		}
		if junkZipEntry(name) {
			continue
		}
		rel := filepath.FromSlash(name)
		if !filepath.IsLocal(rel) {
			continue
		}
		if err := root.MkdirAll(filepath.Dir(rel), 0o755); err != nil {
			return written, err
		}
		target, err := writeFile(root, zf, rel)
		if err != nil {
			return written, err
		}
		written = append(written, filepath.Join(destDir, target))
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

func writeFile(root *os.Root, zf *zip.File, name string) (string, error) {
	rc, err := zf.Open()
	if err != nil {
		return "", err
	}
	defer rc.Close()

	ext := filepath.Ext(name)
	dest := name
	for n := 2; ; n++ {
		out, err := root.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if os.IsExist(err) {
			dest = fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(name, ext), n, ext)
			continue
		}
		if err != nil {
			return "", err
		}
		_, err = io.Copy(out, rc)
		if closeErr := out.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			_ = root.Remove(dest)
			return "", err
		}
		return dest, nil
	}
}
