package translator

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"

	"ooxmltranslator/pkg/doccontext"
	"ooxmltranslator/pkg/inlinetag"
	"ooxmltranslator/pkg/logger"
)

// TranslationEngine 定义翻译引擎接口，用于将原文转换成翻译结果
type TranslationEngine interface {
	// Translate 翻译给定的文本
	// ctx: 用于控制翻译过程（超时、取消等）
	// text: 待翻译的文本
	// 返回: 翻译后的文本和可能的错误
	Translate(ctx context.Context, text string) (string, error)
}

// Translator 定义翻译器接口，供 pipeline 使用
type Translator interface {
	// TranslateDocument 翻译一份文档的全部内部文件，返回与 parts 一一对应的译文
	TranslateDocument(fileName string, parts []doccontext.Part) ([][]string, error)
}

// ContextEngine 是能生成文档背景摘要、并在之后的翻译中使用它的翻译引擎，
// 由 llmservice.LLMService 实现。开启上下文感知时，翻译引擎必须实现它。
type ContextEngine interface {
	TranslationEngine
	doccontext.Completer
	SetDocumentContext(summary string)
}

// DocumentContext 是开启上下文感知后生成文档背景所需的配置。
// 摘要由翻译引擎自己生成并接收，见 ContextEngine。
type DocumentContext struct {
	Prompt string         // 用户的翻译提示词，模型据此确定术语表译文的目标语言
	Log    *logger.Logger // 为 nil 时不输出日志
}

// TranslationCallbacks 定义翻译流程中的回调
type TranslationCallbacks struct {
	OnTranslated func(original, translated string)
	// OnProgress 上报单个内部文件（如某个 sheet / slide 的 XML）的进度
	OnProgress func(phase string, done, total int)
	// OnOverallProgress 上报整个文件的总体进度，需先调用 SetTotalTexts 设置总数。
	// 该回调在锁内调用以保证 done 单调不回退，实现方应尽快返回，
	// 不要在其中做阻塞操作（如阻塞式的 UI 线程往返），否则会拖慢并发翻译。
	// 若未设置总数，total 为 0，消费者应据此跳过更新而非计算百分比。
	OnOverallProgress func(done, total int)
	OnError           func(stage string, err error)
	OnComplete        func(err error)
}

// LocalTranslator 封装翻译引擎和上下文，负责执行翻译操作
type LocalTranslator struct {
	ctx           context.Context
	engine        TranslationEngine
	callbacks     TranslationCallbacks
	cache         map[string]string
	mu            sync.RWMutex
	maxConcurrent int

	// 整体进度：totalTexts 为全部内部文件的待翻译条目总数，overallDone 为已完成数。
	// overallMu 保护回调的上报顺序，overallReported 记录已上报的最大值，
	// 避免并发下先到的大序号被后到的小序号覆盖，导致进度条回退。
	totalTexts      int64
	overallDone     int64
	overallMu       sync.Mutex
	overallReported int

	// docContext 非 nil 时，TranslateDocument 在翻译前先生成文档背景
	docContext *DocumentContext
}

// EnableDocumentContext 开启上下文感知翻译：TranslateDocument 会先用整份文档的文本
// 让翻译引擎生成背景摘要，再开始翻译。翻译引擎须实现 ContextEngine。
func (t *LocalTranslator) EnableDocumentContext(dc DocumentContext) {
	if dc.Log == nil {
		dc.Log = logger.NewLogger(0)
		dc.Log.SetDisabled(true)
	}
	t.docContext = &dc
}

// TranslateDocument 翻译一份文档的全部内部文件，返回与 parts 一一对应的译文。
// 开启上下文感知时先生成文档背景（不上报进度）；背景生成失败时按无背景继续，
// 只有任务被取消才返回错误。
func (t *LocalTranslator) TranslateDocument(fileName string, parts []doccontext.Part) ([][]string, error) {
	if dc := t.docContext; dc != nil {
		engine, ok := t.engine.(ContextEngine)
		if !ok {
			return nil, fmt.Errorf("translation engine %T does not support document context", t.engine)
		}
		summary, err := doccontext.Build(t.ctx, engine, dc.Prompt, fileName, parts, dc.Log)
		if err != nil {
			return nil, err
		}
		engine.SetDocumentContext(summary)
	}

	// 先统计全部内部文件的待翻译条目总数，用于上报整个文件的总体进度
	total := 0
	for _, part := range parts {
		total += len(part.Texts)
	}
	t.SetTotalTexts(total)

	results := make([][]string, len(parts))
	for i, part := range parts {
		translations, err := t.TranslateFileTexts(part.Name, part.Texts)
		if err != nil {
			return nil, err
		}
		results[i] = translations
	}
	return results, nil
}

// SetTotalTexts 设置本次任务待翻译条目的总数，并重置已完成计数。
func (t *LocalTranslator) SetTotalTexts(total int) {
	if total < 0 {
		total = 0
	}
	atomic.StoreInt64(&t.totalTexts, int64(total))
	atomic.StoreInt64(&t.overallDone, 0)

	t.overallMu.Lock()
	t.overallReported = 0
	t.overallMu.Unlock()
}

// NewTranslator 创建一个新的 LocalTranslator 实例
func NewTranslator(ctx context.Context, engine TranslationEngine, callbacks TranslationCallbacks, maxConcurrent int) *LocalTranslator {
	if maxConcurrent <= 0 {
		maxConcurrent = 1
	}
	return &LocalTranslator{
		ctx:           ctx,
		engine:        engine,
		callbacks:     callbacks,
		cache:         make(map[string]string),
		maxConcurrent: maxConcurrent,
	}
}

// Translate 执行翻译操作，内部调用翻译引擎
func (t *LocalTranslator) Translate(ctx context.Context, text string) (string, error) {
	// 检查上下文是否已取消
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	default:
		// 继续执行
	}

	// 调用翻译引擎
	translatedText, err := t.engine.Translate(ctx, text)
	if err != nil {
		if t.callbacks.OnError != nil {
			t.callbacks.OnError("translation_engine", fmt.Errorf("translation failed for text '%s': %w", text, err))
		}
		return "", err
	}

	// 只有在实际翻译发生时才触发回调
	if translatedText != text && t.callbacks.OnTranslated != nil {
		// 回调用于展示，去掉段落内的格式标记
		t.callbacks.OnTranslated(inlinetag.Strip(text), inlinetag.Strip(translatedText))
	}

	return translatedText, nil
}

// TranslateFileTexts 批量翻译文本数组（有界并发，进度按完成数上报）
func (t *LocalTranslator) TranslateFileTexts(fileName string, texts []string) ([]string, error) {
	totalItems := len(texts)
	if totalItems == 0 {
		return []string{}, nil
	}

	results := make([]string, totalItems)
	workers := t.maxConcurrent
	if workers > totalItems {
		workers = totalItems
	}

	ctx, cancel := context.WithCancel(t.ctx)
	defer cancel()

	jobs := make(chan int)
	var (
		wg       sync.WaitGroup
		done     int64
		errOnce  sync.Once
		firstErr error
	)

	reportProgress := func() {
		current := int(atomic.AddInt64(&done, 1))
		if t.callbacks.OnProgress != nil {
			t.callbacks.OnProgress(fileName, current, totalItems)
		}

		if t.callbacks.OnOverallProgress == nil {
			return
		}

		overallTotal := int(atomic.LoadInt64(&t.totalTexts))
		overallCurrent := int(atomic.AddInt64(&t.overallDone, 1))
		if overallTotal > 0 && overallCurrent > overallTotal {
			overallCurrent = overallTotal
		}

		// 在锁内上报，保证 done 单调不回退（未设置总数时 overallTotal 为 0，交由消费者处理）
		t.overallMu.Lock()
		defer t.overallMu.Unlock()
		if overallCurrent <= t.overallReported {
			return
		}
		t.overallReported = overallCurrent
		t.callbacks.OnOverallProgress(overallCurrent, overallTotal)
	}

	fail := func(err error) {
		if err == nil {
			return
		}
		errOnce.Do(func() {
			firstErr = err
			cancel()
		})
	}

	worker := func() {
		defer wg.Done()
		for i := range jobs {
			select {
			case <-ctx.Done():
				return
			default:
			}

			text := texts[i]

			t.mu.RLock()
			cached, found := t.cache[text]
			t.mu.RUnlock()

			if found {
				results[i] = cached
				reportProgress()
				continue
			}

			translated, err := t.Translate(ctx, text)
			if err != nil {
				fail(fmt.Errorf("translation failed for item %d in %s: %w", i, fileName, err))
				return
			}

			t.mu.Lock()
			// 二次检查，避免并发下重复写入同一 key 时覆盖不一致
			if existing, ok := t.cache[text]; ok {
				translated = existing
			} else {
				t.cache[text] = translated
			}
			t.mu.Unlock()

			results[i] = translated
			reportProgress()
		}
	}

	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go worker()
	}

	for i := range texts {
		select {
		case <-ctx.Done():
			// 停止投递剩余任务
			goto waitWorkers
		case jobs <- i:
		}
	}

waitWorkers:
	close(jobs)
	wg.Wait()

	if firstErr != nil {
		return nil, firstErr
	}
	if err := t.ctx.Err(); err != nil {
		return nil, err
	}

	return results, nil
}
