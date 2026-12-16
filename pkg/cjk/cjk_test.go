package cjk

import "testing"

func TestIs(t *testing.T) {
	for _, r := range []rune{'字', '々', '〇', '𠀀', 'あ', 'ア', 'ｱ', 'ㇰ', '한', 'ᄀ', 'ㄱ'} {
		if !Is(r) {
			t.Errorf("Is(%q) = false, want true", r)
		}
	}
	// 中点、长音符、浊音符属于通用文字，中文里也会用到。
	for _, r := range []rune{'A', '1', '・', 'ー', 'ｰ', '゛', '。', '，', 'ก'} {
		if Is(r) {
			t.Errorf("Is(%q) = true, want false", r)
		}
	}
}

func TestContains(t *testing.T) {
	cases := map[string]bool{
		"":            false,
		"Hello":       false,
		"A・B":         false,
		"Hello 世界":    true,
		"ｶﾀｶﾅ":        true,
		"2024 — Q3 ー": false,
	}
	for s, want := range cases {
		if got := Contains(s); got != want {
			t.Errorf("Contains(%q) = %v, want %v", s, got, want)
		}
	}
}
