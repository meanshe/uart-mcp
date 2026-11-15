// Package cli 提供命令行入口（cobra）。
// 不带子命令时默认执行 serve，便于直接配置成 MCP 子进程。
package cli

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/meanshe/uart-mcp/internal/config"
	"github.com/meanshe/uart-mcp/internal/logx"
	mcpframework "github.com/meanshe/uart-mcp/internal/mcp"
	"github.com/meanshe/uart-mcp/internal/tools"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

type globalFlags struct {
	configFile string
	logLevel   string
}

// Assembly 是装配后的运行期依赖。
type Assembly struct {
	Srv     *sdk.Server
	RT      *tools.Runtime
	Cfg     *config.Config
	Cleanup func()
}

// Execute 执行根命令，返回进程退出码。
func Execute() int {
	gf := &globalFlags{}
	root := &cobra.Command{
		Use:           "uart_mcp",
		Short:         "UART 串口 MCP 服务（stdio / Streamable HTTP）",
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runServe(cmd, gf, serveOptions{})
		},
	}
	root.PersistentFlags().StringVar(&gf.configFile, "config", "",
		"配置文件路径（默认依次尝试 ./config/uart-mcp.conf、./uart-mcp.conf、~/.config/uart-mcp/uart-mcp.conf）")
	root.PersistentFlags().StringVar(&gf.logLevel, "log-level", "",
		"日志级别：debug / info / warn / error（覆盖配置文件）")
	root.AddCommand(versionCmd(), tokenCmd(), serveCmd(gf))
	if err := root.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "错误：", err)
		return 1
	}
	return 0
}

// RecoverPanic 兜底记录 panic 到 stderr，绝不写 stdout。
func RecoverPanic() {
	if r := recover(); r != nil {
		logx.Error("panic", "detail", fmt.Sprint(r))
		os.Exit(1)
	}
}

// assemble 装配 Config → logx → Runtime → MCP Server。
func assemble(gf *globalFlags) (*Assembly, error) {
	cfg, err := config.Load(gf.configFile)
	if err != nil {
		return nil, err
	}
	if gf.logLevel != "" {
		cfg.LogLevel = gf.logLevel
	}
	if err := logx.Init(cfg.LogLevel); err != nil {
		return nil, err
	}
	// 配置里指定日志目录时落盘；serve 的 --log-file 会在之后覆盖，故命令行优先。
	if cfg.LogDir != "" {
		dir := config.ExpandHome(cfg.LogDir)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("创建日志目录 %s 失败: %w", dir, err)
		}
		if err := logx.SetFile(filepath.Join(dir, "uart-mcp.log")); err != nil {
			return nil, err
		}
	}
	rt := tools.NewRuntime(cfg)
	srv, err := mcpframework.New(rt)
	if err != nil {
		return nil, err
	}
	logx.Info("uart_mcp_starting", "log_level", logx.Level(),
		"mode", cfg.Mode, "max_sessions", cfg.MaxSessions,
		"presets", len(cfg.Presets))
	return &Assembly{
		Srv: srv, RT: rt, Cfg: cfg,
		Cleanup: func() { rt.Store.Shutdown() },
	}, nil
}

func signalContext() (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sig
		cancel()
	}()
	return ctx, cancel
}
