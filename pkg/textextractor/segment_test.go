package textextractor

import (
	"strings"
	"testing"
)

const docxPart = "word/document.xml"

func extractApply(t *testing.T, content string, translate func(string) string) ([]ExtractionItem, string) {
	t.Helper()
	e := NewExtractor(ExtractorConfig{})
	out, items, err := e.Extract(content, docxPart)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	translations := make([]string, len(items))
	for i, item := range items {
		translations[i] = translate(item.Text)
	}
	result, err := e.Apply(out, docxPart, items, translations)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	return items, result
}

func TestSegment_TagsAndRebuildsRuns(t *testing.T) {
	content := `<w:p><w:r><w:t xml:space="preserve">The </w:t></w:r><w:r><w:rPr><w:b/></w:rPr><w:t>directors</w:t></w:r><w:r><w:t xml:space="preserve"> were present.</w:t></w:r></w:p>`
	items, result := extractApply(t, content, func(string) string {
		return "[[OPEN_001]]董事[[CLOSE_001]]均出席。"
	})

	if len(items) != 1 || items[0].Text != "The [[OPEN_001]]directors[[CLOSE_001]] were present." {
		t.Fatalf("items = %+v", items)
	}
	want := `<w:p><w:r><w:rPr><w:b/></w:rPr><w:t xml:space="preserve">董事</w:t></w:r><w:r><w:t xml:space="preserve">均出席。</w:t></w:r></w:p>`
	if result != want {
		t.Errorf("result =\n%s\nwant\n%s", result, want)
	}
}

func TestSegment_KeepsEdgeBlankRuns(t *testing.T) {
	blank := `<w:r><w:rPr><w:u w:val="single"/></w:rPr><w:t xml:space="preserve">          </w:t></w:r>`
	content := `<w:p><w:r><w:t>Name:</w:t></w:r>` + blank + `</w:p>`
	items, result := extractApply(t, content, func(string) string { return "姓名：" })

	if len(items) != 1 || items[0].Text != "Name:" {
		t.Fatalf("items = %+v", items)
	}
	if !strings.Contains(result, blank) {
		t.Errorf("underlined blank was lost: %s", result)
	}
}

func TestSegment_TagsInnerBlankRunWithOwnFormat(t *testing.T) {
	content := `<w:p><w:r><w:t>Sign</w:t></w:r><w:r><w:rPr><w:u w:val="single"/></w:rPr><w:t xml:space="preserve">    </w:t></w:r><w:r><w:t>here</w:t></w:r></w:p>`
	items, _ := extractApply(t, content, func(s string) string { return s })

	if len(items) != 1 || items[0].Text != "Sign[[OPEN_001]]    [[CLOSE_001]]here" {
		t.Fatalf("items = %+v", items)
	}
}

func TestSegment_BaseFormatStaysOutsideHyperlink(t *testing.T) {
	content := `<w:p><w:r><w:t xml:space="preserve">See </w:t></w:r><w:hyperlink r:id="rId5"><w:r><w:rPr><w:rStyle w:val="Hyperlink"/></w:rPr><w:t>the full documentation page</w:t></w:r></w:hyperlink></w:p>`

	items, result := extractApply(t, content, func(string) string { return "参见完整文档页面" }) // tags lost
	if len(items) != 1 || items[0].Text != "See [[OPEN_001]]the full documentation page[[CLOSE_001]]" {
		t.Fatalf("items = %+v", items)
	}
	if strings.Contains(result, "<w:hyperlink") {
		t.Errorf("fallback put the sentence in the hyperlink: %s", result)
	}

	_, result = extractApply(t, content, func(string) string { return "参见[[OPEN_001]]完整文档页面[[CLOSE_001]]" })
	want := `<w:p><w:r><w:t xml:space="preserve">参见</w:t></w:r><w:hyperlink r:id="rId5"><w:r><w:rPr><w:rStyle w:val="Hyperlink"/></w:rPr><w:t xml:space="preserve">完整文档页面</w:t></w:r></w:hyperlink></w:p>`
	if result != want {
		t.Errorf("result =\n%s\nwant\n%s", result, want)
	}
}
