package settings

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"

	"pdf-watcher/internal/config"
	"pdf-watcher/internal/i18n"
	"pdf-watcher/internal/index"
	"pdf-watcher/internal/logx"
	"pdf-watcher/internal/responses"
	"pdf-watcher/internal/win"
)

//go:embed index.html settings.js settings.css review.html review.js
var assets embed.FS

type Page struct {
	ListReviews       func() ([]index.Review, error)
	GetReview         func(string) (index.Review, error)
	ReviewAction      func(string, string, string) error
	RenameCollections func([]config.CollRename)
	OpenConfig        func(string) error
	OpenLogs          func(string) error
	Logs              *logx.Logger
	mu                sync.Mutex
	server            *http.Server
	address           string
}

func (p *Page) URL(cfg *config.Manager) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.server != nil {
		return p.address, nil
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	token := rand.Text()
	host := ln.Addr().String()
	p.server = &http.Server{Handler: p.handler(host, token, cfg), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second}
	p.address = "http://" + host + "/#" + token
	go p.server.Serve(ln)
	return p.address, nil
}

func (p *Page) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.server != nil {
		_ = p.server.Close()
		p.server = nil
	}
}

type form struct {
	Language, Revision, DefaultProfile string
	Profiles                           []profileForm
	LocalAPIURL, DefaultCollectionID   string
	PubMed                             config.PubMed
	System                             config.System
	Index                              config.IndexCfg
	WatchDirs                          []config.WatchDir
}

type profileForm struct {
	ID, Provider, Model string
	TimeoutSec          int
	Disabled, HasKey    bool
	KeySuffix           string `json:"KeySuffix,omitempty"`
	Key                 string `json:"Key,omitempty"`
	ClearKey            bool   `json:"ClearKey,omitempty"`
}

func keySuffix(key string) string {
	if len(key) < 8 {
		return ""
	}
	return key[len(key)-4:]
}

func editable(c config.Config) form {
	profiles := make([]profileForm, 0, len(c.AI.Profiles))
	for _, p := range c.AI.Profiles {
		profiles = append(profiles, profileForm{ID: p.ID, Provider: p.Provider, Model: p.Model,
			TimeoutSec: p.TimeoutSec, Disabled: !p.Enable, HasKey: p.APIKey != "", KeySuffix: keySuffix(p.APIKey)})
	}
	return form{Profiles: profiles, DefaultProfile: c.AI.DefaultProfile, Language: c.UI.Language,
		PubMed: c.PubMed, System: c.System, Index: c.Index,
		LocalAPIURL: c.Zotero.LocalAPIURL, DefaultCollectionID: c.Zotero.DefaultCollectionID, WatchDirs: c.WatchDirs}
}

func revision(token string, c config.Config) string {
	mac := hmac.New(sha256.New, []byte(token))
	_ = json.NewEncoder(mac).Encode(c.AI)
	form := editable(c)
	form.WatchDirs = append([]config.WatchDir{}, form.WatchDirs...)
	for i := range form.WatchDirs {
		if len(form.WatchDirs[i].IgnoreNames) == 0 {
			form.WatchDirs[i].IgnoreNames = nil
		}
	}
	_ = json.NewEncoder(mac).Encode(form)
	return hex.EncodeToString(mac.Sum(nil))
}

func (p *Page) handler(host, token string, cfg *config.Manager) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; object-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		if r.Host != host {
			http.Error(w, "Forbidden", 403)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/review-api/") {
			p.reviewAPI(w, r, host, reviewToken(token))
			return
		}
		action := r.URL.Path == "/models" || r.URL.Path == "/test" || r.URL.Path == "/open-yaml" || r.URL.Path == "/open-logs"
		logRoute := r.URL.Path == "/logs/today"
		if r.URL.Path != "/config" && !action && !logRoute {
			if r.Method != "GET" {
				http.Error(w, "Method not allowed", 405)
				return
			}
			name := strings.TrimPrefix(r.URL.Path, "/")
			if name == "" {
				name = "index.html"
			}
			b, err := assets.ReadFile(name)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			switch name {
			case "index.html", "review.html":
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
			case "settings.js", "review.js":
				w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
			case "settings.css":
				w.Header().Set("Content-Type", "text/css")
			}
			_, _ = w.Write(b)
			return
		}
		if !hmac.Equal([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) {
			http.Error(w, "Forbidden", 403)
			return
		}
		if r.Method == "POST" && r.Header.Get("Origin") != "http://"+host {
			http.Error(w, "Forbidden", 403)
			return
		}
		if logRoute {
			if r.Method != http.MethodGet {
				http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
				return
			}
			if p.Logs == nil {
				http.Error(w, "Logs unavailable", http.StatusServiceUnavailable)
				return
			}
			view, err := p.Logs.Today(200)
			if err != nil {
				http.Error(w, "Could not read today's log", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(view)
			return
		}
		if action {
			if r.Method != "POST" {
				http.Error(w, "Method not allowed", 405)
				return
			}
			if r.URL.Path == "/open-yaml" {
				if p.OpenConfig == nil || p.OpenConfig(cfg.Path()) != nil {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusInternalServerError)
					_ = json.NewEncoder(w).Encode(map[string]string{"error": "openYaml"})
					return
				}
				w.WriteHeader(http.StatusNoContent)
				return
			}
			if r.URL.Path == "/open-logs" {
				if p.OpenLogs == nil || p.OpenLogs(cfg.LogsDir()) != nil {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusInternalServerError)
					_ = json.NewEncoder(w).Encode(map[string]string{"error": "openLogs"})
					return
				}
				w.WriteHeader(http.StatusNoContent)
				return
			}
			probeProvider(w, r, cfg.Get().AI, win.ProviderTransport())
			return
		}
		switch r.Method {
		case "GET":
			c := cfg.Get()
			values := editable(c)
			values.Revision = revision(token, c)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(struct {
				form
				UILanguage       i18n.Lang
				ServerID         string
				ZoteroAuthorized bool
			}{values, i18n.Get(), c.Zotero.ServerID, c.Zotero.APIKey != ""})
		case "POST":
			var f form
			d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
			d.DisallowUnknownFields()
			if d.Decode(&f) != nil {
				http.Error(w, "Invalid settings", 400)
				return
			}
			var renames []config.CollRename
			err := cfg.UpdateChecked(func(c *config.Config) error {
				if f.Revision != revision(token, *c) {
					return errStale
				}
				if !f.valid(*c) {
					return errInvalid
				}
				ai, err := f.modelSettings(c.AI)
				if err != nil {
					return err
				}
				if !reflect.DeepEqual(f.WatchDirs, c.WatchDirs) {
					for i, d := range f.WatchDirs {
						old, _ := config.FindWatchDir(c.WatchDirs, d.Path)
						f.WatchDirs[i].CollectionID, f.WatchDirs[i].CollectionName = old.CollectionID, old.CollectionName
					}
					c.WatchDirs, renames = config.ReconcileWatchCollections(f.WatchDirs)
				}
				if f.LocalAPIURL != c.Zotero.LocalAPIURL {
					c.Zotero.ServerID, c.Zotero.APIKey = "", ""
				}
				c.Zotero.LocalAPIURL, c.Zotero.DefaultCollectionID = f.LocalAPIURL, f.DefaultCollectionID
				c.PubMed, c.System, c.Index = f.PubMed, f.System, f.Index
				c.AI = ai
				c.UI.Language = f.Language
				return nil
			})
			if errors.Is(err, errStale) {
				http.Error(w, "Settings changed. Reload the page.", 409)
				return
			}
			if errors.Is(err, errInvalid) {
				http.Error(w, "Invalid settings", 400)
				return
			}
			if err != nil {
				http.Error(w, "Could not save settings.yaml", 500)
				return
			}
			if p.RenameCollections != nil && len(renames) > 0 {
				go p.RenameCollections(renames)
			}
			w.WriteHeader(204)
		default:
			http.Error(w, "Method not allowed", 405)
		}
	})
}

var errStale = errors.New("stale settings")
var errInvalid = errors.New("invalid settings")

func (f form) valid(c config.Config) bool {
	seen := map[string]bool{}
	for _, d := range f.WatchDirs {
		if d.Path == "" {
			continue
		}
		path := strings.ToLower(filepath.Clean(d.Path))
		_, old := config.FindWatchDir(c.WatchDirs, d.Path)
		if seen[path] || (!old && !filepath.IsAbs(d.Path)) {
			return false
		}
		seen[path] = true
	}
	return config.IsLoopbackHTTPURL(f.LocalAPIURL) && f.PubMed.TimeoutSec > 0 && f.Index.RetentionDays >= 0 &&
		f.System.StableWaitMs >= config.MinStableWaitMs && f.System.StableTimeoutMs > f.System.StableWaitMs && f.System.StablePollMs > 0 && f.System.MaxQueue > 0 && f.System.LogRetentionDays >= 0 &&
		f.System.PDFUploadPages >= 0 && f.System.PDFUploadPages <= 50 &&
		(f.Language == "" || f.Language == "zh-CN" || f.Language == "en")
}

func (f form) modelSettings(saved config.AI) (config.AI, error) {
	existing := make(map[string]config.ModelProfile)
	for _, p := range saved.Profiles {
		existing[p.ID] = p
	}
	ai := config.AI{DefaultProfile: f.DefaultProfile, Profiles: make([]config.ModelProfile, 0, len(f.Profiles))}
	for _, draft := range f.Profiles {
		_, key := draft.credentials(existing[draft.ID])
		ai.Profiles = append(ai.Profiles, config.ModelProfile{ID: draft.ID, Provider: draft.Provider, APIKey: key, Model: strings.TrimSpace(draft.Model),
			Enable: !draft.Disabled, TimeoutSec: draft.TimeoutSec})
	}
	if err := ai.Validate(); err != nil {
		return config.AI{}, errInvalid
	}
	// Zero active profiles is allowed: watched files stay held until a key is configured.
	return ai, nil
}

func (draft profileForm) credentials(saved config.ModelProfile) (string, string) {
	address, key := responses.ProviderEndpoint(draft.Provider), ""
	if saved.ID != "" && draft.Provider == saved.Provider {
		key = saved.APIKey
	}
	if draft.ClearKey {
		key = ""
	} else if incoming := strings.TrimSpace(draft.Key); incoming != "" {
		key = incoming
	}
	return address, key
}
