// Package inlinetag 定义段落内格式标记（占位符）的格式与解析规则。
//
// 一个段落里格式不同的 run 合成一条待翻译文本时，非主格式的 run 用一对标记包住，
// 例如 "The [[OPEN_001]]directors[[CLOSE_001]] were ..."。模型需原样保留标记，
// 回填时按标记把译文切回各个 run（与 Trados、memoQ 等 CAT 工具的做法相同）。
// textextractor 负责生成和回填，llmservice 负责校验模型输出、不合格时重试。
package inlinetag

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
)

// tagRe 宽松匹配标记：模型偶尔会在标记内加空格，或在中文语境里写成全角方括号。
var tagRe = regexp.MustCompile(`(?:\[\[|［［)\s*(OPEN|CLOSE)_(\d+)\s*(?:\]\]|］］)`)

// looseTagRe 只用于检测和删除，不参与校验：模型改坏的写法（单层括号、中文方头括号、
// 缺括号等）也要能删干净，不能把标记文字写进文档。
var looseTagRe = regexp.MustCompile(`(?:[\[［【]+\s*)?\b(?:OPEN|CLOSE)_\d+\b(?:\s*[\]］】]+)?`)

// Open 返回编号为 id（从 1 开始）的开始标记。
func Open(id int) string { return fmt.Sprintf("[[OPEN_%03d]]", id) }

// Close 返回编号为 id 的结束标记。
func Close(id int) string { return fmt.Sprintf("[[CLOSE_%03d]]", id) }

// HasTags 判断文本中是否含有 Strip 会删除的内容（包括改坏的标记写法）。
// 原文本身含有这类文字时不能再加标记，否则回退时会被当作标记删掉。
func HasTags(s string) bool { return looseTagRe.MatchString(s) }

// Strip 删除文本中的全部标记，包括被改坏的写法。
func Strip(s string) string { return looseTagRe.ReplaceAllString(s, "") }

// Valid 判断 s 是否含有一组完整、合规的标记（编号 1..n 各一对、先开后闭、互不嵌套），
// 即是否为 textextractor 生成的带标记文本。原文里碰巧出现的标记样文字不算。
func Valid(s string) bool {
	n := Count(s)
	if n == 0 {
		return false
	}
	_, err := Parse(s, n)
	return err == nil
}

// Count 返回文本中开始标记的个数，即源文本使用的标记编号 1..n 中的 n。
func Count(s string) int {
	n := 0
	for _, m := range tagRe.FindAllStringSubmatch(s, -1) {
		if m[1] == "OPEN" {
			n++
		}
	}
	return n
}

// Piece 是按标记切分出的一段文本。ID 为 0 表示不在任何标记内（主格式）。
type Piece struct {
	ID   int
	Text string
}

// ErrMismatch 表示译文中的标记与原文不一致（丢失、重复、改号、嵌套或交错）。
var ErrMismatch = errors.New("inline tags do not match the source")

// Parse 按标记切分 s，并要求编号 1..n 的每对标记恰好出现一次、先开后闭、互不嵌套。
// 不满足时返回 ErrMismatch。
func Parse(s string, n int) ([]Piece, error) {
	var pieces []Piece
	seen := make([]bool, n+1)
	current := 0 // 当前所在标记的编号，0 表示不在标记内
	last := 0

	emit := func(text string) {
		if text != "" {
			pieces = append(pieces, Piece{ID: current, Text: text})
		}
	}

	for _, m := range tagRe.FindAllStringSubmatchIndex(s, -1) {
		emit(s[last:m[0]])
		last = m[1]

		kind := s[m[2]:m[3]]
		id, err := strconv.Atoi(s[m[4]:m[5]])
		if err != nil || id < 1 || id > n {
			return nil, fmt.Errorf("%w: unknown tag %q", ErrMismatch, s[m[0]:m[1]])
		}
		switch kind {
		case "OPEN":
			if current != 0 {
				return nil, fmt.Errorf("%w: tag %d opened inside tag %d", ErrMismatch, id, current)
			}
			if seen[id] {
				return nil, fmt.Errorf("%w: tag %d opened twice", ErrMismatch, id)
			}
			seen[id] = true
			current = id
		case "CLOSE":
			if current != id {
				return nil, fmt.Errorf("%w: tag %d closed without being open", ErrMismatch, id)
			}
			current = 0
		}
	}
	emit(s[last:])

	if current != 0 {
		return nil, fmt.Errorf("%w: tag %d is never closed", ErrMismatch, current)
	}
	for id := 1; id <= n; id++ {
		if !seen[id] {
			return nil, fmt.Errorf("%w: tag %d is missing", ErrMismatch, id)
		}
	}
	return pieces, nil
}

// Validate 检查 translated 是否完整保留了 source 中的标记。source 不含合规的标记
// （见 Valid）时总是通过：那只是普通文字，不是我们生成的标记。
func Validate(source, translated string) error {
	if !Valid(source) {
		return nil
	}
	_, err := Parse(translated, Count(source))
	return err
}
