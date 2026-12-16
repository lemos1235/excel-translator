package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseKeepsDefaultsForMissingKeys(t *testing.T) {
	// 旧版本写出的配置没有 context_aware，读出来应保持默认开启。
	old := []byte(`
[llm]
base_url = "https://example.com"
model = "m"

[translation]
cjk_only = true
max_concurrent_requests = 2
`)
	cfg, err := parse(old)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Translation.ContextAware {
		t.Error("缺少 context_aware 时应默认开启")
	}
	if !cfg.Translation.CJKOnly || cfg.Translation.MaxConcurrentRequests != 2 {
		t.Errorf("显式配置的值应被保留: %+v", cfg.Translation)
	}
}

func TestParseContextAwareCanBeDisabled(t *testing.T) {
	cfg, err := parse([]byte("[translation]\ncontext_aware = false\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Translation.ContextAware {
		t.Error("显式 context_aware = false 应关闭")
	}
}

func TestParseExplicitEmptyPromptIsKept(t *testing.T) {
	cfg, err := parse([]byte("[llm]\nprompt = \"\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.LLM.Prompt != "" {
		t.Errorf("显式置空的 prompt 不应被默认值覆盖，got %q", cfg.LLM.Prompt)
	}
}

func TestMigrateLegacyConfig(t *testing.T) {
	root := t.TempDir()
	legacy := filepath.Join(root, legacyAppName, FileName)
	path := filepath.Join(root, AppName, FileName)
	for _, p := range []string{legacy, path} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(legacy, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}

	migrateLegacyConfig(legacy, path)

	got, err := os.ReadFile(path)
	if err != nil || string(got) != "old" {
		t.Fatalf("config not migrated: %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Dir(legacy)); !os.IsNotExist(err) {
		t.Fatalf("empty legacy dir should be removed, stat err = %v", err)
	}
}

func TestMigrateLegacyConfigKeepsExisting(t *testing.T) {
	root := t.TempDir()
	legacy := filepath.Join(root, legacyAppName, FileName)
	path := filepath.Join(root, AppName, FileName)
	for p, content := range map[string]string{legacy: "old", path: "new"} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	migrateLegacyConfig(legacy, path)

	if got, _ := os.ReadFile(path); string(got) != "new" {
		t.Fatalf("existing config overwritten: %q", got)
	}
	if got, _ := os.ReadFile(legacy); string(got) != "old" {
		t.Fatalf("legacy config should be left alone: %q", got)
	}
}
