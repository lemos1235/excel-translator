package config

import "testing"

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
