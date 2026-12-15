package extract

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/ledongthuc/pdf"
)

const (
	maxPDFPages  = 4
	maxDOCXRunes = 20000
)

type Result struct {
	Title, Subject string // PDF Info fields used as search hints
	Text           string
	Reason         string // empty if ok or empty text with reason
}

func FromFile(path string) Result {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".pdf":
		return fromPDF(path)
	case ".docx":
		return fromDOCX(path)
	default:
		return Result{Reason: "unsupported extension"}
	}
}

func CheckMagic(path string) error {
	ext := strings.ToLower(filepath.Ext(path))
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	buf := make([]byte, 8)
	n, _ := f.Read(buf)
	buf = buf[:n]
	switch ext {
	case ".pdf":
		if !bytes.HasPrefix(buf, []byte("%PDF")) {
			return fmt.Errorf("magic: not PDF")
		}
	case ".docx":
		if !bytes.HasPrefix(buf, []byte("PK")) {
			return fmt.Errorf("magic: not ZIP/DOCX")
		}
		zr, err := zip.OpenReader(path)
		if err != nil {
			return fmt.Errorf("magic: zip open: %w", err)
		}
		defer zr.Close()
		found := false
		for _, zf := range zr.File {
			if zf.Name == "word/document.xml" {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("magic: missing word/document.xml")
		}
	default:
		return fmt.Errorf("unsupported")
	}
	return nil
}

func fromPDF(path string) (res Result) {
	defer func() {
		if r := recover(); r != nil {
			res.Reason = fmt.Sprintf("pdf panic: %v", r)
		}
	}()
	f, r, err := pdf.Open(path)
	if err != nil {
		return Result{Reason: err.Error()}
	}
	defer f.Close()
	info := r.Trailer().Key("Info")
	res.Title = info.Key("Title").Text()
	res.Subject = info.Key("Subject").Text()
	n := r.NumPage()
	if n > maxPDFPages {
		n = maxPDFPages
	}
	var b strings.Builder
	for i := 1; i <= n; i++ {
		p := r.Page(i)
		if p.V.IsNull() {
			continue
		}
		text, err := p.GetPlainText(nil)
		if err != nil {
			continue
		}
		b.WriteString(text)
		b.WriteByte('\n')
	}
	text := strings.TrimSpace(b.String())
	if text == "" {
		res.Reason = "pdf empty text"
		return res
	}
	res.Text = text
	return res
}

func fromDOCX(path string) Result {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return Result{Reason: err.Error()}
	}
	defer zr.Close()
	for _, zf := range zr.File {
		if zf.Name != "word/document.xml" {
			continue
		}
		rc, err := zf.Open()
		if err != nil {
			return Result{Reason: err.Error()}
		}
		defer rc.Close()
		text, err := docxText(rc)
		if err != nil {
			return Result{Reason: err.Error()}
		}
		if text == "" {
			return Result{Reason: "docx empty text"}
		}
		return Result{Text: text}
	}
	return Result{Reason: "missing document.xml"}
}

// Word can split one word across multiple formatted runs. Only visible
// text belongs in the excerpt, with spaces at paragraph and tab boundaries.
func docxText(r io.Reader) (string, error) {
	decoder := xml.NewDecoder(r)
	var b strings.Builder
	remaining := maxDOCXRunes
	inText := false
	for remaining > 0 {
		tok, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "t":
				inText = true
			case "p", "tab", "br", "cr":
				b.WriteByte(' ')
				remaining--
			}
		case xml.EndElement:
			if t.Name.Local == "t" {
				inText = false
			}
		case xml.CharData:
			if inText {
				part := truncateRunes(string(t), remaining)
				b.WriteString(part)
				remaining -= utf8.RuneCountInString(part)
			}
		}
	}
	return strings.Join(strings.Fields(b.String()), " "), nil
}

func truncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	runes := []rune(s)
	return string(runes[:n])
}

// FrontText returns the leading portion used for DOI hunting.
func FrontText(text string, maxRunes int) string {
	return truncateRunes(text, maxRunes)
}
