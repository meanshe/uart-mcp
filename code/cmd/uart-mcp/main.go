// uart-mcp 入口。不带子命令时默认执行 serve，便于直接配置成 MCP 子进程。
package main

import (
	"os"

	"github.com/meanshe/uart-mcp/internal/cli"
	"github.com/meanshe/uart-mcp/internal/version"
)

func main() {
	defer cli.RecoverPanic()
	// 构建期由 -ldflags 注入；这里只是显式引用，避免链接器把符号优化掉。
	_ = version.BuildTime
	os.Exit(cli.Execute())
}
