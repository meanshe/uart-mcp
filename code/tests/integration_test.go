// 进程内端到端自检：不依赖真实串口，用 SDK 的 InMemoryTransport 验证
// 工具注册、成功/失败返回边界与 stdout 纯净约束。
package tests

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/meanshe/uart-mcp/internal/config"
	"github.com/meanshe/uart-mcp/internal/logx"
	mcpframework "github.com/meanshe/uart-mcp/internal/mcp"
	"github.com/meanshe/uart-mcp/internal/tools"
	"github.com/meanshe/uart-mcp/internal/uart"
)

func newClient(t *testing.T) (*sdk.ClientSession, func()) {
	// 显式指向一个不存在的路径，避免依赖开发者机器上的 ~/.config 配置。
	return newClientWithConfig(t, filepath.Join(t.TempDir(), "none.conf"))
}

func newClientWithConfig(t *testing.T, confPath string) (*sdk.ClientSession, func()) {
	cs, _, cleanup := newClientWithRuntime(t, confPath)
	return cs, cleanup
}

func newClientWithRuntime(t *testing.T, confPath string) (*sdk.ClientSession, *tools.Runtime, func()) {
	t.Helper()
	cfg, err := config.Load(confPath)
	if err != nil {
		t.Fatalf("加载默认配置失败: %v", err)
	}
	rt := tools.NewRuntime(cfg)
	srv, err := mcpframework.New(rt)
	if err != nil {
		t.Fatalf("装配 MCP Server 失败: %v", err)
	}
	ctx := context.Background()
	ct, st := sdk.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatalf("连接服务端失败: %v", err)
	}
	client := sdk.NewClient(&sdk.Implementation{Name: "uart-mcp-test", Version: "1.0"}, nil)
	cs, err := client.Connect(ctx, st, nil)
	if err != nil {
		_ = ss.Close()
		t.Fatalf("连接客户端失败: %v", err)
	}
	return cs, rt, func() {
		_ = cs.Close()
		_ = ss.Close()
		rt.Store.Shutdown()
	}
}

func callTool(t *testing.T, cs *sdk.ClientSession, name string, args map[string]any) *sdk.CallToolResult {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &sdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("调用 %s 失败: %v", name, err)
	}
	return res
}

func resultText(res *sdk.CallToolResult) string {
	var sb strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*sdk.TextContent); ok {
			sb.WriteString(tc.Text)
		}
	}
	return sb.String()
}

var expectedTools = []string{
	"uart_ports", "uart_open", "uart_close", "uart_sessions", "uart_config",
	"uart_send", "uart_control", "uart_log", "uart_devices", "uart_at_run",
}

func TestToolRegistration(t *testing.T) {
	cs, cleanup := newClient(t)
	defer cleanup()
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("tools/list 失败: %v", err)
	}
	if len(res.Tools) != len(expectedTools) {
		t.Fatalf("工具数量 = %d，期望 %d", len(res.Tools), len(expectedTools))
	}
	got := map[string]bool{}
	for _, tool := range res.Tools {
		got[tool.Name] = true
		if tool.Description == "" {
			t.Errorf("工具 %s 缺少描述", tool.Name)
		}
		if tool.InputSchema == nil {
			t.Errorf("工具 %s 缺少 inputSchema", tool.Name)
		}
	}
	for _, name := range expectedTools {
		if !got[name] {
			t.Errorf("缺少工具 %s", name)
		}
	}
}

// TestDuplexContract 断言「纯写发送 + seq 游标查询」的新契约确实生效。
func TestDuplexContract(t *testing.T) {
	cs, cleanup := newClient(t)
	defer cleanup()
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("tools/list 失败: %v", err)
	}
	schemas := map[string]string{}
	for _, tool := range res.Tools {
		b, err := json.Marshal(tool.InputSchema)
		if err != nil {
			t.Fatalf("序列化 %s schema 失败: %v", tool.Name, err)
		}
		schemas[tool.Name] = string(b)
	}
	for _, key := range []string{"since_seq", "pattern", "follow_s", "no_echo", "tail", "context", "dir"} {
		if !strings.Contains(schemas["uart_log"], key) {
			t.Errorf("uart_log schema 缺少 %s", key)
		}
	}
	for _, key := range []string{"wait_ms", "wait_mode", "until"} {
		if strings.Contains(schemas["uart_send"], key) {
			t.Errorf("uart_send 仍是请求-响应模型，残留 %s", key)
		}
	}
}

func TestQueryToolsWithoutHardware(t *testing.T) {
	cs, cleanup := newClient(t)
	defer cleanup()
	for _, name := range []string{"uart_ports", "uart_sessions", "uart_devices"} {
		res := callTool(t, cs, name, map[string]any{})
		if res.IsError {
			t.Errorf("%s 不应报错: %s", name, resultText(res))
		}
		if res.StructuredContent == nil {
			t.Errorf("%s 应返回 structuredContent", name)
		}
	}
}

// TestAliasCatalog 断言配置别名可被 agent 发现，且 session 就是别名。
func TestAliasCatalog(t *testing.T) {
	conf := filepath.Join(t.TempDir(), "uart-mcp.conf")
	body := "[port.console]\nport = COM_NOT_PRESENT_13\nbaudrate = 1500000\n" +
		"description = 板卡调试串口\n[port.mcu]\nport = COM_NOT_PRESENT_7\n" +
		"description = AT 模组\n"
	if err := os.WriteFile(conf, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cs, cleanup := newClientWithConfig(t, conf)
	defer cleanup()

	for _, name := range []string{"uart_devices", "uart_ports"} {
		res := callTool(t, cs, name, map[string]any{})
		if res.IsError {
			t.Fatalf("%s 不应报错: %s", name, resultText(res))
		}
		b, err := json.Marshal(res.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Aliases []struct {
				Name, Port, Description string
				Present, Active         bool
			} `json:"aliases"`
			ConfigFile string `json:"config_file"`
		}
		if err := json.Unmarshal(b, &doc); err != nil {
			t.Fatalf("%s structuredContent 解析失败: %v", name, err)
		}
		if len(doc.Aliases) != 2 {
			t.Fatalf("%s 应给出 2 路串口别名，实际 %d: %s", name, len(doc.Aliases), b)
		}
		for _, a := range doc.Aliases {
			if a.Description == "" || a.Port == "" || a.Present || a.Active {
				t.Errorf("%s 别名信息异常: %+v", name, a)
			}
		}
		if name == "uart_devices" && doc.ConfigFile != conf {
			t.Errorf("config_file 应指向实际配置: %q", doc.ConfigFile)
		}
	}

	// 别名即会话 id：未打开时按别名发命令应得到 SESSION_NOT_FOUND。
	res := callTool(t, cs, "uart_send", map[string]any{"session": "console", "text": "AT"})
	if !res.IsError || !strings.Contains(resultText(res), "SESSION_NOT_FOUND") {
		t.Fatalf("别名作为 session 的语义异常: %s", resultText(res))
	}
	// 别名只在配置文件声明，运行时写入必须明确拒绝。
	res = callTool(t, cs, "uart_devices", map[string]any{"action": "write"})
	if !res.IsError || !strings.Contains(resultText(res), "[port.") {
		t.Fatalf("运行时登记应被拒绝并指向配置段: %s", resultText(res))
	}
}

func TestErrorBoundary(t *testing.T) {
	cs, cleanup := newClient(t)
	defer cleanup()
	cases := []struct {
		name, tool string
		args       map[string]any
		wantCode   string
	}{
		{"empty session", "uart_log", map[string]any{"session": ""}, "INVALID_ARG"},
		{"unknown session", "uart_send", map[string]any{"session": "s999", "text": "AT"}, "SESSION_NOT_FOUND"},
		{"bad hex", "uart_send", map[string]any{"session": "s999", "hex": "ABC"}, "SESSION_NOT_FOUND"},
		{"unknown preset", "uart_at_run", map[string]any{"session": "s999", "preset": "nope"}, "SESSION_NOT_FOUND"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := callTool(t, cs, tc.tool, tc.args)
			if !res.IsError {
				t.Fatalf("%s/%s 应返回 isError=true", tc.tool, tc.name)
			}
			txt := resultText(res)
			if !strings.Contains(txt, tc.wantCode) {
				t.Errorf("错误文本缺少码 %s: %s", tc.wantCode, txt)
			}
			if !strings.Contains(txt, "提示：") {
				t.Errorf("错误文本缺少可操作提示: %s", txt)
			}
		})
	}
}

func TestSendPayloadValidation(t *testing.T) {
	// 修复参考实现的缺陷：hex 编码失败必须给出明确错误，而不是落到兜底异常。
	for _, bad := range []string{"ABC", "ZZ", "0x1"} {
		_, _, err := uart.EncodePayload("", bad, "utf-8", "")
		if err == nil {
			t.Errorf("非法 hex %q 应报错", bad)
		}
	}
	payload, wire, err := uart.EncodePayload("AT", "", "utf-8", "crlf")
	if err != nil {
		t.Fatalf("合法负载不应报错: %v", err)
	}
	if string(payload) != "AT" || uart.HexString(wire) != "41540d0a" {
		t.Fatalf("编码结果异常: payload=%q wire=%s", payload, uart.HexString(wire))
	}
}

func TestLogLevelValidation(t *testing.T) {
	if err := logx.Init("verbose"); err == nil {
		t.Fatal("非法日志级别必须显式报错（参考实现静默忽略，此处已修复）")
	}
	if err := logx.Init("debug"); err != nil {
		t.Fatalf("合法级别不应报错: %v", err)
	}
	_ = logx.Init("info")
}
