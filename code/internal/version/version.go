// Package version 保存构建期注入的版本信息。
//
// 命令行 `uart_mcp version` 与 MCP serverInfo 共用这一份来源，避免两处版本号漂移。
// build.sh / Makefile 通过 -ldflags "-X .../internal/version.Version=..." 注入。
package version

var (
	// Version 是语义化版本号，缺省 0.1.0。
	Version = "0.1.0"
	// Commit 是构建时的 git 短哈希。
	Commit = "dev"
	// BuildTime 是 UTC 构建时间（RFC3339）。
	BuildTime = "unknown"
)
