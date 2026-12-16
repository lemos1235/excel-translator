package textextractor

import (
	"html"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"ooxmltranslator/pkg/inlinetag"
)

// Segments: after mergeRuns, adjacent simple runs that remain separate have different
// formatting (e.g. one bold word in a sentence). Instead of translating each run on its own,
// the whole run sequence becomes one item: the dominant ("base") format is left untagged and
// every other run is wrapped in inline tags, e.g. "The [[OPEN_001]]directors[[CLOSE_001]] were".
// Apply splits the translation back into runs by those tags; if the model broke the tags, the
// whole translation goes into a single run with the base format.

// segmentRun is the formatting of one run: its opening tag, its properties element and the
// wrapper (DOCX hyperlink) it sits in, as an index into segment.wraps (0 = none).
type segmentRun struct {
	open string
	rPr  string
	wrap int
}

// segment describes how to rebuild a run sequence from its translation.
type segment struct {
	format *runFormat
	base   segmentRun
	tagged []segmentRun // tagged[id-1] is the run wrapped by tag id
	wraps  []string     // opening tags of the wrappers; wraps[i-1] is wrapper i
}

// render rebuilds the run sequence for the translated text. Consecutive pieces that belong
// to the same wrapper share one wrapper element.
func (s *segment) render(translated string) string {
	pieces, err := inlinetag.Parse(translated, len(s.tagged))
	if err != nil {
		// The model lost or altered the tags: keep the sentence whole in the base format.
		pieces = []inlinetag.Piece{{Text: inlinetag.Strip(translated)}}
	}
	if len(pieces) == 0 {
		pieces = []inlinetag.Piece{{}}
	}

	var sb strings.Builder
	wrap := 0
	for _, p := range pieces {
		run := s.base
		if p.ID > 0 {
			run = s.tagged[p.ID-1]
		}
		if run.wrap != wrap {
			if wrap != 0 {
				sb.WriteString(s.format.wrapClose)
			}
			if run.wrap != 0 {
				sb.WriteString(s.wraps[run.wrap-1])
			}
			wrap = run.wrap
		}
		sb.WriteString(s.format.build(run.open, run.rPr, html.EscapeString(p.Text)))
	}
	if wrap != 0 {
		sb.WriteString(s.format.wrapClose)
	}
	return sb.String()
}

// segmentScan finds run sequences in one XML part.
type segmentScan struct {
	content string
	f       *runFormat
	matches [][]int
}

// gapToken is a wrapper tag found between two runs.
type gapToken struct {
	open string // opening tag; empty for a closing tag
}

// gap parses the text between two runs. It succeeds only when that text consists of
// whitespace and wrapper tags.
func (sc *segmentScan) gap(text string) ([]gapToken, bool) {
	var tokens []gapToken
	for {
		text = strings.TrimLeftFunc(text, unicode.IsSpace)
		if text == "" {
			return tokens, true
		}
		if sc.f.wrapOpen == nil {
			return nil, false
		}
		if strings.HasPrefix(text, sc.f.wrapClose) {
			tokens = append(tokens, gapToken{})
			text = text[len(sc.f.wrapClose):]
			continue
		}
		loc := sc.f.wrapOpen.FindStringIndex(text)
		if loc == nil {
			return nil, false
		}
		tokens = append(tokens, gapToken{open: text[:loc[1]]})
		text = text[loc[1]:]
	}
}

// openBefore reports a wrapper opening tag that ends right before pos (ignoring whitespace).
func (sc *segmentScan) openBefore(pos int) (start int, tag string, ok bool) {
	if sc.f.wrapOpen == nil {
		return 0, "", false
	}
	end := len(strings.TrimRightFunc(sc.content[:pos], unicode.IsSpace))
	lt := strings.LastIndexByte(sc.content[:end], '<')
	if lt < 0 {
		return 0, "", false
	}
	if loc := sc.f.wrapOpen.FindStringIndex(sc.content[lt:end]); loc != nil && lt+loc[1] == end {
		return lt, sc.content[lt:end], true
	}
	return 0, "", false
}

// blank reports whether the run matched by m has only whitespace text.
func (sc *segmentScan) blank(m []int) bool {
	return strings.TrimSpace(html.UnescapeString(sc.content[m[4]:m[5]])) == ""
}

// closeAfter reports a wrapper closing tag that starts right after pos (ignoring whitespace).
func (sc *segmentScan) closeAfter(pos int) (end int, ok bool) {
	if sc.f.wrapOpen == nil {
		return 0, false
	}
	rest := strings.TrimLeftFunc(sc.content[pos:], unicode.IsSpace)
	if !strings.HasPrefix(rest, sc.f.wrapClose) {
		return 0, false
	}
	return len(sc.content) - len(rest) + len(sc.f.wrapClose), true
}

// findSegments returns one item per sequence of two or more adjacent simple runs, in
// document order. Runs may be separated by whitespace and, where the format has one, by
// wrapper tags (DOCX hyperlinks); a sequence only covers wrappers that open and close within
// it, so the rebuilt XML stays well-formed. Sequences whose text fails accept are dropped
// (left untouched), and sequences whose text already looks like inline tags are skipped so
// their runs are extracted individually instead.
func findSegments(content string, f *runFormat, accept func(string) bool) []ExtractionItem {
	sc := &segmentScan{content: content, f: f, matches: f.run.FindAllStringSubmatchIndex(content, -1)}
	var items []ExtractionItem

	for i := 0; i < len(sc.matches); {
		type member struct {
			match []int
			wrap  int
		}
		var (
			members []member
			wraps   []string
			wrap    int // wrapper the current run is in (index into wraps, 0 = none)
			start   = sc.matches[i][0]
		)
		if s, tag, ok := sc.openBefore(start); ok {
			start = s
			wraps = append(wraps, tag)
			wrap = 1
		}

		// keep/end: the longest prefix of members that leaves no wrapper open.
		keep, end := 0, 0
		j := i
		for ; j < len(sc.matches); j++ {
			if j > i {
				tokens, ok := sc.gap(content[sc.matches[j-1][1]:sc.matches[j][0]])
				balanced := ok
				for _, t := range tokens {
					if !balanced {
						break
					}
					if t.open == "" {
						balanced = wrap != 0
						wrap = 0
					} else {
						balanced = wrap == 0
						wraps = append(wraps, t.open)
						wrap = len(wraps)
					}
				}
				if !balanced {
					break
				}
			}
			members = append(members, member{match: sc.matches[j], wrap: wrap})
			if wrap == 0 {
				keep, end = len(members), sc.matches[j][1]
			}
		}
		if wrap != 0 {
			if closeEnd, ok := sc.closeAfter(members[len(members)-1].match[1]); ok {
				keep, end = len(members), closeEnd
			}
		}

		// Leave blank runs at either edge out of the segment: the translation is trimmed, so they
		// would vanish along with their formatting (e.g. an underlined fill-in blank after a label).
		// Only unwrapped runs whose neighbour is also unwrapped are dropped, so that the remaining
		// span still starts and ends outside any wrapper.
		kept := members[:keep]
		for len(kept) >= 2 && kept[0].wrap == 0 && kept[1].wrap == 0 && sc.blank(kept[0].match) {
			kept = kept[1:]
			start = kept[0].match[0]
		}
		for n := len(kept); n >= 2 && kept[n-1].wrap == 0 && kept[n-2].wrap == 0 && sc.blank(kept[n-1].match); n-- {
			kept = kept[:n-1]
			end = kept[n-2].match[1]
		}

		if len(kept) >= 2 {
			runs := make([]segmentRun, len(kept))
			matches := make([][]int, len(kept))
			for k, m := range kept {
				matches[k] = m.match
				runs[k].wrap = m.wrap
			}
			if item, ok := buildSegment(content, f, matches, runs, wraps, start, end); ok && accept(inlinetag.Strip(item.Text)) {
				items = append(items, item)
			}
		}
		i = j
	}
	return items
}

func buildSegment(content string, f *runFormat, matches [][]int, runs []segmentRun, wraps []string, start, end int) (ExtractionItem, bool) {
	keys := make([]string, len(matches))
	texts := make([]string, len(matches))
	weight := make(map[string]int)
	for i, m := range matches {
		openEnd := strings.IndexByte(content[m[0]:], '>') + m[0] + 1
		runs[i].open = content[m[0]:openEnd]
		if m[2] >= 0 {
			runs[i].rPr = content[m[2]:m[3]]
		}
		texts[i] = html.UnescapeString(content[m[4]:m[5]])
		if inlinetag.HasTags(texts[i]) {
			return ExtractionItem{}, false
		}
		// Runs in different wrappers never share a format: each hyperlink keeps its own runs.
		keys[i] = strconv.Itoa(runs[i].wrap) + "|" + f.ignore.ReplaceAllString(runs[i].rPr, "")
		weight[keys[i]] += utf8.RuneCountInString(strings.TrimSpace(texts[i]))
	}

	// The base format is the one carrying the most text; ties go to the earliest run. Runs
	// outside any wrapper are preferred: untagged text (and, if the tags break, the whole
	// translation) goes into the base run, which must not turn the sentence into a hyperlink.
	base := -1
	for i := range keys {
		if runs[i].wrap != 0 {
			continue
		}
		if base < 0 || weight[keys[i]] > weight[keys[base]] {
			base = i
		}
	}
	if base < 0 {
		base = 0
	}

	seg := &segment{format: f, base: runs[base], wraps: wraps}
	var text strings.Builder
	for i, r := range runs {
		// Blank runs are tagged like any other when their formatting differs, since formatting
		// such as underline or highlight is visible on whitespace too.
		if keys[i] == keys[base] {
			text.WriteString(texts[i])
			continue
		}
		seg.tagged = append(seg.tagged, r)
		id := len(seg.tagged)
		text.WriteString(inlinetag.Open(id))
		text.WriteString(texts[i])
		text.WriteString(inlinetag.Close(id))
	}

	return ExtractionItem{
		Text:       text.String(),
		MatchStart: start,
		MatchEnd:   end,
		TextStart:  start,
		TextEnd:    end,
		segment:    seg,
	}, true
}
