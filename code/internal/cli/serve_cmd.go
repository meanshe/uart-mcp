package cli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"github.com/meanshe/uart-mcp/internal/config"
	"github.com/meanshe/uart-mcp/internal/logx"
	mcpframework "github.com/meanshe/uart-mcp/internal/mcp"
)

type serveOptions struct {
	http           bool
	addr           string
	tokenFile      string
	pidFile        string
	logFile        string
	rpcLog         bool
	rpcLogDir      string
	noAuth         bool
	sessionTimeout time.Duration
}

func serveCmd(gf *globalFlags) *cobra.Command {
	opts := &serveOptions{}
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "启动 MCP 服务（默认 stdio）",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runServe(cmd, gf, *opts)
		},
	}
	cmd.Flags().BoolVar(&opts.http, "http", false, "使用 Streamable HTTP 传输（默认 stdio）")
	cmd.Flags().StringVar(&opts.addr, "addr", "127.0.0.1:8767", "HTTP 监听地址")
	cmd.Flags().StringVar(&opts.tokenFile, "token-file", "", "token 文件路径（默认 ~/.config/uart-mcp/token）")
	cmd.Flags().StringVar(&opts.pidFile, "pid-file", "", "把进程 PID 写入该文件")
	cmd.Flags().StringVar(&opts.logFile, "log-file", "", "把日志追加写入该文件（默认只写 stderr）")
	cmd.Flags().BoolVar(&opts.rpcLog, "rpc-log", false, "落盘 JSON-RPC 2.0 原文（默认关闭；原文可能含凭据）")
	cmd.Flags().StringVar(&opts.rpcLogDir, "rpc-log-dir", "", "JSON-RPC 原文日志目录（默认跟随运行日志目录）")
	cmd.Flags().BoolVar(&opts.noAuth, "no-auth", false, "关闭 token 鉴权（仅限隔离网络）")
	cmd.Flags().DurationVar(&opts.sessionTimeout, "session-timeout", 0, "HTTP 侧 MCP 会话空闲回收时间（如 30m）；0 表示不回收")
	return cmd
}

func runServe(_ *cobra.Command, gf *globalFlags, opts serveOptions) error {
	a, err := assemble(gf)
	if err != nil {
		return err
	}
	defer a.Cleanup()
	if opts.logFile != "" {
		if err := logx.SetFile(opts.logFile); err != nil {
			return err
		}
	}
	ctx, cancel := signalContext()
	defer cancel()
	a.RT.Store.StartReaper(ctx)
	if opts.pidFile != "" {
		if err := os.WriteFile(opts.pidFile, []byte(fmt.Sprintf("%d\n", os.Getpid())), 0o600); err != nil {
			return fmt.Errorf("写 pid 文件失败: %w", err)
		}
		defer os.Remove(opts.pidFile)
	}
	rpcLogOn := opts.rpcLog || a.Cfg.RPCLogEnabled
	if opts.http {
		if rpcLogOn {
			logx.Warn("rpc_log_http_unsupported",
				"note", "JSON-RPC 原文日志只覆盖 stdio NDJSON 传输，HTTP 模式不落盘原文")
		}
		return runHTTP(ctx, a.Srv, opts, a.Cfg.TokenFile)
	}
	// stdin 只能有一个读者：SDK 的 stdio 传输已独占 os.Stdin，
	// 另起 goroutine 读 stdin 会抢走协议帧，导致握手永远收不到响应。
	transport := sdk.Transport(&mcpframework.StdioTransport{})
	if rpcLogOn {
		dir, err := resolveRPCLogDir(opts, a.Cfg)
		if err != nil {
			return err
		}
		logger, err := mcpframework.OpenRPCLogger(dir)
		if err != nil {
			return err
		}
		defer logger.Close()
		transport = mcpframework.NewRPCLogStdioTransport(logger)
	}
	if err := a.Srv.Run(ctx, transport); err != nil &&
		!errors.Is(err, context.Canceled) {
		return fmt.Errorf("服务运行失败: %w", err)
	}
	return nil
}

// resolveRPCLogDir 决定原文日志目录：命令行 > 环境变量 > 运行日志目录 > ~/.uart-mcp/log。
func resolveRPCLogDir(opts serveOptions, cfg *config.Config) (string, error) {
	for _, p := range []string{opts.rpcLogDir, cfg.RPCLogDir} {
		if p != "" {
			return config.ExpandHome(p), nil
		}
	}
	if opts.logFile != "" {
		return filepath.Dir(opts.logFile), nil
	}
	if cfg.LogDir != "" {
		return config.ExpandHome(cfg.LogDir), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("无法确定 RPC 原文日志目录: %w", err)
	}
	return filepath.Join(home, ".uart-mcp", "log"), nil
}

func runHTTP(ctx context.Context, srv *sdk.Server, opts serveOptions, cfgTokenFile string) error {
	token := ""
	if !opts.noAuth {
		path := resolveTokenPath(opts.tokenFile, cfgTokenFile)
		t, err := EnsureToken(path)
		if err != nil {
			return err
		}
		token = t
		logx.Info("token_path", "path", path)
	} else {
		logx.Warn("http_no_auth", "note", "已关闭 Bearer 鉴权，仅限隔离网络使用")
	}

	handler := sdk.NewStreamableHTTPHandler(
		func(r *http.Request) *sdk.Server { return srv },
		&sdk.StreamableHTTPOptions{SessionTimeout: opts.sessionTimeout},
	)
	var guarded http.Handler = handler
	if token != "" {
		guarded = tokenAuth(token, handler)
	}
	ln, err := net.Listen("tcp", opts.addr)
	if err != nil {
		return fmt.Errorf("监听 %s 失败: %w", opts.addr, err)
	}
	httpSrv := &http.Server{Handler: guarded, ReadHeaderTimeout: 10 * time.Second}
	errCh := make(chan error, 1)
	go func() {
		if err := httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()
	logx.Info("http_listening", "addr", opts.addr)

	select {
	case err := <-errCh:
		return fmt.Errorf("HTTP 服务失败: %w", err)
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return httpSrv.Shutdown(shutCtx)
	}
}
