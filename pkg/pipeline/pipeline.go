// Package pipeline 把一个 OOXML 文件（.docx / .pptx / .xlsx）翻译成另一个文件：
// 解压 → 抽取文本 → 总结文档背景 → 调用模型翻译 → 回填译文 → 重新打包。
package pipeline

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"ooxmltranslator/pkg/config"
	"ooxmltranslator/pkg/doccontext"
	"ooxmltranslator/pkg/llmservice"
	"ooxmltranslator/pkg/logger"
	"ooxmltranslator/pkg/textextractor"
	"ooxmltranslator/pkg/translator"
)

// Callbacks 是翻译流程中的回调，与 translator 使用同一套定义。
type Callbacks = translator.TranslationCallbacks

// extractedDoc 是一个内部 XML 文件抽取出的待翻译内容。
type extractedDoc struct {
	xmlPath string
	xmlType string
	items   []textextractor.ExtractionItem
	texts   []string
}

// Run 按 cfg 把 inputFile 翻译后写入 outputFile。
// 无论成功还是失败，都会调用 cb.OnComplete；失败时还会先调用 cb.OnError。
func Run(ctx context.Context, inputFile, outputFile string, cfg *config.AppConfig, cb Callbacks) error {
	log := logger.NewLogger(100) // 内存日志最多保留 100 行
	log.SetLevel(logger.ParseLevel(cfg.Log.Level))
	log.SetDisabled(cfg.Log.Disabled)

	llm := llmservice.NewLLMService(llmservice.LLMServiceConfig{
		BaseURL: cfg.LLM.BaseURL,
		APIKey:  cfg.LLM.APIKey,
		Model:   cfg.LLM.Model,
		Prompt:  cfg.LLM.Prompt,
	}, log)
	trans := translator.NewTranslator(ctx, llm, cb, cfg.Translation.MaxConcurrentRequests)
	extractor := textextractor.NewExtractor(textextractor.ExtractorConfig{CJKOnly: cfg.Translation.CJKOnly})

	var buildContext contextStep
	if cfg.Translation.ContextAware {
		buildContext = func(ctx context.Context, fileName string, parts []doccontext.Part) error {
			summary, err := doccontext.Build(ctx, llm, cfg.LLM.Prompt, fileName, parts, log)
			if err != nil {
				return err
			}
			llm.SetDocumentContext(summary)
			return nil
		}
	}

	if err := process(ctx, inputFile, outputFile, extractor, trans, buildContext, log); err != nil {
		log.Errorf("File processing failed: %v", err)
		cb.OnError("pipeline", fmt.Errorf("file processing failed: %w", err))
		cb.OnComplete(err)
		return err
	}

	log.Infof("File processing completed successfully.")
	cb.OnComplete(nil)
	return nil
}

// contextStep 生成文档背景并交给翻译服务；只有任务被取消时才返回错误。
type contextStep func(ctx context.Context, fileName string, parts []doccontext.Part) error

// process 执行解压 → 抽取 → 构建文档背景 → 翻译 → 回填 → 打包。
// buildContext 为 nil 时（上下文感知关闭）跳过文档背景。
func process(ctx context.Context, inputPath, outputPath string, extractor *textextractor.Extractor, trans translator.Translator, buildContext contextStep, log *logger.Logger) error {
	log.Infof("Processing file: %s", inputPath)

	// 1. 解压到临时目录
	tempDir, err := os.MkdirTemp("", "ooxmltranslator_")
	if err != nil {
		return fmt.Errorf("failed to create temp dir: %w", err)
	}
	defer os.RemoveAll(tempDir)

	log.Tracef("Created temp directory: %s", tempDir)

	if err := unzipToDir(inputPath, tempDir); err != nil {
		return fmt.Errorf("failed to unzip file: %w", err)
	}

	// 2. 抽取文本
	var targets []string
	err = filepath.Walk(tempDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}

		relPath, _ := filepath.Rel(tempDir, path)
		// 统一用正斜杠匹配
		if textextractor.ShouldExtractXML(filepath.ToSlash(relPath)) {
			targets = append(targets, path)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("error during extraction phase: %w", err)
	}

	var docs []extractedDoc
	for _, path := range targets {
		relPath, _ := filepath.Rel(tempDir, path)
		slashPath := filepath.ToSlash(relPath)
		log.Tracef("Extracting text from: %s", slashPath)

		contentBytes, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("failed to read xml file %s: %w", path, err)
		}

		cleanedContent, items, err := extractor.Extract(string(contentBytes), slashPath)
		if err != nil {
			return err
		}

		// 用清理后的内容覆盖原文件
		if err := os.WriteFile(path, []byte(cleanedContent), 0644); err != nil {
			return err
		}

		if len(items) == 0 {
			continue
		}

		texts := make([]string, 0, len(items))
		for _, item := range items {
			texts = append(texts, item.Text)
		}

		docs = append(docs, extractedDoc{
			xmlPath: path,
			xmlType: slashPath,
			items:   items,
			texts:   texts,
		})
	}

	// 3. 构建文档背景：不上报进度；失败时按无背景继续
	if buildContext != nil {
		parts := make([]doccontext.Part, len(docs))
		for i, doc := range docs {
			parts[i] = doccontext.Part{Name: doc.xmlType, Texts: doc.texts}
		}
		if err := buildContext(ctx, filepath.Base(inputPath), parts); err != nil {
			return err
		}
	}

	// 4. 翻译
	// 先统计全部内部文件的待翻译条目总数，用于上报整个文件的总体进度
	if setter, ok := trans.(translator.TotalProgressSetter); ok {
		totalTexts := 0
		for i := range docs {
			totalTexts += len(docs[i].texts)
		}
		setter.SetTotalTexts(totalTexts)
	}

	for i := range docs {
		doc := &docs[i]
		log.Tracef("Translating data for: %s", doc.xmlType)

		translations, err := trans.TranslateFileTexts(doc.xmlType, doc.texts)
		if err != nil {
			return err
		}
		if len(translations) != len(doc.items) {
			return fmt.Errorf("translation count mismatch for %s: got %d, want %d", doc.xmlType, len(translations), len(doc.items))
		}
		doc.texts = translations
	}

	// 5. 回填译文
	for _, doc := range docs {
		log.Tracef("Applying translations to: %s", doc.xmlPath)

		xmlBytes, err := os.ReadFile(doc.xmlPath)
		if err != nil {
			return err
		}

		newContent, err := extractor.Apply(string(xmlBytes), doc.xmlType, doc.items, doc.texts)
		if err != nil {
			return err
		}

		if err := os.WriteFile(doc.xmlPath, []byte(newContent), 0644); err != nil {
			return err
		}
	}

	// 6. 打包
	if err := zipDir(tempDir, outputPath); err != nil {
		return fmt.Errorf("failed to pack output file: %w", err)
	}

	log.Infof("Finished processing file: %s", outputPath)
	return nil
}
