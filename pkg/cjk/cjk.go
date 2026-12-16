// Package cjk 判断中日韩文字：汉字、日文假名、韩文谚文。
//
// 按 Unicode 的文字（script）属性判断，而不是手写码段：扩展区汉字、半角片假名、
// 片假名音标扩展、谚文字母都在内；中点「・」、长音符「ー」、浊音符「゛」属于
// 通用文字（Common），中文等文本里也会出现，不算作中日韩文字。
package cjk

import "unicode"

// Is 判断 r 是否为汉字、假名或谚文。
func Is(r rune) bool {
	// 中日韩文字都不低于 U+1100（谚文字母起点）：拉丁文等常见文本在此直接返回，
	// 不必对四张码表逐一二分查找。
	if r < 0x1100 {
		return false
	}
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul)
}

// Contains 判断 s 是否含有中日韩文字，见 Is。
func Contains(s string) bool {
	for _, r := range s {
		if Is(r) {
			return true
		}
	}
	return false
}
