package meta

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"pdf-watcher/internal/responses"
	"pdf-watcher/internal/win"
)

type OpenAIClient struct {
	HTTP     *http.Client
	APIURL   string
	APIKey   string
	Model    string
	PDFPages int // 0 = full PDF; N = leading N pages only
}

func NewOpenAI(apiURL, apiKey, model string, timeoutSec int) *OpenAIClient {
	if timeoutSec <= 0 {
		timeoutSec = 30
	}
	return &OpenAIClient{
		HTTP:   &http.Client{Timeout: time.Duration(timeoutSec) * time.Second, Transport: win.ProviderTransport(), CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		APIURL: apiURL,
		APIKey: apiKey,
		Model:  model,
	}
}

type searchHints struct {
	IDs
	Title               string
	FirstAuthorLastName string
}

func (c *OpenAIClient) withTimeout(timeoutSec int) *OpenAIClient {
	if timeoutSec <= 0 {
		return c
	}
	clone := *c
	var httpClient http.Client
	if c.HTTP != nil {
		httpClient = *c.HTTP
	}
	httpClient.Timeout = time.Duration(timeoutSec) * time.Second
	clone.HTTP = &httpClient
	return &clone
}

func (c *OpenAIClient) completeJSON(instructions string, content any) (string, error) {
	input := content
	if _, ok := content.([]map[string]string); ok {
		input = []map[string]any{{"role": "user", "content": content}}
	}
	req, err := responses.NewRequest(context.Background(), c.APIURL, c.APIKey, c.Model, instructions, input)
	if err != nil {
		return "", err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("AI endpoint HTTP %d", resp.StatusCode)
	}
	answer, err := responses.OutputText(resp.Body)
	if err != nil {
		return "", err
	}
	answer = strings.TrimPrefix(answer, "```json")
	answer = strings.TrimPrefix(answer, "```")
	answer = strings.TrimSuffix(answer, "```")
	return strings.TrimSpace(answer), nil
}

func (h searchHints) identifiers(front string, visual bool) IDs {
	evidence := strings.ToLower(strings.Join(strings.Fields(front), ""))
	present := func(s string) bool { return s != "" && (visual || strings.Contains(evidence, strings.ToLower(s))) }
	var ids IDs
	if doi := CleanDOI(h.DOI); present(doi) && doiRe.FindString(doi) == doi {
		ids.DOI = doi
	}
	if present(h.PMID) && validPMID.MatchString(h.PMID) {
		ids.PMID = h.PMID
	}
	if pmc := strings.ToUpper(h.PMCID); present(pmc) && pmcidRe.FindString(pmc) == pmc {
		ids.PMCID = pmc
	}
	return ids
}

// parentIdentifiers trusts model/path cues for supplements: SI text is often reference-heavy,
// so requiring the DOI to appear in the extracted front matter drops too many true parents.
func (h searchHints) parentIdentifiers() IDs {
	return h.identifiers("", true)
}

// For scans, require the catalogue's complete title and first author as corroboration.
func (h searchHints) matches(rec Record) bool {
	return usefulTitle(h.Title) && titleKey(h.Title) == titleKey(rec.Title) && len(rec.Creators) > 0 &&
		titleKey(h.FirstAuthorLastName) != "" && titleKey(h.FirstAuthorLastName) == titleKey(rec.Creators[0].LastName)
}
