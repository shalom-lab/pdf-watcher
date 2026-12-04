package meta

import (
	"os"
	"path/filepath"
	"testing"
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

func TestPreparePDFTrimOrFallback(t *testing.T) {
	// A minimal one-page file: trim may succeed or fall back to the original path.
	path := filepath.Join(t.TempDir(), "a.pdf")
	if err := os.WriteFile(path, []byte("%PDF-1.4\n1 0 obj<< /Type /Catalog /Pages 2 0 R >>endobj\n2 0 obj<< /Type /Pages /Kids [3 0 R] /Count 1 >>endobj\n3 0 obj<< /Type /Page /Parent 2 0 R /MediaBox [0 0 3 3] >>endobj\nxref\n0 4\n0000000000 65535 f \n0000000009 00000 n \n0000000058 00000 n \n0000000115 00000 n \ntrailer<< /Size 4 /Root 1 0 R >>\nstartxref\n190\n%%EOF\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	upload, cleanup, err := preparePDF(path, 5)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if upload == "" {
		t.Fatal("empty upload path")
	}
	if _, err := os.Stat(upload); err != nil {
		t.Fatal(err)
	}
}
