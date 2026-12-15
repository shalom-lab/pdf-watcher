package meta

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"pdf-watcher/internal/responses"
)

// Both providers accept a file_id in Responses. DeepSeek parses the PDF during
// upload and requires purpose before file. Keep the document itself on disk.
func (c *OpenAIClient) uploadPDF(path string) (string, error) {
	path, cleanup, err := preparePDF(path, c.PDFPages)
	if err != nil {
		return "", err
	}
	defer cleanup()
	purpose := "user_data"
	maxBytes := int64(50_000_000 - 1)
	if c.APIURL == responses.DeepSeek {
		if c.Model != "deepseek-flash" {
			return "", fmt.Errorf("DeepSeek document input requires deepseek-flash")
		}
		purpose, maxBytes = "text_recognition", 100<<20
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		return "", err
	}
	if stat.Size() > maxBytes {
		return "", fmt.Errorf("PDF exceeds the provider file size limit (%d bytes)", maxBytes)
	}
	var envelope bytes.Buffer
	form := multipart.NewWriter(&envelope)
	for _, field := range [][2]string{{"purpose", purpose}, {"expires_after[anchor]", "created_at"}, {"expires_after[seconds]", "3600"}} {
		if err := form.WriteField(field[0], field[1]); err != nil {
			return "", err
		}
	}
	if _, err := form.CreateFormFile("file", filepath.Base(path)); err != nil {
		return "", err
	}
	split := envelope.Len()
	if err := form.Close(); err != nil {
		return "", err
	}
	body := io.MultiReader(bytes.NewReader(envelope.Bytes()[:split]), io.LimitReader(f, stat.Size()), bytes.NewReader(envelope.Bytes()[split:]))
	req, err := http.NewRequest("POST", c.filesURL(), body)
	if err != nil {
		return "", err
	}
	req.ContentLength = int64(envelope.Len()) + stat.Size()
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+c.APIKey)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return "", fmt.Errorf("PDF upload HTTP %d", resp.StatusCode)
	}
	var result struct{ ID string }
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&result); err != nil {
		return "", err
	}
	if result.ID == "" || strings.ContainsAny(result.ID, "/.?#") {
		return "", fmt.Errorf("invalid file ID")
	}
	return result.ID, nil
}

func (c *OpenAIClient) filesURL() string {
	return strings.TrimSuffix(c.APIURL, "/responses") + "/files"
}

func (c *OpenAIClient) removePDF(id string) {
	// The one-hour expiry also covers interruption or an unavailable delete endpoint.
	req, err := http.NewRequest("DELETE", c.filesURL()+"/"+url.PathEscape(id), nil)
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "Bearer "+c.APIKey)
	if resp, err := c.HTTP.Do(req); err == nil {
		resp.Body.Close()
	}
}
