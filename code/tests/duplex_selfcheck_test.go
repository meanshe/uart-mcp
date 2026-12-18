// 自检：uart_send 之后到达的 RX 数据，必须能以 tx_seq 为游标、在 uart_log 抓到完整日志行。
// 全程走 MCP tools/call，串口后端用脚本化分片模拟，不依赖真实硬件。
package tests

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/meanshe/uart-mcp/internal/tools"
	"github.com/meanshe/uart-mcp/internal/uart"
)

// scriptedBackend 在收到第一次 Write（即 uart_send）之后，才按分片投递 RX，
// 保证被测数据严格发生在 send 之后；读取走 Session.readLoop 的真实路径。
type scriptedBackend struct {
	mu     sync.Mutex
	script [][]byte
	queue  [][]byte
	armed  bool
	gap    time.Duration
}

func (b *scriptedBackend) Name() string                     { return "scripted" }
func (b *scriptedBackend) Open(string, uart.Settings) error { return nil }
func (b *scriptedBackend) Close() error                     { return nil }
func (b *scriptedBackend) SetSettings(uart.Settings) error  { return nil }
func (b *scriptedBackend) GetSettings() uart.Settings       { return uart.DefaultSettings() }
func (b *scriptedBackend) SetLine(string, bool) (string, error) {
	return "software-tracked", nil
}
func (b *scriptedBackend) GetLine(string) (bool, string, error) {
	return false, "software-tracked", nil
}
func (b *scriptedBackend) ApplyRS485(uart.RS485Config) (uart.RS485State, error) {
	return uart.RS485State{Mode: uart.ModeRS485, Capability: uart.CapFull}, nil
}
func (b *scriptedBackend) RS485State() uart.RS485State {
	return uart.RS485State{Mode: uart.ModeRS232, Capability: uart.CapFull}
}
func (b *scriptedBackend) RollbackRS485() error { return nil }

func (b *scriptedBackend) Write(p []byte) (int, error) {
	b.mu.Lock()
	if !b.armed {
		b.queue = append(b.queue, b.script...)
		b.armed = true
	}
	b.mu.Unlock()
	return len(p), nil
}

func (b *scriptedBackend) Read(p []byte) (int, error) {
	b.mu.Lock()
	if len(b.queue) == 0 {
		b.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
		return 0, nil
	}
	chunk := b.queue[0]
	b.queue = b.queue[1:]
	b.mu.Unlock()
	if b.gap > 0 {
		time.Sleep(b.gap)
	}
	return copy(p, chunk), nil
}

func splitChunks(s string, n int) [][]byte {
	var out [][]byte
	for len(s) > 0 {
		k := n
		if k > len(s) {
			k = len(s)
		}
		out = append(out, []byte(s[:k]))
		s = s[k:]
	}
	return out
}

type sendDoc struct {
	OK        bool  `json:"ok"`
	TxSeq     int64 `json:"tx_seq"`
	SentBytes int   `json:"sent_bytes"`
}

type lineDoc struct {
	Seq  int64  `json:"seq"`
	Dir  string `json:"dir"`
	Text string `json:"text"`
}

type logDoc struct {
	OK        bool      `json:"ok"`
	Lines     []lineDoc `json:"lines"`
	LineCount int       `json:"line_count"`
	NextSeq   int64     `json:"next_seq"`
	TimedOut  bool      `json:"timed_out"`
}

func decodeDoc[T any](t *testing.T, res *sdk.CallToolResult) T {
	t.Helper()
	if res.IsError {
		t.Fatalf("工具调用不应报错: %s", resultText(res))
	}
	b, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var doc T
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatalf("structuredContent 解析失败: %v / %s", err, b)
	}
	return doc
}

func newSelfCheckClient(t *testing.T) (*sdk.ClientSession, *tools.Runtime, func()) {
	t.Helper()
	conf := filepath.Join(t.TempDir(), "uart-mcp.conf")
	body := "[port.console]\nport = SELFCHECK_MOCK\ndescription = 自检串口\n"
	if err := os.WriteFile(conf, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return newClientWithRuntime(t, conf)
}

// TestSelfCheck_RXLogLinesAfterSend 是验收清单第 1 项：send 之后的 RX 日志行可抓取。
func TestSelfCheck_RXLogLinesAfterSend(t *testing.T) {
	cs, rt, cleanup := newSelfCheckClient(t)
	defer cleanup()

	// 真机形态：命令行回显（RX）+ 跨分片输出行 + 无换行的提示符。
	// 每片 12 字节、间隔 8ms，比 COM13 实测的 32B 分片更苛刻。
	rx := "uname -a\r\r\nLinux friendlywrt 6.1.141 aarch64\r\nroot@FriendlyWrt:~# "
	backend := &scriptedBackend{script: splitChunks(rx, 12), gap: 8 * time.Millisecond}
	sess := uart.NewSession("console", "SELFCHECK_MOCK", "console", "alias",
		backend, uart.NewLog(4096), nil)
	sess.Start()
	if err := rt.Store.Inject(sess); err != nil {
		t.Fatal(err)
	}

	send := decodeDoc[sendDoc](t, callTool(t, cs, "uart_send", map[string]any{
		"session": "console", "text": "uname -a", "line_ending": "cr",
	}))
	if !send.OK || send.SentBytes != len("uname -a\r") {
		t.Fatalf("uart_send 结果异常: %+v", send)
	}
	t.Logf("send 返回 tx_seq=%d, sent_bytes=%d", send.TxSeq, send.SentBytes)

	since := send.TxSeq + 1
	const wantLine = "Linux friendlywrt 6.1.141 aarch64"

	// W1-1/W1-2: agent 的真实用法——带 pattern + follow_s 等目标行，
	// 跨 12B 分片的输出必须行化成完整一行后才命中，且回显不能混进来。
	hit := decodeDoc[logDoc](t, callTool(t, cs, "uart_log", map[string]any{
		"session": "console", "since_seq": since, "dir": "rx",
		"pattern": `Linux friendlywrt 6\.1\.141`, "follow_s": 2, "no_echo": true,
	}))
	t.Logf("pattern 查询: line_count=%d timed_out=%v lines=%+v", hit.LineCount, hit.TimedOut, hit.Lines)
	if hit.LineCount != 1 || hit.TimedOut {
		t.Fatalf("pattern 未命中跨分片合并后的完整行: %+v", hit)
	}
	if ln := hit.Lines[0]; ln.Text != wantLine || ln.Dir != "rx" || ln.Seq <= send.TxSeq {
		t.Fatalf("抓到的 RX 行不符合 send 之后 / dir=rx / 完整行: %+v", ln)
	}

	// W1-3: 无换行的提示符在静止后成行，follow_s 长轮询能等到它。
	prompt := decodeDoc[logDoc](t, callTool(t, cs, "uart_log", map[string]any{
		"session": "console", "since_seq": since, "dir": "rx",
		"pattern": `root@FriendlyWrt:~# $`, "follow_s": 2, "no_echo": true,
	}))
	if prompt.LineCount != 1 || prompt.TimedOut {
		t.Fatalf("follow_s 未抓到静止成行的提示符: %+v", prompt)
	}

	// W1-4: 用同一游标取全量增量，行不能被切碎、不能含命令行回显、方向必须 rx。
	query := map[string]any{
		"session": "console", "since_seq": since, "dir": "rx", "no_echo": true,
	}
	got := decodeDoc[logDoc](t, callTool(t, cs, "uart_log", query))
	t.Logf("全量增量查询: line_count=%d next_seq=%d", got.LineCount, got.NextSeq)
	for _, ln := range got.Lines {
		t.Logf("  seq=%d dir=%s text=%q", ln.Seq, ln.Dir, ln.Text)
	}
	if got.LineCount != 2 {
		t.Fatalf("RX 行应为完整 2 行（输出 + 提示符），实际 %d 行: %+v", got.LineCount, got.Lines)
	}
	var found bool
	for _, ln := range got.Lines {
		if ln.Dir != "rx" {
			t.Errorf("dir 过滤失效: %+v", ln)
		}
		if ln.Seq <= send.TxSeq {
			t.Errorf("since_seq 游标失效，出现 send 之前的行: %+v", ln)
		}
		if ln.Text == "uname -a" {
			t.Errorf("no_echo 未排除命令行回显行: %+v", ln)
		}
		if ln.Text == wantLine {
			found = true
		}
	}
	if !found {
		t.Fatalf("增量查询漏掉完整输出行: %+v", got.Lines)
	}

	// W1-5: 查询只读，重复用同一游标结果不减少。
	again := decodeDoc[logDoc](t, callTool(t, cs, "uart_log", query))
	if again.LineCount != got.LineCount {
		t.Fatalf("uart_log 不应消费日志: 首次 %d 行，二次 %d 行", got.LineCount, again.LineCount)
	}
}
