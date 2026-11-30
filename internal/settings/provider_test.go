package settings

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"pdf-watcher/internal/config"
)

type testTransport func(*http.Request) (*http.Response, error)

func (f testTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestProviderProbes(t *testing.T) {
	saved := config.Default().AI
	saved.Profiles[0].APIKey = "saved-key"
	const okResponse = `{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"OK"}]}]}`
	for _, tc := range []struct {
		path, provider, key, host, expectKey, reply string
		upstream, status                            int
	}{
		{"/models", "deepseek", "", "api.deepseek.com", "saved-key", `{"data":[{"id":"z"},{"id":"a"},{"id":"a"}]}`, 200, 200},
		{"/models", "openai", "draft-key", "api.openai.com", "draft-key", `{"data":[{"id":"a"},{"id":"z"}]}`, 200, 200},
		{"/test", "openai", "draft-key", "api.openai.com", "draft-key", okResponse, 200, 200},
		{"/test", "deepseek", "", "api.deepseek.com", "saved-key", okResponse, 200, 200},
		{"/test", "deepseek", "", "api.deepseek.com", "saved-key", `{"secret":"saved-key"}`, 401, 502},
		{"/test", "openai", "", "", "", "", 0, 400},
		{"/models", "existing", "", "", "", "", 0, 400},
		{"/test", "deepseek", "", "api.deepseek.com", "saved-key", `{"choices":[]}`, 200, 502},
	} {
		t.Run(tc.path+tc.provider, func(t *testing.T) {
			input, _ := json.Marshal(map[string]string{"ID": "deepseek", "Provider": tc.provider, "Key": tc.key, "Model": "selected-model"})
			req := httptest.NewRequest("POST", tc.path, strings.NewReader(string(input)))
			out := httptest.NewRecorder()
			calls := 0
			probeProvider(out, req, saved, testTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.URL.Scheme != "https" || r.URL.Host != tc.host || r.Header.Get("Authorization") != "Bearer "+tc.expectKey {
					t.Fatal("wrong credential destination")
				}
				base := ""
				if tc.provider == "openai" {
					base = "/v1"
				}
				if tc.path == "/models" {
					if r.Method != "GET" || r.URL.Path != base+"/models" {
						t.Fatal("wrong discovery request")
					}
				} else {
					var body struct {
						Model    string
						Input    string
						Store    *bool
						Messages json.RawMessage
					}
					if json.NewDecoder(r.Body).Decode(&body) != nil || body.Model != "selected-model" || body.Input != "Reply with OK." || body.Messages != nil || body.Store == nil || *body.Store || r.Method != "POST" || r.URL.Path != base+"/responses" {
						t.Fatal("probe did not test the selected model")
					}
				}
				return &http.Response{StatusCode: tc.upstream, Body: io.NopCloser(strings.NewReader(tc.reply))}, nil
			}))
			if (calls == 0) != (tc.host == "") || out.Code != tc.status || strings.Contains(out.Body.String(), "saved-key") {
				t.Fatalf("unexpected result %d: %s", out.Code, out.Body)
			}
			if tc.path == "/models" && tc.status == 200 && !strings.Contains(out.Body.String(), `["a","z"]`) {
				t.Fatal("expected sorted model list")
			}
		})
	}
}

func TestProbeUsesOnlyTheSelectedProfilesKey(t *testing.T) {
	saved := config.Default().AI
	saved.Profiles[0].Provider, saved.Profiles[0].APIKey = "openai", "primary-key"
	saved.Profiles = append(saved.Profiles, config.ModelProfile{ID: "second", Provider: "openai", APIKey: "second-key"})
	for _, tc := range []struct {
		id, provider string
		wantCall     bool
	}{
		{"second", "openai", true}, {"new", "openai", false}, {"second", "deepseek", false},
	} {
		reqBody, _ := json.Marshal(profileForm{ID: tc.id, Provider: tc.provider})
		req := httptest.NewRequest("POST", "/models", strings.NewReader(string(reqBody)))
		w := httptest.NewRecorder()
		called := false
		probeProvider(w, req, saved, testTransport(func(r *http.Request) (*http.Response, error) {
			called = true
			if r.Header.Get("Authorization") != "Bearer second-key" || r.URL.Host != "api.openai.com" {
				t.Fatal("wrong credential")
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"data":[]}`))}, nil
		}))
		if called != tc.wantCall || (w.Code == 200) != tc.wantCall {
			t.Fatalf("profile %q, provider %q, status %d", tc.id, tc.provider, w.Code)
		}
	}
}
