package meta

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/pdfcpu/pdfcpu/pkg/api"
)

func TestPreparePDFFullPassthrough(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.pdf")
	if err := os.WriteFile(path, []byte("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n1 0 obj<<>>endobj\ntrailer<<>>\n%%EOF\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	upload, cleanup, err := preparePDF(path, 0)
	if err != nil || upload != path {
		t.Fatalf("full passthrough: %s %v", upload, err)
	}
	cleanup()
}

func TestPreparePDFRejectsFailedTrim(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private.pdf")
	if err := os.WriteFile(path, []byte("%PDF-broken"), 0600); err != nil {
		t.Fatal(err)
	}
	upload, cleanup, err := preparePDF(path, 1)
	cleanup()
	if err == nil || upload != "" {
		t.Fatalf("failed trim exposed %q, err=%v", upload, err)
	}
}

func TestPreparePDFTrim(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.pdf")
	if err := os.WriteFile(path, []byte("%PDF-1.4\n1 0 obj<< /Type /Catalog /Pages 2 0 R >>endobj\n2 0 obj<< /Type /Pages /Kids [3 0 R] /Count 1 >>endobj\n3 0 obj<< /Type /Page /Parent 2 0 R /MediaBox [0 0 3 3] >>endobj\nxref\n0 4\n0000000000 65535 f \n0000000009 00000 n \n0000000058 00000 n \n0000000115 00000 n \ntrailer<< /Size 4 /Root 1 0 R >>\nstartxref\n190\n%%EOF\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	upload, cleanup, err := preparePDF(path, 5)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if upload == "" || upload == path {
		t.Fatal("expected a trimmed copy")
	}
	if _, err := os.Stat(upload); err != nil {
		t.Fatal(err)
	}
	two := filepath.Join(filepath.Dir(path), "two.pdf")
	if err := api.InsertPagesFile(upload, two, []string{"1"}, false, nil, nil); err != nil {
		t.Fatal(err)
	}
	one, remove, err := preparePDF(two, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer remove()
	for file, want := range map[string]int{two: 2, one: 1} {
		if got, err := api.PageCountFile(file); err != nil || got != want {
			t.Fatalf("%s has %d pages, want %d: %v", file, got, want, err)
		}
	}
	remove()
	if _, err := os.Stat(one); !os.IsNotExist(err) {
		t.Fatalf("temporary file was not removed: %v", err)
	}
}
