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
	if cfg.Translation.ContextAware {
		trans.EnableDocumentContext(translator.DocumentContext{
			Prompt: cfg.LLM.Prompt,
			Log:    log,
		})
	}
	extractor := textextractor.NewExtractor(textextractor.ExtractorConfig{CJKOnly: cfg.Translation.CJKOnly})

	if err := process(inputFile, outputFile, extractor, trans, log); err != nil {
		log.Errorf("File processing failed: %v", err)
		cb.OnError("pipeline", fmt.Errorf("file processing failed: %w", err))
		cb.OnComplete(err)
		return err
	}

	log.Infof("File processing completed successfully.")
	cb.OnComplete(nil)
	return nil
}

// process 执行解压 → 抽取 → 翻译 → 回填 → 打包。
func process(inputPath, outputPath string, extractor *textextractor.Extractor, trans translator.Translator, log *logger.Logger) error {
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

	// 3. 翻译（开启上下文感知时，translator 会先生成文档背景）
	parts := make([]doccontext.Part, len(docs))
	for i, doc := range docs {
		parts[i] = doccontext.Part{Name: doc.xmlType, Texts: doc.texts}
	}
	translations, err := trans.TranslateDocument(filepath.Base(inputPath), parts)
	if err != nil {
		return err
	}
	if len(translations) != len(docs) {
		return fmt.Errorf("translation part count mismatch: got %d, want %d", len(translations), len(docs))
	}
	for i := range docs {
		if len(translations[i]) != len(docs[i].items) {
			return fmt.Errorf("translation count mismatch for %s: got %d, want %d", docs[i].xmlType, len(translations[i]), len(docs[i].items))
		}
		docs[i].texts = translations[i]
	}

	// 4. 回填译文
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

	// 5. 打包
	if err := zipDir(tempDir, outputPath); err != nil {
		return fmt.Errorf("failed to pack output file: %w", err)
	}

	log.Infof("Finished processing file: %s", outputPath)
	return nil
}
