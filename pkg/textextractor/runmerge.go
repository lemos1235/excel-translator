package textextractor

import (
	"regexp"
	"strings"
)

// Run merging: Word and PowerPoint often split a sentence with uniform formatting into
// many runs (revision ids, spell-check marks, language hints). Translating each run
// separately breaks the sentence apart, so adjacent runs whose formatting is effectively
// identical are merged into one before extraction.

var (
	// A "simple" DOCX run: optional <w:rPr> followed by exactly one <w:t>.
	// The rPr body may not contain "</w:rP", so the match can never span past the run's own
	// </w:rPr> (runs with nested rPr such as <w:rPrChange> are therefore left untouched).
	docxSimpleRunRegex = regexp.MustCompile(
		`<w:r(?:\s[^>]*)?>` +
			`(<w:rPr>(?:[^<]|<[^/]|</[^w]|</w:[^r]|</w:r[^P])*</w:rPr>)?` +
			`<w:t(?:\s[^>]*)?>([^<]*)</w:t></w:r>`)

	// A "simple" PPTX run: optional <a:rPr> (self-closing or with children) and one <a:t>.
	pptxSimpleRunRegex = regexp.MustCompile(
		`<a:r(?:\s[^>]*)?>` +
			`(<a:rPr\b[^>]*/>|<a:rPr\b[^>]*[^/]>(?:[^<]|<[^/]|</[^a]|</a:[^r]|</a:r[^P])*</a:rPr>|<a:rPr>(?:[^<]|<[^/]|</[^a]|</a:[^r]|</a:r[^P])*</a:rPr>)?` +
			`<a:t>([^<]*)</a:t></a:r>`)

	// Markers that carry no formatting and only fragment runs.
	docxNoiseRegex = regexp.MustCompile(`<w:proofErr\b[^>]*/>|<w:lastRenderedPageBreak\s*/>`)

	// Formatting-irrelevant parts ignored when comparing run properties.
	docxRPrIgnoreRegex = regexp.MustCompile(`\s+w:(?:rsid[A-Za-z]*|hint)="[^"]*"|<w:lang\b[^>]*/>|<w:noProof\s*/>`)
	pptxRPrIgnoreRegex = regexp.MustCompile(`\s+(?:lang|altLang|dirty|err|smtClean|smtId|noProof)="[^"]*"`)

	// Ignored parts that still affect rendering (font slot selection, language). When the
	// merged runs disagree on them, they are dropped from the merged run so it inherits the
	// paragraph/style value instead of applying the first run's value to all the text.
	docxRPrConflictRegex = regexp.MustCompile(`\s+w:hint="[^"]*"|<w:lang\b[^>]*/>`)
	pptxRPrConflictRegex = regexp.MustCompile(`\s+(?:lang|altLang)="[^"]*"`)
)

// runFormat describes how to recognize, compare and rebuild runs of one markup dialect.
type runFormat struct {
	run      *regexp.Regexp // simple run; group 1 = rPr (optional), group 2 = text
	ignore   *regexp.Regexp // stripped from rPr before comparing runs
	conflict *regexp.Regexp // stripped from the merged rPr when the runs disagree on it
	build    func(open, rPr, text string) string

	// Optional wrapper element around runs (DOCX <w:hyperlink>) that a segment may span.
	// PPTX has none: its hyperlinks live inside rPr and so already take part in comparison.
	wrapOpen  *regexp.Regexp // opening tag, matched at the start of the text it is given
	wrapClose string         // closing tag
}

var (
	docxRunFormat = runFormat{
		run:      docxSimpleRunRegex,
		ignore:   docxRPrIgnoreRegex,
		conflict: docxRPrConflictRegex,
		build: func(open, rPr, text string) string {
			return open + rPr + `<w:t xml:space="preserve">` + text + `</w:t></w:r>`
		},
		wrapOpen:  regexp.MustCompile(`^<w:hyperlink\b(?:[^>"/]|"[^"]*"|/[^>])*>`),
		wrapClose: `</w:hyperlink>`,
	}
	pptxRunFormat = runFormat{
		run:      pptxSimpleRunRegex,
		ignore:   pptxRPrIgnoreRegex,
		conflict: pptxRPrConflictRegex,
		build: func(open, rPr, text string) string {
			return open + rPr + `<a:t>` + text + `</a:t></a:r>`
		},
	}
)

// mergeDocxRuns merges adjacent DOCX runs with equivalent formatting.
func mergeDocxRuns(content string) string {
	content = docxNoiseRegex.ReplaceAllString(content, "")
	return mergeRuns(content, docxRunFormat)
}

// mergePptxRuns merges adjacent PPTX (DrawingML) runs with equivalent formatting.
func mergePptxRuns(content string) string {
	return mergeRuns(content, pptxRunFormat)
}

// mergeRuns groups simple runs that are adjacent (separated by whitespace at most) and share
// the same normalized properties, and rewrites each group of two or more as a single run
// that keeps the first run's opening tag and properties.
func mergeRuns(content string, f runFormat) string {
	matches := f.run.FindAllStringSubmatchIndex(content, -1)
	if len(matches) < 2 {
		return content
	}

	rPrOf := func(m []int) string {
		if m[2] < 0 {
			return ""
		}
		return content[m[2]:m[3]]
	}
	keyOf := func(m []int) string {
		return f.ignore.ReplaceAllString(rPrOf(m), "")
	}

	var sb strings.Builder
	sb.Grow(len(content))
	last := 0

	for i := 0; i < len(matches); {
		j := i + 1
		key := keyOf(matches[i])
		for j < len(matches) &&
			strings.TrimSpace(content[matches[j-1][1]:matches[j][0]]) == "" &&
			keyOf(matches[j]) == key {
			j++
		}
		if j-i < 2 {
			i = j
			continue
		}

		first := matches[i]
		rPr := rPrOf(first)
		conflictOf := func(m []int) string {
			return strings.Join(f.conflict.FindAllString(rPrOf(m), -1), "")
		}
		firstConflict := conflictOf(first)
		conflicting := false
		var text strings.Builder
		for _, m := range matches[i:j] {
			text.WriteString(content[m[4]:m[5]])
			if !conflicting && conflictOf(m) != firstConflict {
				conflicting = true
			}
		}
		if conflicting {
			rPr = f.conflict.ReplaceAllString(rPr, "")
		}
		// Opening tag of the first run, e.g. <w:r w:rsidR="...">.
		openEnd := strings.IndexByte(content[first[0]:], '>') + first[0] + 1

		sb.WriteString(content[last:first[0]])
		sb.WriteString(f.build(content[first[0]:openEnd], rPr, text.String()))
		last = matches[j-1][1]
		i = j
	}

	if last == 0 {
		return content
	}
	sb.WriteString(content[last:])
	return sb.String()
}
