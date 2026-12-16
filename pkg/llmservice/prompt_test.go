package llmservice

import (
	"strings"
	"testing"
)

func TestBuildPromptWithoutContext(t *testing.T) {
	s := &LLMService{config: LLMServiceConfig{Prompt: "翻译为简体中文。"}}
	instructions, input := s.buildPrompt("Hello")
	if strings.Contains(instructions, "<文档背景>") {
		t.Error("未设置背景时不应出现背景块")
	}
	if want := "翻译为简体中文。\n\n" + translationGuardrail; instructions != want {
		t.Errorf("instructions = %q, want %q", instructions, want)
	}
	if !strings.Contains(input, "Hello") {
		t.Errorf("input 应包含原文: %q", input)
	}
}

func TestBuildPromptWithContext(t *testing.T) {
	s := &LLMService{config: LLMServiceConfig{Prompt: "翻译为简体中文。"}}
	s.SetDocumentContext("  文档类型与主题：季度财报\n术语表（原文 => 译文）：\n- Revenue => 营业收入  ")

	instructions, input := s.buildPrompt("Revenue")
	promptAt := strings.Index(instructions, "翻译为简体中文。")
	contextAt := strings.Index(instructions, "<文档背景>\n文档类型与主题：季度财报")
	guardAt := strings.Index(instructions, translationGuardrail)
	if promptAt != 0 || contextAt <= promptAt || guardAt <= contextAt {
		t.Errorf("顺序应为 提示词 → 背景 → 护栏，got:\n%s", instructions)
	}
	if !strings.HasSuffix(instructions, translationGuardrail) {
		t.Error("护栏必须位于最后")
	}
	if strings.Contains(input, "文档背景") {
		t.Error("背景应放在 instructions 而非 input")
	}

	// 同一文件的不同文本，instructions 必须逐字相同，前缀缓存才能命中。
	other, _ := s.buildPrompt("Cost")
	if other != instructions {
		t.Error("不同文本的 instructions 应完全一致")
	}
}

func TestBuildPromptContextWithEmptyUserPrompt(t *testing.T) {
	s := &LLMService{}
	s.SetDocumentContext("背景")
	instructions, _ := s.buildPrompt("x")
	if !strings.HasPrefix(instructions, "<文档背景>") || !strings.HasSuffix(instructions, translationGuardrail) {
		t.Errorf("unexpected instructions: %q", instructions)
	}
}
