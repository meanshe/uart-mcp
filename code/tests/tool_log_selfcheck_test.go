// 自检：uart-mcp 必须有 tools/call 交互日志（可落盘、可 grep），
// 且只记元数据——负载与凭据不落盘、不混入串口数据日志。
package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/meanshe/uart-mcp/internal/logx"
	"github.com/meanshe/uart-mcp/internal/uart"
)

// secretSentinel 模拟串口命令里可能出现的口令，只在测试进程内使用。
const secretSentinel = "SELFCHECK_SECRET_DO_NOT_LOG"

// TestSelfCheck_ToolInteractionLog 覆盖：成功/失败调用各留痕、字段齐全、
// debug 参数摘要走白名单、交互日志与采集日志互不污染。
func TestSelfCheck_ToolInteractionLog(t *testing.T) {
	logFile := filepath.Join(t.TempDir(), "uart-mcp.log")
	if err := logx.Init("debug"); err != nil {
		t.Fatal(err)
	}
	if err := logx.SetFile(logFile); err != nil {
		t.Fatal(err)
	}
	defer func() {
		logx.SetOutput(os.Stderr)
		_ = logx.Init("info")
	}()

	captureDir := filepath.Join(t.TempDir(), "capture")

	cs, rt, cleanup := newSelfCheckClient(t)
	defer cleanup()

	// 用脚本化后端让 uart_send 真正成功，同时让采集旁路有 RX 数据可落盘。
	backend := &scriptedBackend{
		script: splitChunks("uname -a\r\nLinux friendlywrt 6.1.141 aarch64\r\n", 12),
	}
	cap := uart.NewCapture(uart.CaptureConfig{
		Enabled: true, Dir: captureDir, MaxBytes: 1 << 20, Retention: 2, QueueSize: 64,
	}, "console", "SELFCHECK_MOCK")
	sess := uart.NewSession("console", "SELFCHECK_MOCK", "console", "alias",
		backend, uart.NewLog(4096), cap)
	sess.Start()
	if err := rt.Store.Inject(sess); err != nil {
		t.Fatal(err)
	}

	callTool(t, cs, "uart_ports", map[string]any{})
	callTool(t, cs, "uart_send", map[string]any{
		"session": "console", "text": secretSentinel, "line_ending": "cr",
	})
	bad := callTool(t, cs, "uart_log", map[string]any{"session": ""})
	if !bad.IsError {
		t.Fatal("空 session 的 uart_log 应返回 isError=true")
	}
	callTool(t, cs, "uart_devices", map[string]any{})

	raw, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("交互日志未落盘: %v", err)
	}
	text := string(raw)
	t.Logf("uart-mcp.log 共 %d 行", strings.Count(text, "\n"))
	for _, ln := range strings.Split(strings.TrimSpace(text), "\n") {
		if strings.Contains(ln, "tool_call") {
			t.Logf("  %s", ln)
		}
	}

	// W1: 每次 tools/call 都留下一行 tool_call，工具名与次数精确对应。
	for _, name := range []string{"uart_ports", "uart_send", "uart_log", "uart_devices"} {
		want := "tool=" + name + " "
		if got := strings.Count(text, "[INFO] tool_call "+want); got != 1 {
			t.Errorf("%s 应有 1 行 tool_call，实际 %d 行\n日志全文:\n%s", name, got, text)
		}
	}

	// W2: 成功/失败字段齐全，失败行带业务错误码。
	if !strings.Contains(text, "tool=uart_ports ok=true elapsed_ms=") {
		t.Errorf("成功调用缺 ok=true / elapsed_ms: %s", text)
	}
	if !strings.Contains(text, "tool=uart_log ok=false code=INVALID_ARG elapsed_ms=") {
		t.Errorf("失败调用缺 ok=false / code / elapsed_ms: %s", text)
	}

	// W3: debug 参数摘要只取白名单元数据，负载绝不落盘。
	var argsLine string
	for _, ln := range strings.Split(text, "\n") {
		if strings.Contains(ln, "[DEBUG] tool_call_args tool=uart_send ") {
			argsLine = ln
			break
		}
	}
	if argsLine == "" {
		t.Errorf("debug 交互日志缺白名单参数摘要: %s", text)
	} else if !strings.Contains(argsLine, "session=console") {
		t.Errorf("参数摘要缺白名单键 session: %s", argsLine)
	}
	if strings.Contains(text, secretSentinel) {
		t.Errorf("交互日志泄露了 text 负载（口令风险）: %s", text)
	}
	if strings.Contains(text, "Linux friendlywrt 6.1.141 aarch64") {
		t.Errorf("交互日志混入了串口 RX 内容，与采集日志未隔离: %s", text)
	}

	// W4: 串口采集文件里只有串口数据，不出现工具交互事件。
	entries, err := os.ReadDir(captureDir)
	if err != nil {
		t.Fatalf("采集目录未创建: %v", err)
	}
	var captured int
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(captureDir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		captured++
		if strings.Contains(string(b), "tool_call") {
			t.Errorf("采集文件 %s 混入了工具交互日志", e.Name())
		}
	}
	if captured == 0 {
		t.Fatal("采集旁路未落盘任何文件，无法验证两类日志隔离")
	}
}
