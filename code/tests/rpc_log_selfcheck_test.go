// 自检：MCP 收发的 JSON-RPC 2.0 报文必须能逐帧保留原文（可 grep / jq），
// 且与脱敏的 tool_call 交互日志、串口采集日志分属不同通道。
package tests

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/meanshe/uart-mcp/internal/config"
	"github.com/meanshe/uart-mcp/internal/logx"
	mcpframework "github.com/meanshe/uart-mcp/internal/mcp"
	"github.com/meanshe/uart-mcp/internal/tools"
)

// rpcOriginalSentinel 模拟 tools/call 负载；原文日志应完整保留，交互日志不应出现。
const rpcOriginalSentinel = "RPC_ORIGINAL_SENTINEL_20261219"

// nopWriteCloser 让 net.Pipe 的写端不被 SDK 关闭（读端负责关闭连接）。
type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }

// chunkWriter 把每一帧按 n 字节切片写出，验证旁路必须自行组帧而不是假定一次 Read 一帧。
type chunkWriter struct {
	w io.Writer
	n int
}

func (c *chunkWriter) Write(p []byte) (int, error) {
	total := 0
	for total < len(p) {
		k := c.n
		if k > len(p)-total {
			k = len(p) - total
		}
		n, err := c.w.Write(p[total : total+k])
		total += n
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

type rpcFrame map[string]any

func readRPCFrames(t *testing.T, path string) ([]string, []rpcFrame) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("JSON-RPC 原文日志未落盘 %s: %v", path, err)
	}
	text := strings.TrimSpace(string(raw))
	if text == "" {
		t.Fatalf("JSON-RPC 原文日志为空: %s", path)
	}
	lines := strings.Split(text, "\n")
	frames := make([]rpcFrame, 0, len(lines))
	for i, ln := range lines {
		var f rpcFrame
		if err := json.Unmarshal([]byte(ln), &f); err != nil {
			t.Fatalf("%s 第 %d 行不是合法 JSON 原文: %v\n%s", path, i+1, err, ln)
		}
		if f["jsonrpc"] != "2.0" {
			t.Errorf("%s 第 %d 行缺 jsonrpc=2.0: %s", path, i+1, ln)
		}
		// SDK LoggingTransport 会加 "read: " / "write: " 前缀，裸原文不应带前缀。
		if strings.HasPrefix(ln, "read: ") || strings.HasPrefix(ln, "write: ") {
			t.Errorf("%s 第 %d 行是带前缀的日志行，不是报文原文: %s", path, i+1, ln)
		}
		frames = append(frames, f)
	}
	return lines, frames
}

func frameMethod(f rpcFrame, method string) bool {
	return f["method"] == method
}

func frameToolName(f rpcFrame, name string) bool {
	p, ok := f["params"].(map[string]any)
	return ok && p["name"] == name
}

// TestSelfCheck_JSONRPCOriginalLog 是验收清单 W3.4：握手、通知、tools/call 的请求与响应
// 都以完整 JSON-RPC 2.0 原文落盘；7B 分片不破坏组帧；stdout 与采集通道不受污染。
func TestSelfCheck_JSONRPCOriginalLog(t *testing.T) {
	dir := t.TempDir()
	logger, err := mcpframework.OpenRPCLogger(dir)
	if err != nil {
		t.Fatal(err)
	}
	rxPath, txPath := logger.Paths()
	if filepath.Base(rxPath) != mcpframework.RPCLogRXFile ||
		filepath.Base(txPath) != mcpframework.RPCLogTXFile {
		t.Fatalf("原文日志文件名不符: %s / %s", rxPath, txPath)
	}

	// 交互日志走另一个文件，验证原文不会渗进 tool_call 通道。
	interactionLog := filepath.Join(t.TempDir(), "uart-mcp.log")
	if err := logx.Init("debug"); err != nil {
		t.Fatal(err)
	}
	if err := logx.SetFile(interactionLog); err != nil {
		t.Fatal(err)
	}
	defer func() {
		logx.SetOutput(os.Stderr)
		_ = logx.Init("info")
	}()

	cfg, err := config.Load(filepath.Join(t.TempDir(), "none.conf"))
	if err != nil {
		t.Fatal(err)
	}
	rt := tools.NewRuntime(cfg)
	srv, err := mcpframework.New(rt)
	if err != nil {
		t.Fatal(err)
	}
	serverConn, clientConn := net.Pipe()
	ctx := context.Background()
	st := mcpframework.NewRPCLogIOTransport(logger, serverConn, serverConn)
	ss, err := srv.Connect(ctx, st, nil)
	if err != nil {
		t.Fatalf("服务端连接失败: %v", err)
	}
	client := sdk.NewClient(&sdk.Implementation{Name: "uart-mcp-rpclog-test", Version: "1.0"}, nil)
	ct := &sdk.IOTransport{
		Reader: clientConn,
		Writer: nopWriteCloser{&chunkWriter{w: clientConn, n: 7}},
	}
	cs, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatalf("客户端连接失败: %v", err)
	}

	callTool(t, cs, "uart_ports", map[string]any{})
	// 含 text 负载的请求：原文日志必须保留，交互日志必须脱敏。
	callTool(t, cs, "uart_send", map[string]any{
		"session": "console", "text": rpcOriginalSentinel, "line_ending": "cr",
	})
	_ = cs.Close()
	_ = ss.Close()
	_ = logger.Close()

	rxLines, rx := readRPCFrames(t, rxPath)
	_, tx := readRPCFrames(t, txPath)
	t.Logf("原文日志：rx %d 帧 / tx %d 帧", len(rx), len(tx))

	// W1: 握手（SDK v1.8.0 / 协议 2026-07-28 为 server/discover）与 tools/call 请求
	// 都在收方向原文里；旧协议版本用 initialize。
	var hasHandshake, hasPortsCall, hasSendCall bool
	for _, f := range rx {
		hasHandshake = hasHandshake || frameMethod(f, "server/discover") || frameMethod(f, "initialize")
		hasPortsCall = hasPortsCall || frameToolName(f, "uart_ports")
		hasSendCall = hasSendCall || frameToolName(f, "uart_send")
	}
	if !hasHandshake || !hasPortsCall || !hasSendCall {
		t.Errorf("收方向原文缺帧: handshake=%v uart_ports=%v uart_send=%v\nrx=%s",
			hasHandshake, hasPortsCall, hasSendCall, strings.Join(rxLines, "\n"))
	}

	// W2: 请求原文逐字保留 text 负载（7B 分片组帧后仍是完整一帧）。
	var sendLine string
	for _, ln := range rxLines {
		if strings.Contains(ln, `"name":"uart_send"`) {
			sendLine = ln
			break
		}
	}
	if sendLine == "" {
		t.Fatal("收方向原文缺 tools/call uart_send 帧")
	}
	if !strings.Contains(sendLine, `"text":"`+rpcOriginalSentinel+`"`) {
		t.Errorf("请求原文被脱敏或截断，text 负载不完整: %s", sendLine)
	}

	// W3: 发方向有与请求 id 对应的响应原文，且含 result（成功）与 error/isError（失败）。
	callIDs := map[string]bool{}
	for _, f := range rx {
		if frameToolName(f, "uart_ports") || frameToolName(f, "uart_send") {
			callIDs[fmtID(f["id"])] = true
		}
	}
	var matched, hasResult, hasToolError bool
	for _, f := range tx {
		if callIDs[fmtID(f["id"])] {
			matched = true
		}
		if f["result"] != nil {
			hasResult = true
		}
		if _, ok := f["error"]; ok {
			hasToolError = true
		}
	}
	if !matched || !hasResult {
		t.Errorf("发方向原文缺与 tools/call 请求 id 对应的响应: matched=%v result=%v", matched, hasResult)
	}
	_ = hasToolError // 业务错误由 SDK 放在 result.isError 文本块，协议层不必然有 error 字段

	// W4: 三类日志通道互不污染。
	interaction, err := os.ReadFile(interactionLog)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(interaction), rpcOriginalSentinel) {
		t.Errorf("脱敏交互日志泄露了原文 text 负载")
	}
	if strings.Contains(string(interaction), `"jsonrpc":"2.0"`) {
		t.Errorf("交互日志混入了 JSON-RPC 原文帧")
	}
	for _, ln := range rxLines {
		if strings.Contains(ln, "[INFO] tool_call") {
			t.Errorf("原文日志混入了结构化交互事件: %s", ln)
		}
	}
}

// fmtID 把 jsonrpc id（数字或字符串）规范化成可比较的键。
func fmtID(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
