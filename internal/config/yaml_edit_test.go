package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSavePreservesYAMLCommentsAndExternalEdits(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	cfg, err := LoadOrCreate()
	if err != nil {
		t.Fatal(err)
	}
	watch := filepath.ToSlash(dir)
	raw := "# user note\nai:\n  profiles:\n    - id: papers\n      provider: openai\n      apiKey: offline-key # keep private\n      model: old-model\n      vendorOption: special\nwatchDirs:\n  - path: '" + watch + "'\n    enable: true\n    collectionId: ABC\n    futureOption: 3 # extension\ncustomBlock: hello\n"
	if err = os.WriteFile(cfg.Path(), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	// The notification may still be pending at the time of this edit.
	err = cfg.Update(func(c *Config) {
		c.AI.Profiles[0].Model = "new-model"
		c.WatchDirs[0].Enable = false
		c.System.StableWaitMs = 60000
	})
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(cfg.Path())
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"# user note", "profiles:", "offline-key # keep private", "vendorOption: special", "futureOption: 3 # extension", "customBlock: hello", "new-model"} {
		if !strings.Contains(string(b), part) {
			t.Errorf("lost YAML field or comment %q", part)
		}
	}
	if err = cfg.ReloadFromDisk(); err != nil {
		t.Fatal(err)
	}
	c := cfg.Get()
	if c.AI.Profiles[0].APIKey != "offline-key" || c.AI.Profiles[0].Model != "new-model" || c.System.StableWaitMs != 60000 || c.WatchDirs[0].CollectionID != "ABC" || c.WatchDirs[0].Enable {
		t.Fatal("wrong values after round trip")
	}
}

func TestFreshSettingsIgnorePreviousConfig(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	base, err := AppDir()
	if err != nil {
		t.Fatal(err)
	}
	previous := filepath.Join(base, "config.yaml")
	const contents = "deepseek:\n  apiKey: example-old-key\n"
	if err := os.WriteFile(previous, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadOrCreate()
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(cfg.Path()) != "settings.yaml" || len(cfg.Get().AI.ActiveProfiles()) != 0 {
		t.Fatal("expected fresh settings")
	}
	b, err := os.ReadFile(previous)
	if err != nil || string(b) != contents {
		t.Fatal("changed unrelated file")
	}
	b, err = os.ReadFile(cfg.Path())
	if err != nil || strings.Contains(string(b), "example-old-key") || !strings.Contains(string(b), "profiles:") {
		t.Fatal("unexpected initial profile settings")
	}
}

func TestLegacyShortStableWaitIsRaisedToOneMinute(t *testing.T) {
	cfg, err := parseConfig([]byte("system:\n  stableWaitMs: 3000\n  stableTimeoutMs: 5000\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.System.StableWaitMs != 60000 || cfg.System.StableTimeoutMs <= cfg.System.StableWaitMs || cfg.System.LogRetentionDays != 30 {
		t.Fatalf("invalid debounce window: %+v", cfg.System)
	}
	keepAll, err := parseConfig([]byte("system:\n  logRetentionDays: 0\n"))
	if err != nil || keepAll.System.LogRetentionDays != 0 {
		t.Fatalf("explicit log retention setting was lost: %+v %v", keepAll.System, err)
	}
}
func TestInvalidPDFRangeCannotEnableFullUpload(t *testing.T) {
	for _, value := range []string{"-1", "51"} {
		if _, err := parseConfig([]byte("system:\n  pdfUploadPages: " + value + "\n")); err == nil {
			t.Fatalf("accepted invalid range %s", value)
		}
	}
}
