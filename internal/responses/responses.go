// Package responses implements the non-streaming Responses API used by both providers.
package responses

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
)

const (
	OpenAI   = "https://api.openai.com/v1/responses"
	DeepSeek = "https://api.deepseek.com/responses"
)

func ProviderEndpoint(provider string) string {
	switch provider {
	case "openai":
		return OpenAI
	case "deepseek":
		return DeepSeek
	default:
		return ""
	}
}

// Endpoint preserves the configured host, gateway prefix and query when upgrading old URLs.
func Endpoint(address string) string {
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil || u.Host == "" {
		return address
	}
	path := strings.TrimRight(u.EscapedPath(), "/")
	if strings.HasSuffix(path, "/chat/completions") {
		path = strings.TrimSuffix(path, "/chat/completions") + "/responses"
	}
	if strings.EqualFold(u.Host, "api.deepseek.com") && path == "/v1/responses" {
		path = "/responses"
	}
	if !strings.HasSuffix(path, "/responses") {
		return address
	}
	u.Path, _ = url.PathUnescape(path)
	u.RawPath = path
	return u.String()
}

func NewRequest(ctx context.Context, address, key, model, instructions string, input any) (*http.Request, error) {
	body, err := json.Marshal(struct {
		Model        string `json:"model"`
		Instructions string `json:"instructions,omitempty"`
		Input        any    `json:"input"`
		Store        bool   `json:"store"`
	}{model, instructions, input, false})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, Endpoint(address), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	return req, nil
}

func OutputText(body io.Reader) (string, error) {
	var result struct {
		Status string
		Output []struct {
			Type, Role, Phase string
			Content           []struct{ Type, Text string }
		}
	}
	if err := json.NewDecoder(io.LimitReader(body, 4<<20)).Decode(&result); err != nil {
		return "", err
	}
	if result.Status != "completed" {
		return "", errors.New("model response did not complete")
	}
	var text strings.Builder
	for _, item := range result.Output {
		if item.Type != "message" || item.Role != "assistant" || item.Phase == "commentary" {
			continue
		}
		for _, part := range item.Content {
			if part.Type == "output_text" {
				text.WriteString(part.Text)
			}
		}
	}
	answer := strings.TrimSpace(text.String())
	if answer == "" {
		return "", errors.New("model response contained no final text")
	}
	return answer, nil
}
