package settings

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"pdf-watcher/internal/config"
	"pdf-watcher/internal/logx"
)

func TestSettingsProtectSecretsAndSwitchProvider(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	cfg, err := config.LoadOrCreate()
	if err != nil {
		t.Fatal(err)
	}
	dirPath := filepath.Join(dir, "papers")
	err = cfg.Update(func(c *config.Config) {
		c.AI.Profiles[0].APIKey = "previous-secret"
		c.Zotero.APIKey = "zotero-secret"
		c.WatchDirs = []config.WatchDir{{Path: dirPath, Enable: true, CollectionID: "ORIGINAL", CollectionName: "papers"}}
	})
	if err != nil {
		t.Fatal(err)
	}
	const host = "127.0.0.1:12345"
	h := new(Page).handler(host, "token", cfg)
	req := func(method, token, origin string, body []byte) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://"+host+"/config", bytes.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if req("GET", "", "", nil).Code != 403 {
		t.Fatal("unprotected API")
	}
	w := req("GET", "token", "", nil)
	if w.Code != 200 || strings.Contains(w.Body.String(), "secret") {
		t.Fatal("settings exposed secrets")
	}
	var f form
	if err := json.Unmarshal(w.Body.Bytes(), &f); err != nil {
		t.Fatal(err)
	}
	f.Profiles[0].Provider = "openai"
	f.Profiles[0].Model = "vision"
	f.Profiles[0].Key = "new-openai-secret"
	f.WatchDirs[0].IgnoreNames = []string{"Drafts"}
	f.WatchDirs[0].CollectionID = "FORGED"
	f.System.StableWaitMs = 60000
	f.System.PDFUploadPages = 3
	f.System.LogRetentionDays = 7
	f.Index.RetentionDays = 300
	f.PubMed.Tool = "paper-test"
	body, _ := json.Marshal(f)
	if req("POST", "token", "https://other.invalid", body).Code != 403 {
		t.Fatal("accepted foreign origin")
	}
	if w := req("POST", "token", "http://"+host, body); w.Code != 204 {
		t.Fatalf("save: %d %s", w.Code, w.Body)
	}
	if cfg.Get().AI.Profiles[0].APIKey != "new-openai-secret" || cfg.Get().AI.Profiles[0].Provider != "openai" || cfg.Get().Zotero.APIKey != "zotero-secret" {
		t.Fatal("incorrect key handling")
	}
	c := cfg.Get()
	if c.System.PDFUploadPages != 3 {
		t.Fatal("custom upload range lost")
	}
	if c.WatchDirs[0].CollectionID != "ORIGINAL" || c.WatchDirs[0].IgnoreNames[0] != "Drafts" || c.System.StableWaitMs != 60000 || c.System.LogRetentionDays != 7 || c.Index.RetentionDays != 300 || c.PubMed.Tool != "paper-test" {
		t.Fatal("incorrect YAML settings")
	}
	if req("POST", "token", "http://"+host, body).Code != 409 {
		t.Fatal("stale edit allowed")
	}
	if err := cfg.ReloadFromDisk(); err != nil || cfg.Get().AI.Profiles[0].Model != "vision" {
		t.Fatalf("reload %v", err)
	}
}

func TestTodayLogsRequireSettingsToken(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	cfg, err := config.LoadOrCreate()
	if err != nil {
		t.Fatal(err)
	}
	logger, err := logx.New(cfg.LogsDir(), 30)
	if err != nil {
		t.Fatal(err)
	}
	defer logger.Close()
	logger.Info("paper.pdf", "watch", "added")
	const host = "127.0.0.1:12345"
	h := (&Page{Logs: logger}).handler(host, "token", cfg)
	request := func(token string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "http://"+host+"/logs/today", nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if request("").Code != 403 {
		t.Fatal("log endpoint leaked without token")
	}
	w := request("token")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"message":"added"`) {
		t.Fatalf("today's log unavailable: %d %s", w.Code, w.Body.String())
	}
}

func TestModelProfilesKeepCredentialsAndOrderAfterReload(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	cfg, err := config.LoadOrCreate()
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Update(func(c *config.Config) { c.AI.Profiles[0].APIKey = "initial-key" }); err != nil {
		t.Fatal(err)
	}
	save := func(f form) {
		t.Helper()
		err := cfg.UpdateChecked(func(c *config.Config) error {
			ai, err := f.modelSettings(c.AI)
			if err == nil {
				c.AI = ai
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := cfg.ReloadFromDisk(); err != nil {
			t.Fatal(err)
		}
	}
	f := editable(cfg.Get())
	for _, p := range []profileForm{
		{ID: "openai-1", Provider: "openai", Model: "one", Key: "first-key"},
		{ID: "openai-2", Provider: "openai", Model: "two", Key: "second-key"},
	} {
		p.TimeoutSec = 30
		f.Profiles = append(f.Profiles, p)
	}
	f.DefaultProfile = "openai-2"
	save(f)
	active := cfg.Get().AI.ActiveProfiles()
	if len(active) != 3 || active[0].APIKey != "second-key" || active[1].APIKey != "initial-key" || active[2].APIKey != "first-key" {
		t.Fatal("default and fallback credentials in wrong order")
	}
	f = editable(cfg.Get())
	view, _ := json.Marshal(f)
	for _, full := range []string{"initial-key", "first-key", "second-key"} {
		if strings.Contains(string(view), full) {
			t.Fatal("exposed saved key")
		}
	}
	for _, p := range f.Profiles {
		if !p.HasKey || p.KeySuffix != "-key" {
			t.Fatalf("missing saved-key suffix for %s", p.ID)
		}
	}
	f.Profiles[2].Disabled = true
	f.Profiles[1].ClearKey = true
	save(f)
	active = cfg.Get().AI.ActiveProfiles()
	if len(active) != 1 || active[0].ID != "deepseek" {
		t.Fatal("used disabled or keyless profile")
	}
	f = editable(cfg.Get())
	f.Profiles = f.Profiles[2:]
	f.Profiles[0].Disabled = false
	save(f)
	active = cfg.Get().AI.ActiveProfiles()
	if len(active) != 1 || active[0].APIKey != "second-key" || len(cfg.Get().AI.Profiles) != 1 {
		t.Fatal("removing original entry lost profile identity")
	}
	f = editable(cfg.Get())
	f.Profiles[0].Disabled = true
	ai, err := f.modelSettings(cfg.Get().AI)
	if err != nil {
		t.Fatal(err)
	}
	if len(ai.ActiveProfiles()) != 0 {
		t.Fatal("expected zero active profiles while disabled configs remain saved")
	}
}

func TestTraySettingsURLServesEmbeddedPage(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	cfg, err := config.LoadOrCreate()
	if err != nil {
		t.Fatal(err)
	}
	var page Page
	address, err := page.URL(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer page.Close()
	u, err := url.Parse(address)
	if err != nil || u.Hostname() != "127.0.0.1" || u.Fragment == "" {
		t.Fatalf("invalid local URL: %v", err)
	}
	again, err := page.URL(cfg)
	if err != nil || again != address {
		t.Fatal("changing settings address")
	}
	for path, marker := range map[string]string{"/": `id="openYaml"`, "/settings.js": `api("/open-yaml"`, "/settings.css": "color-scheme", "/config": "Revision"} {
		req, err := http.NewRequest("GET", "http://"+u.Host+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+u.Fragment)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || res.StatusCode != 200 || !strings.Contains(string(b), marker) {
			t.Fatalf("missing resource %s: %v", path, err)
		}
	}
}

func TestOpenYAMLUsesActiveConfig(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	cfg, err := config.LoadOrCreate()
	if err != nil {
		t.Fatal(err)
	}
	var opened []string
	page := Page{OpenConfig: func(path string) error {
		opened = append(opened, path)
		return nil
	}}
	const host = "127.0.0.1:12345"
	const origin = "http://" + host
	h := page.handler(host, "token", cfg)
	for _, tc := range []struct {
		method, token, origin string
		want                  int
	}{
		{"GET", "token", origin, 405},
		{"POST", "", origin, 403},
		{"POST", "token", "https://other.invalid", 403},
		{"POST", "token", origin, 204},
	} {
		req := httptest.NewRequest(tc.method, origin+"/open-yaml", nil)
		req.Header.Set("Authorization", "Bearer "+tc.token)
		req.Header.Set("Origin", tc.origin)
		res := httptest.NewRecorder()
		h.ServeHTTP(res, req)
		if res.Code != tc.want {
			t.Fatalf("%s: got %d, want %d", tc.method, res.Code, tc.want)
		}
	}
	if len(opened) != 1 || opened[0] != cfg.Path() {
		t.Fatalf("unexpected opened files: %q", opened)
	}
}
