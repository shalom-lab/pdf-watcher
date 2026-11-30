package settings

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"pdf-watcher/internal/config"
	"pdf-watcher/internal/responses"
)

// Probes use the unsaved form credentials or the key belonging to the same configured endpoint.
// The browser supplies a provider name, never a destination for a stored key.
func probeProvider(w http.ResponseWriter, r *http.Request, saved config.AI, transport http.RoundTripper) {
	var draft profileForm
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	dec.DisallowUnknownFields()
	w.Header().Set("Content-Type", "application/json")
	fail := func(status int, code string, upstream int) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": code, "upstream": upstream})
	}
	if dec.Decode(&draft) != nil {
		fail(400, "invalid", 0)
		return
	}
	var stored config.ModelProfile
	for _, profile := range saved.Profiles {
		if draft.ID == profile.ID {
			stored = profile
			break
		}
	}
	address, key := draft.credentials(stored)
	u, err := url.Parse(address)
	if err != nil || u.Host == "" || (u.Scheme != "https" && !config.IsLoopbackHTTPURL(address)) {
		fail(400, "endpoint", 0)
		return
	}
	if key == "" {
		fail(400, "key", 0)
		return
	}
	timeout := draft.TimeoutSec
	if timeout <= 0 {
		timeout = 30
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(min(timeout, 120))*time.Second)
	defer cancel()
	var req *http.Request
	listing := r.URL.Path == "/models"
	if listing {
		if !strings.HasSuffix(u.EscapedPath(), "/responses") {
			fail(400, "endpoint", 0)
			return
		}
		u.RawPath = strings.TrimSuffix(u.EscapedPath(), "/responses") + "/models"
		u.Path, _ = url.PathUnescape(u.RawPath)
		req, err = http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err == nil {
			req.Header.Set("Authorization", "Bearer "+key)
		}
	} else {
		model := strings.TrimSpace(draft.Model)
		if model == "" || len(model) > 160 {
			fail(400, "model", 0)
			return
		}
		req, err = responses.NewRequest(ctx, address, key, model, "", "Reply with OK.")
	}
	if err != nil {
		fail(400, "endpoint", 0)
		return
	}
	client := http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			fail(504, "timeout", 0)
		} else {
			fail(502, "network", 0)
		}
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		fail(502, "provider", resp.StatusCode)
		return
	}
	if listing {
		result := json.NewDecoder(io.LimitReader(resp.Body, 4<<20))
		var list struct{ Data []struct{ ID string } }
		if result.Decode(&list) != nil || list.Data == nil {
			fail(502, "response", 0)
			return
		}
		models := make([]string, 0, len(list.Data))
		seen := map[string]bool{}
		for _, entry := range list.Data {
			if entry.ID != "" && !seen[entry.ID] {
				models = append(models, entry.ID)
				seen[entry.ID] = true
			}
		}
		sort.Strings(models)
		_ = json.NewEncoder(w).Encode(map[string][]string{"models": models})
		return
	}
	if _, err := responses.OutputText(resp.Body); err != nil {
		fail(502, "response", 0)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
}
