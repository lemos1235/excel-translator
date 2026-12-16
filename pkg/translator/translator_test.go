package translator

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ooxmltranslator/pkg/doccontext"
	"ooxmltranslator/pkg/logger"
)

type mockEngine struct {
	delay       time.Duration
	failAt      map[string]error
	calls       atomic.Int64
	inFlight    atomic.Int64
	maxInFlight atomic.Int64
}

func (m *mockEngine) Translate(ctx context.Context, text string) (string, error) {
	m.calls.Add(1)
	cur := m.inFlight.Add(1)
	for {
		old := m.maxInFlight.Load()
		if cur <= old || m.maxInFlight.CompareAndSwap(old, cur) {
			break
		}
	}
	defer m.inFlight.Add(-1)

	if m.delay > 0 {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(m.delay):
		}
	}

	if err, ok := m.failAt[text]; ok {
		return "", err
	}
	return "T:" + text, nil
}

func TestTranslateFileTexts_PreservesOrderAndProgress(t *testing.T) {
	engine := &mockEngine{delay: 20 * time.Millisecond}
	var (
		mu       sync.Mutex
		progress []int
		totals   []int
	)

	tr := NewTranslator(context.Background(), engine, TranslationCallbacks{
		OnProgress: func(phase string, done, total int) {
			mu.Lock()
			defer mu.Unlock()
			progress = append(progress, done)
			totals = append(totals, total)
		},
	}, 4)

	texts := []string{"a", "b", "c", "d", "e", "f", "g", "h"}
	got, err := tr.TranslateFileTexts("sheet1.xml", texts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(got) != len(texts) {
		t.Fatalf("len(got)=%d, want %d", len(got), len(texts))
	}
	for i, text := range texts {
		want := "T:" + text
		if got[i] != want {
			t.Errorf("got[%d]=%q, want %q", i, got[i], want)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if len(progress) != len(texts) {
		t.Fatalf("progress callbacks=%d, want %d", len(progress), len(texts))
	}
	seen := make(map[int]bool, len(progress))
	for i, d := range progress {
		if d < 1 || d > len(texts) {
			t.Errorf("progress[%d]=%d out of range", i, d)
		}
		if seen[d] {
			t.Errorf("duplicate done value %d", d)
		}
		seen[d] = true
		if totals[i] != len(texts) {
			t.Errorf("total[%d]=%d, want %d", i, totals[i], len(texts))
		}
	}
	for i := 1; i <= len(texts); i++ {
		if !seen[i] {
			t.Errorf("missing done value %d", i)
		}
	}

	if engine.maxInFlight.Load() < 2 {
		t.Fatalf("expected concurrent calls, maxInFlight=%d", engine.maxInFlight.Load())
	}
}

func TestTranslateFileTexts_UsesCache(t *testing.T) {
	engine := &mockEngine{}
	tr := NewTranslator(context.Background(), engine, TranslationCallbacks{}, 4)

	// 先填充缓存
	if _, err := tr.TranslateFileTexts("doc.xml", []string{"x", "y"}); err != nil {
		t.Fatalf("seed cache: %v", err)
	}
	if engine.calls.Load() != 2 {
		t.Fatalf("seed engine calls=%d, want 2", engine.calls.Load())
	}

	texts := []string{"x", "y", "x", "y", "x"}
	got, err := tr.TranslateFileTexts("doc.xml", texts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for i, text := range texts {
		if got[i] != "T:"+text {
			t.Errorf("got[%d]=%q", i, got[i])
		}
	}
	// 第二次应全部命中缓存
	if engine.calls.Load() != 2 {
		t.Fatalf("engine calls=%d, want 2 (cache hits)", engine.calls.Load())
	}
}

func TestTranslateFileTexts_FirstErrorStops(t *testing.T) {
	engine := &mockEngine{
		delay:  10 * time.Millisecond,
		failAt: map[string]error{"bad": errors.New("boom")},
	}
	tr := NewTranslator(context.Background(), engine, TranslationCallbacks{}, 4)

	texts := make([]string, 20)
	for i := range texts {
		texts[i] = fmt.Sprintf("t%d", i)
	}
	texts[3] = "bad"

	_, err := tr.TranslateFileTexts("err.xml", texts)
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestTranslateFileTexts_Cancel(t *testing.T) {
	engine := &mockEngine{delay: 200 * time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	tr := NewTranslator(ctx, engine, TranslationCallbacks{}, 4)

	texts := []string{"a", "b", "c", "d", "e", "f"}
	errCh := make(chan error, 1)
	go func() {
		_, err := tr.TranslateFileTexts("cancel.xml", texts)
		errCh <- err
	}()

	time.Sleep(30 * time.Millisecond)
	cancel()

	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("want context.Canceled, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for cancel")
	}
}

func TestNewTranslator_InvalidMaxConcurrent(t *testing.T) {
	tr := NewTranslator(context.Background(), &mockEngine{}, TranslationCallbacks{}, 0)
	if tr.maxConcurrent != 1 {
		t.Fatalf("maxConcurrent=%d, want 1", tr.maxConcurrent)
	}
}

func TestOverallProgressAcrossFiles(t *testing.T) {
	engine := &mockEngine{}
	var (
		mu      sync.Mutex
		overall [][2]int
	)

	trans := NewTranslator(context.Background(), engine, TranslationCallbacks{
		OnOverallProgress: func(done, total int) {
			mu.Lock()
			defer mu.Unlock()
			overall = append(overall, [2]int{done, total})
		},
	}, 2)

	files := map[string][]string{
		"xl/worksheets/sheet1.xml": {"a", "b", "c"},
		"xl/worksheets/sheet2.xml": {"d", "e"},
	}
	total := 0
	for _, texts := range files {
		total += len(texts)
	}
	trans.SetTotalTexts(total)

	for name, texts := range files {
		if _, err := trans.TranslateFileTexts(name, texts); err != nil {
			t.Fatalf("TranslateFileTexts(%s) error: %v", name, err)
		}
	}

	if len(overall) != total {
		t.Fatalf("overall callbacks=%d, want %d", len(overall), total)
	}

	seen := make(map[int]bool, total)
	for _, p := range overall {
		if p[1] != total {
			t.Errorf("overall total=%d, want %d", p[1], total)
		}
		if p[0] < 1 || p[0] > total {
			t.Errorf("overall done=%d out of range", p[0])
		}
		if seen[p[0]] {
			t.Errorf("duplicate overall done=%d", p[0])
		}
		seen[p[0]] = true
	}
	if !seen[total] {
		t.Errorf("overall progress never reached %d", total)
	}
}

func TestOverallProgressMonotonicAndUnsetTotal(t *testing.T) {
	// 并发翻译时，整体进度不应回退
	engine := &mockEngine{delay: time.Millisecond}
	var (
		mu   sync.Mutex
		last int
	)
	trans := NewTranslator(context.Background(), engine, TranslationCallbacks{
		OnOverallProgress: func(done, total int) {
			mu.Lock()
			defer mu.Unlock()
			if done <= last {
				t.Errorf("overall progress went backwards: %d after %d", done, last)
			}
			last = done
		},
	}, 8)

	texts := make([]string, 64)
	for i := range texts {
		texts[i] = fmt.Sprintf("text-%d", i)
	}
	trans.SetTotalTexts(len(texts))
	if _, err := trans.TranslateFileTexts("sheet.xml", texts); err != nil {
		t.Fatalf("TranslateFileTexts error: %v", err)
	}
	if last != len(texts) {
		t.Errorf("final overall progress=%d, want %d", last, len(texts))
	}

	// 未调用 SetTotalTexts 时，total 应为 0 而不是伪装成已完成数
	var totals []int
	trans2 := NewTranslator(context.Background(), engine, TranslationCallbacks{
		OnOverallProgress: func(done, total int) {
			totals = append(totals, total)
		},
	}, 1)
	if _, err := trans2.TranslateFileTexts("sheet.xml", []string{"x", "y"}); err != nil {
		t.Fatalf("TranslateFileTexts error: %v", err)
	}
	if len(totals) != 2 {
		t.Fatalf("overall callbacks=%d, want 2", len(totals))
	}
	for i, total := range totals {
		if total != 0 {
			t.Errorf("totals[%d]=%d, want 0 when total is unset", i, total)
		}
	}
}

// contextEngine 记录收到的文档背景，并在翻译结果里带上它，便于检查背景先于翻译设置。
type contextEngine struct {
	summary string
	ctxSet  string
}

func (e *contextEngine) Complete(ctx context.Context, instructions, input string, maxRetries int, maxOutputTokens int64) (string, bool, error) {
	return e.summary, false, nil
}

func (e *contextEngine) SetDocumentContext(summary string) { e.ctxSet = summary }

func (e *contextEngine) Translate(ctx context.Context, text string) (string, error) {
	return "T[" + e.ctxSet + "]:" + text, nil
}

func TestTranslateDocument_ReturnsPerPartResultsAndOverallProgress(t *testing.T) {
	var lastDone, lastTotal int
	var mu sync.Mutex
	trans := NewTranslator(context.Background(), &mockEngine{}, TranslationCallbacks{
		OnOverallProgress: func(done, total int) {
			mu.Lock()
			lastDone, lastTotal = done, total
			mu.Unlock()
		},
	}, 2)

	parts := []doccontext.Part{
		{Name: "a.xml", Texts: []string{"a1", "a2"}},
		{Name: "empty.xml"},
		{Name: "b.xml", Texts: []string{"b1"}},
	}
	got, err := trans.TranslateDocument("doc.docx", parts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := [][]string{{"T:a1", "T:a2"}, {}, {"T:b1"}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if lastDone != 3 || lastTotal != 3 {
		t.Errorf("overall progress = %d/%d, want 3/3", lastDone, lastTotal)
	}
}

func TestTranslateDocument_SetsContextBeforeTranslating(t *testing.T) {
	summary := "领域：测试"
	engine := &contextEngine{summary: summary}
	trans := NewTranslator(context.Background(), engine, TranslationCallbacks{}, 2)
	trans.EnableDocumentContext(DocumentContext{
		Prompt: "翻译为英文。",
		Log:    logger.NewLogger(10),
	})

	// 文本需足够多，doccontext 才会生成摘要；单段会被截断，所以用多段不重复的文本
	var texts []string
	for i := 0; i < 30; i++ {
		texts = append(texts, fmt.Sprintf("第%d段：这是一段用于测试的正文内容。", i))
	}
	parts := []doccontext.Part{{Name: "word/document.xml", Texts: texts}}
	got, err := trans.TranslateDocument("doc.docx", parts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if engine.ctxSet != summary {
		t.Fatalf("document context = %q, want %q", engine.ctxSet, summary)
	}
	if !strings.HasPrefix(got[0][0], "T["+summary+"]:") {
		t.Errorf("translation ran without the document context: %q", got[0][0])
	}
}

func TestTranslateDocument_EngineWithoutContextSupport(t *testing.T) {
	engine := &mockEngine{}
	trans := NewTranslator(context.Background(), engine, TranslationCallbacks{}, 2)
	trans.EnableDocumentContext(DocumentContext{Prompt: "翻译为英文。"}) // Log 为 nil 也不应 panic

	_, err := trans.TranslateDocument("doc.docx", []doccontext.Part{{Name: "a.xml", Texts: []string{"a"}}})
	if err == nil || !strings.Contains(err.Error(), "does not support document context") {
		t.Fatalf("expected unsupported-engine error, got %v", err)
	}
	if engine.calls.Load() != 0 {
		t.Errorf("engine should not be called, got %d calls", engine.calls.Load())
	}
}
