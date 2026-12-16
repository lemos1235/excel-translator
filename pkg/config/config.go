package config

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/pelletier/go-toml/v2"
)

const (
	// AppName 与 GUI 框架使用的应用名一致，配置和窗口状态因此落在同一目录。
	AppName  = "OOXML Translator"
	FileName = "config.toml"

	// legacyAppName 是旧版本使用的目录名，只用于迁移已有配置。
	legacyAppName = "OOXML-Translator"
)

const DefaultMaxConcurrentRequests = 4

// AppConfig represents the persistent application configuration.
// It combines settings for LLMService and translation behavior.
type AppConfig struct {
	LLM         LLMConfig         `toml:"llm" json:"llm"`
	Translation TranslationConfig `toml:"translation" json:"translation"`
	Log         LogConfig         `toml:"log" json:"log"`
}

type LLMConfig struct {
	BaseURL string `toml:"base_url" json:"base_url"`
	APIKey  string `toml:"api_key" json:"api_key"`
	Model   string `toml:"model" json:"model"`
	Prompt  string `toml:"prompt" json:"prompt"`
}

type TranslationConfig struct {
	CJKOnly               bool `toml:"cjk_only" json:"cjk_only"`
	MaxConcurrentRequests int  `toml:"max_concurrent_requests" json:"max_concurrent_requests"`
	// ContextAware 为 true 时，翻译前先让模型总结整份文件的背景与术语，
	// 拼进后续每次翻译的提示词。界面上不提供开关，仅可在 config.toml 中关闭。
	ContextAware bool `toml:"context_aware" json:"context_aware"`
}

type LogConfig struct {
	Level    string `toml:"level" json:"level"`
	Disabled bool   `toml:"disabled" json:"disabled"`
}

// DefaultConfig returns the default configuration.
func DefaultConfig() *AppConfig {
	return &AppConfig{
		LLM: LLMConfig{
			BaseURL: "https://api.deepseek.com",
			APIKey:  "",
			Model:   "deepseek-v4-flash",
			Prompt:  "你是专业翻译引擎。请将待翻译文本翻译为简体中文。保留原文中的数字、字母、占位符、标点和换行。若原文已经是中文则原样返回。",
		},
		Translation: TranslationConfig{
			CJKOnly:               false,
			MaxConcurrentRequests: DefaultMaxConcurrentRequests,
			ContextAware:          true,
		},
		Log: LogConfig{
			Level:    "INFO",
			Disabled: false,
		},
	}
}

// Normalize fills invalid or missing values with safe defaults.
func (cfg *AppConfig) Normalize() {
	if cfg.Translation.MaxConcurrentRequests <= 0 {
		cfg.Translation.MaxConcurrentRequests = DefaultMaxConcurrentRequests
	}
	// base_url 不在这里收敛：那是 SDK 的路径拼接约定，属于 llmservice 的职责，
	// 由 NewLLMService 在用的时候归一。config 若反过来 import llmservice，
	// llmservice 将来读配置就会形成 import cycle。
}

// getConfigPath returns the full path to the configuration file.
// It ensures the configuration directory exists.
func getConfigPath() (string, error) {
	configDir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("failed to get user config dir: %w", err)
	}

	appConfigDir := filepath.Join(configDir, AppName)
	if err := os.MkdirAll(appConfigDir, 0755); err != nil {
		return "", fmt.Errorf("failed to create config dir: %w", err)
	}

	path := filepath.Join(appConfigDir, FileName)
	migrateLegacyConfig(filepath.Join(configDir, legacyAppName, FileName), path)
	return path, nil
}

// migrateLegacyConfig 把旧目录下的配置文件移到新路径。
// 仅当新路径还没有配置而旧路径有时才移动；失败时保持原样，
// 新路径不存在则按默认配置启动，不影响使用。
func migrateLegacyConfig(legacyPath, path string) {
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		return
	}
	if _, err := os.Stat(legacyPath); err != nil {
		return
	}
	if err := os.Rename(legacyPath, path); err != nil {
		return
	}
	// 旧目录空了就顺手删掉；非空时 os.Remove 会失败，保留即可。
	_ = os.Remove(filepath.Dir(legacyPath))
}

// Load reads the configuration from the config file.
// If the file doesn't exist, it returns the default configuration.
func Load() (*AppConfig, error) {
	path, err := getConfigPath()
	if err != nil {
		return nil, err
	}

	if _, err := os.Stat(path); os.IsNotExist(err) {
		// File doesn't exist, return default config
		return DefaultConfig(), nil
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read config file: %w", err)
	}

	return parse(data)
}

// parse 在默认配置之上解析 data：配置文件里缺少的键保留默认值，
// 这样旧版本写出的配置在新增配置项后仍能拿到正确的默认值（而不是零值）。
func parse(data []byte) (*AppConfig, error) {
	cfg := DefaultConfig()
	if err := toml.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("failed to parse config file: %w", err)
	}

	cfg.Normalize()
	return cfg, nil
}

// Save writes the configuration to the config file.
func Save(cfg *AppConfig) error {
	path, err := getConfigPath()
	if err != nil {
		return err
	}

	cfg.Normalize()

	data, err := toml.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("failed to marshal config: %w", err)
	}

	// 0600: read/write for user only
	if err := os.WriteFile(path, data, 0600); err != nil {
		return fmt.Errorf("failed to write config file: %w", err)
	}

	return nil
}
