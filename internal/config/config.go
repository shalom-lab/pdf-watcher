package config

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"
	"pdf-watcher/internal/responses"
)

const AppName = "pdf-watcher"

// Shared limits for YAML normalize and the settings form.
const MinStableWaitMs = 60000

// AI configures the Responses models used to read title and identifier hints.
type AI struct {
	DefaultProfile string         `yaml:"defaultProfile"`
	Profiles       []ModelProfile `yaml:"profiles"` // ordered fallback candidates
}

type ModelProfile struct {
	ID         string `yaml:"id"`
	Provider   string `yaml:"provider"`
	Enable     bool   `yaml:"enable"`
	APIKey     string `yaml:"apiKey"`
	Model      string `yaml:"model"`
	TimeoutSec int    `yaml:"timeoutSec"`
}

func (p *ModelProfile) UnmarshalYAML(node *yaml.Node) error {
	type plain ModelProfile
	values := plain{Enable: true, TimeoutSec: 30}
	if err := node.Decode(&values); err != nil {
		return err
	}
	*p = ModelProfile(values)
	return nil
}

func (a AI) ActiveProfiles() []ModelProfile {
	var active []ModelProfile
	for _, profile := range a.Profiles {
		if !profile.Enable || strings.TrimSpace(profile.APIKey) == "" {
			continue
		}
		if profile.ID == a.DefaultProfile {
			active = append([]ModelProfile{profile}, active...)
		} else {
			active = append(active, profile)
		}
	}
	return active
}

type Zotero struct {
	LocalAPIURL         string `yaml:"localApiUrl"`
	ServerID            string `yaml:"serverId"`
	APIKey              string `yaml:"apiKey"`
	DefaultCollectionID string `yaml:"defaultCollectionId"`
}

type WatchDir struct {
	Path           string   `yaml:"path"`
	Enable         bool     `yaml:"enable"`
	CollectionID   string   `yaml:"collectionId"`   // Zotero key; filled after first ensure
	CollectionName string   `yaml:"collectionName"` // under pdf-watcher; assigned locally on add/reconcile
	IgnoreNames    []string `yaml:"ignoreNames"`
}

type System struct {
	AutoVerified     bool `yaml:"autoVerified"`
	AutoStart        bool `yaml:"autoStart"`
	LogRetentionDays int  `yaml:"logRetentionDays"`
	StableWaitMs     int  `yaml:"stableWaitMs"`
	StablePollMs     int  `yaml:"stablePollMs"`
	StableTimeoutMs  int  `yaml:"stableTimeoutMs"`
	MaxQueue         int  `yaml:"maxQueue"`
	// PDFUploadPages is how many leading pages AI receives. 0 uploads the full PDF.
	PDFUploadPages int `yaml:"pdfUploadPages"`
}

type PubMed struct {
	Tool       string `yaml:"tool"`
	Email      string `yaml:"email"`
	TimeoutSec int    `yaml:"timeoutSec"`
}

type IndexCfg struct {
	RetentionDays int `yaml:"retentionDays"`
}

type UI struct {
	Language string `yaml:"language"` // "" | "zh-CN" | "en"
}

type Config struct {
	AI        AI         `yaml:"ai"`
	Zotero    Zotero     `yaml:"zotero"`
	PubMed    PubMed     `yaml:"pubmed"`
	WatchDirs []WatchDir `yaml:"watchDirs"`
	System    System     `yaml:"system"`
	Index     IndexCfg   `yaml:"index"`
	UI        UI         `yaml:"ui"`
}

type Manager struct {
	mu       sync.RWMutex
	cfg      Config
	path     string
	dir      string
	onChange []func(Config)
}

func AppDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, AppName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

func Default() Config {
	return Config{
		AI: AI{
			DefaultProfile: "deepseek",
			Profiles: []ModelProfile{{ID: "deepseek", Provider: "deepseek", Enable: true,
				Model: "deepseek-flash", TimeoutSec: 30,
			}},
		},
		Zotero: Zotero{
			LocalAPIURL: "http://127.0.0.1:23119/api",
		},
		PubMed: PubMed{
			Tool:       AppName,
			Email:      "",
			TimeoutSec: 30,
		},
		WatchDirs: []WatchDir{
			{Path: "", Enable: true, CollectionID: ""},
		},
		System: System{
			AutoStart:        true,
			LogRetentionDays: 30,
			StableWaitMs:     60000,
			StablePollMs:     500,
			StableTimeoutMs:  120000,
			MaxQueue:         200,
			PDFUploadPages:   0,
		},
		Index: IndexCfg{RetentionDays: 0},
		UI:    UI{Language: ""},
	}
}

func LoadOrCreate() (*Manager, error) {
	dir, err := AppDir()
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "settings.yaml")
	m := &Manager{path: path, dir: dir}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			m.cfg = Default()
			if err := m.Save(); err != nil {
				return nil, err
			}
			return m, nil
		}
		return nil, err
	}
	cfg, err := parseConfig(data)
	if err != nil {
		return nil, err
	}
	m.cfg = cfg
	return m, nil
}

func parseConfig(data []byte) (Config, error) {
	cfg := Default()
	cfg.AI.DefaultProfile = ""
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return Config{}, fmt.Errorf("parse settings: %w", err)
	}
	normalize(&cfg)
	return cfg, cfg.validate()
}

func (c Config) validate() error {
	if c.System.PDFUploadPages < 0 || c.System.PDFUploadPages > 50 {
		return fmt.Errorf("system.pdfUploadPages must be between 0 and 50")
	}
	return c.AI.Validate()
}

func (a AI) Validate() error {
	seen := make(map[string]bool)
	for _, p := range a.Profiles {
		if strings.TrimSpace(p.ID) == "" || len(p.ID) > 128 || seen[p.ID] {
			return fmt.Errorf("ai.profiles entries need unique nonempty IDs")
		}
		seen[p.ID] = true
		if responses.ProviderEndpoint(p.Provider) == "" {
			return fmt.Errorf("unknown provider for AI profile %q", p.ID)
		}
		if strings.TrimSpace(p.Model) == "" || len(p.Model) > 160 || p.TimeoutSec < 1 {
			return fmt.Errorf("invalid model or timeout for AI profile %q", p.ID)
		}
	}
	if a.DefaultProfile != "" && !seen[a.DefaultProfile] {
		return fmt.Errorf("ai.defaultProfile must name an entry in ai.profiles")
	}
	return nil
}

func normalize(c *Config) {
	if c.AI.DefaultProfile == "" && len(c.AI.Profiles) > 0 {
		c.AI.DefaultProfile = c.AI.Profiles[0].ID
	}
	if c.Zotero.LocalAPIURL == "" || !IsLoopbackHTTPURL(c.Zotero.LocalAPIURL) {
		c.Zotero.LocalAPIURL = Default().Zotero.LocalAPIURL
	}
	if c.PubMed.Tool == "" {
		c.PubMed.Tool = AppName
	}
	if c.PubMed.TimeoutSec <= 0 {
		c.PubMed.TimeoutSec = 30
	}
	if c.System.LogRetentionDays < 0 {
		c.System.LogRetentionDays = 30
	}
	if c.System.StableWaitMs < MinStableWaitMs {
		c.System.StableWaitMs = MinStableWaitMs
	}
	if c.System.StablePollMs <= 0 {
		c.System.StablePollMs = 500
	}
	if c.System.StableTimeoutMs <= 0 {
		c.System.StableTimeoutMs = 120000
	}
	if c.System.StableTimeoutMs <= c.System.StableWaitMs {
		c.System.StableTimeoutMs = c.System.StableWaitMs + 60000
	}
	if c.System.MaxQueue <= 0 {
		c.System.MaxQueue = 200
	}
}

func (m *Manager) Path() string { return m.path }
func (m *Manager) Dir() string  { return m.dir }

func (m *Manager) LogsDir() string {
	d := filepath.Join(m.dir, "logs")
	_ = os.MkdirAll(d, 0o755)
	return d
}

func (m *Manager) IndexPath() string {
	return filepath.Join(m.dir, "index.db")
}

func (m *Manager) Get() Config {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cfg
}

func (m *Manager) OnChange(fn func(Config)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onChange = append(m.onChange, fn)
}

func (m *Manager) Update(fn func(*Config)) error {
	return m.UpdateChecked(func(c *Config) error { fn(c); return nil })
}

// UpdateChecked atomically validates, persists, and publishes one config edit.
func (m *Manager) UpdateChecked(fn func(*Config) error) error {
	m.mu.Lock()
	// An editor may have replaced the YAML before the filesystem notification arrived.
	data, err := os.ReadFile(m.path)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	current, err := parseConfig(data)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	next := current
	next.AI.Profiles = append([]ModelProfile{}, current.AI.Profiles...)
	next.WatchDirs = append([]WatchDir(nil), current.WatchDirs...)
	if err := fn(&next); err != nil {
		m.mu.Unlock()
		return err
	}
	normalize(&next)
	if err := next.validate(); err != nil {
		m.mu.Unlock()
		return err
	}
	if !reflect.DeepEqual(current, next) {
		data, err = updatedYAML(data, current, next)
		if err == nil {
			err = m.write(data)
		}
		if err != nil {
			m.mu.Unlock()
			return err
		}
	}
	m.cfg = next
	cbs := append([]func(Config){}, m.onChange...)
	m.mu.Unlock()
	for _, cb := range cbs {
		cb(next)
	}
	return nil
}

func (m *Manager) Save() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	data, err := yaml.Marshal(&m.cfg)
	if err != nil {
		return err
	}
	return m.write(data)
}

func (m *Manager) write(data []byte) error {
	tmp := m.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, m.path)
}

func (m *Manager) ReloadFromDisk() error {
	m.mu.Lock()
	data, err := os.ReadFile(m.path)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	cfg, err := parseConfig(data)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	m.cfg = cfg
	cbs := append([]func(Config){}, m.onChange...)
	m.mu.Unlock()
	for _, cb := range cbs {
		cb(cfg)
	}
	return nil
}

// IsLoopbackHTTPURL requires Zotero Local API to stay on this machine
// so the stored API key is never sent to a remote host by misconfig.
func IsLoopbackHTTPURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "127.0.0.1" || host == "localhost" || host == "::1"
}

// Debounce helper for config file watcher.
func Debounce(d time.Duration, fn func()) func() {
	var mu sync.Mutex
	var t *time.Timer
	return func() {
		mu.Lock()
		defer mu.Unlock()
		if t != nil {
			t.Stop()
		}
		t = time.AfterFunc(d, fn)
	}
}
