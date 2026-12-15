// Package version 提供应用的版本信息。
//
// 发布构建（见 .github/workflows/release.yml）根据 tag 通过
// -ldflags "-X ooxmltranslator/pkg/version.Full=<版本号>" 注入版本号。
package version

// Full 完整版本号，形如 1.2.3；未经构建注入时为 dev。
var Full = "dev"
