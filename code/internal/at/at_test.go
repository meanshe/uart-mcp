package at

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/meanshe/uart-mcp/internal/contracts"
	"github.com/meanshe/uart-mcp/internal/uart"
)

// mockBackend 用预置脚本模拟设备响应，无需真实串口。
type mockBackend struct {
	mu     sync.Mutex
	script [][]byte
	calls  int
	sess   *uart.Session
}

func (m *mockBackend) Name() string                         { return "mock" }
func (m *mockBackend) Open(string, uart.Settings) error     { return nil }
func (m *mockBackend) Close() error                         { return nil }
func (m *mockBackend) Read(p []byte) (int, error)           { return 0, nil }
func (m *mockBackend) SetSettings(uart.Settings) error      { return nil }
func (m *mockBackend) GetSettings() uart.Settings           { return uart.DefaultSettings() }
func (m *mockBackend) SetLine(string, bool) (string, error) { return "software-tracked", nil }
func (m *mockBackend) GetLine(string) (bool, string, error) { return false, "software-tracked", nil }
func (m *mockBackend) ApplyRS485(uart.RS485Config) (uart.RS485State, error) {
	return uart.RS485State{Mode: uart.ModeRS485, Capability: uart.CapFull}, nil
}
func (m *mockBackend) RS485State() uart.RS485State {
	return uart.RS485State{Mode: uart.ModeRS232, Capability: uart.CapFull}
}
func (m *mockBackend) RollbackRS485() error { return nil }

func (m *mockBackend) Write(p []byte) (int, error) {
	m.mu.Lock()
	idx := m.calls
	m.calls++
	var resp []byte
	if idx < len(m.script) {
		resp = m.script[idx]
	}
	m.mu.Unlock()
	if len(resp) > 0 {
		m.sess.Log.Append(resp, uart.DirRX)
	}
	return len(p), nil
}

func newMockSession(script [][]byte) *uart.Session {
	mb := &mockBackend{script: script}
	sess := uart.NewSession("s1", "MOCK", "MOCK", "direct", mb, uart.NewLog(4096), nil)
	mb.sess = sess
	return sess
}

func newTestEngine() *Engine {
	presets := NewPresetStore(map[string]contracts.Preset{
		"ati": {Cmd: "ATI", TimeoutMS: 100, LineEnding: "crlf", Mode: "text"},
	})
	return &Engine{
		Presets:  presets,
		Defaults: Defaults{TimeoutMS: 100, Retries: 0, RetryIntervalMS: 1, MaxWaitMS: 1000},
	}
}

func TestAT_OK(t *testing.T) {
	sess := newMockSession([][]byte{[]byte("ATI\r\nManufacturer: TEST\r\nOK\r\n")})
	res, err := newTestEngine().Run(context.Background(), sess, contracts.ATRunInput{Cmd: "ATI"})
	if err != nil {
		t.Fatalf("AT OK 不应报错: %v", err)
	}
	if !res.Matched || !res.OKResult || res.Code != "" || res.Attempts != 1 {
		t.Fatalf("AT OK 结果异常: %+v", res)
	}
}

func TestAT_ErrorAndCME(t *testing.T) {
	for _, tc := range []struct {
		name, resp, wantCode string
	}{
		{"plain error", "ERROR\r\n", ""},
		{"cme", "+CME ERROR: 3\r\n", "3"},
		{"cms", "+CMS ERROR: 302\r\n", "302"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sess := newMockSession([][]byte{[]byte(tc.resp)})
			res, err := newTestEngine().Run(context.Background(), sess, contracts.ATRunInput{Cmd: "AT+CPIN?"})
			if err != nil {
				t.Fatalf("AT 错误结果不应抛异常: %v", err)
			}
			if res.Code != string(mcperrorsCodeATErrorCode) {
				t.Errorf("期望 AT_ERROR_CODE，实际 %q", res.Code)
			}
			if res.ErrorCode != tc.wantCode {
				t.Errorf("错误码提取异常: got %q want %q", res.ErrorCode, tc.wantCode)
			}
		})
	}
}

// 避免测试里 import mcperrors，用常量字面量对齐 spec §7。
const mcperrorsCodeATErrorCode = "AT_ERROR_CODE"

func TestAT_Timeout(t *testing.T) {
	sess := newMockSession(nil)
	res, err := newTestEngine().Run(context.Background(), sess, contracts.ATRunInput{Cmd: "AT"})
	if err != nil {
		t.Fatalf("超时是正常结果，不应报错: %v", err)
	}
	if !res.TimedOut || res.Code != "AT_TIMEOUT" || res.Attempts != 1 {
		t.Fatalf("超时结果异常: %+v", res)
	}
}

func TestAT_RetryThenOK(t *testing.T) {
	// 第一次不响应，第二次返回 OK。
	sess := newMockSession([][]byte{nil, []byte("OK\r\n")})
	res, err := newTestEngine().Run(context.Background(), sess,
		contracts.ATRunInput{Cmd: "AT", Retries: 1})
	if err != nil {
		t.Fatalf("重试成功不应报错: %v", err)
	}
	if !res.Matched || !res.OKResult || res.Attempts != 2 {
		t.Fatalf("重试结果异常: %+v", res)
	}
}

func TestAT_RetryExhausted(t *testing.T) {
	sess := newMockSession([][]byte{nil, nil})
	res, err := newTestEngine().Run(context.Background(), sess,
		contracts.ATRunInput{Cmd: "AT", Retries: 1})
	if err != nil {
		t.Fatalf("重试耗尽是正常结果，不应报错: %v", err)
	}
	if !res.RetryExhausted || res.Code != "AT_RETRY_EXHAUSTED" || res.Attempts != 2 {
		t.Fatalf("重试耗尽结果异常: %+v", res)
	}
}

func TestAT_PresetNotFound(t *testing.T) {
	sess := newMockSession(nil)
	_, err := newTestEngine().Run(context.Background(), sess, contracts.ATRunInput{Preset: "nope"})
	if err == nil || !strings.Contains(err.Error(), "PRESET_NOT_FOUND") {
		t.Fatalf("期望 PRESET_NOT_FOUND，实际 %v", err)
	}
}

func TestAT_Captures(t *testing.T) {
	sess := newMockSession([][]byte{[]byte("+CSQ: 21,99\r\n\r\nOK\r\n")})
	res, err := newTestEngine().Run(context.Background(), sess, contracts.ATRunInput{
		Cmd:      "AT+CSQ",
		Captures: map[string]string{"rssi": `\+CSQ:\s*(\d+)`},
	})
	if err != nil {
		t.Fatalf("捕获测试不应报错: %v", err)
	}
	if res.Captures["rssi"] != "21" {
		t.Fatalf("命名捕获异常: %+v", res.Captures)
	}
}

func TestPresetStore(t *testing.T) {
	s := NewPresetStore(map[string]contracts.Preset{"builtin": {Cmd: "AT"}})
	if len(s.List()) != 1 {
		t.Fatal("内置预设应可见")
	}
	if err := s.Register("tmp", contracts.Preset{Cmd: "ATI"}); err != nil {
		t.Fatalf("注册预设失败: %v", err)
	}
	if _, src, ok := s.Get("tmp"); !ok || src != "runtime" {
		t.Fatal("运行时预设来源应为 runtime")
	}
	if err := s.Register("", contracts.Preset{Cmd: "AT"}); err == nil {
		t.Fatal("空名字应被拒")
	}
}
