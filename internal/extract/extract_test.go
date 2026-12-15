package extract

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDOCXVisibleText(t *testing.T) {
	path := filepath.Join(t.TempDir(), "paper.docx")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, err := zw.Create("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	_, err = w.Write([]byte(`<w:document xmlns:w="urn:word"><w:body>
<w:p><w:r><w:t>Micro</w:t></w:r><w:r><w:t>biology &amp; medicine</w:t></w:r></w:p>
<w:p><w:r><w:instrText>private field</w:instrText><w:t>王</w:t><w:tab/><w:t>林</w:t></w:r></w:p>
</w:body></w:document>`))
	if err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := CheckMagic(path); err != nil {
		t.Fatal(err)
	}
	got := FromFile(path)
	if got.Reason != "" || got.Text != "Microbiology & medicine 王 林" {
		t.Fatalf("unexpected text %+v", got)
	}
}

func TestDOCXTextStopsAfterExcerpt(t *testing.T) {
	want := strings.Repeat("字", maxDOCXRunes)
	got, err := docxText(strings.NewReader("<t>" + want + "tail</t><broken"))
	if err != nil || got != want {
		t.Fatalf("bytes=%d err=%v", len(got), err)
	}
}
