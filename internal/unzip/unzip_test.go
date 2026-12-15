package unzip

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"
)

func TestExtractWritesDocumentsAndSkipsJunk(t *testing.T) {
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "bundle.zip")
	writeZip(t, zipPath, map[string]string{
		"paper.pdf":                 "%PDF-1.4",
		"notes/readme.docx":         "PK-docx",
		"__MACOSX/._paper.pdf":      "junk",
		".hidden.pdf":               "secret",
		"nested/sub/supplement.pdf": "%PDF-si",
	})

	dest := filepath.Join(dir, "out")
	written, err := Extract(zipPath, dest)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{
		filepath.Join(dest, "paper.pdf"):                       true,
		filepath.Join(dest, "notes", "readme.docx"):            true,
		filepath.Join(dest, "nested", "sub", "supplement.pdf"): true,
	}
	if len(written) != len(want) {
		t.Fatalf("written=%v", written)
	}
	for _, p := range written {
		if !want[p] {
			t.Fatalf("unexpected file %s", p)
		}
		if _, err := os.Stat(p); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(dest, "__MACOSX")); !os.IsNotExist(err) {
		t.Fatalf("expected __MACOSX skipped, err=%v", err)
	}
}

func TestExtractRejectsZipSlip(t *testing.T) {
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "evil.zip")
	writeZip(t, zipPath, map[string]string{
		"../escape.pdf": "%PDF",
		"ok.pdf":        "%PDF-ok",
	})
	dest := filepath.Join(dir, "out")
	written, err := Extract(zipPath, dest)
	if err != nil {
		t.Fatal(err)
	}
	if len(written) != 1 || written[0] != filepath.Join(dest, "ok.pdf") {
		t.Fatalf("written=%v", written)
	}
	if _, err := os.Stat(filepath.Join(dir, "escape.pdf")); !os.IsNotExist(err) {
		t.Fatal("zip-slip file should not exist outside dest")
	}
}

func TestExtractPreservesExistingFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bundle.zip")
	writeZip(t, path, map[string]string{"paper.pdf": "new", "second.pdf": "other"})
	existing := filepath.Join(dir, "paper.pdf")
	if err := os.WriteFile(existing, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	files, err := Extract(path, dir)
	if err != nil || len(files) != 2 {
		t.Fatalf("extracted %v, err=%v", files, err)
	}
	for name, want := range map[string]string{"paper.pdf": "original", "paper (2).pdf": "new", "second.pdf": "other"} {
		if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(got) != want {
			t.Errorf("%s: got %q, err=%v", name, got, err)
		}
	}
}

func writeZip(t *testing.T, path string, files map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}
