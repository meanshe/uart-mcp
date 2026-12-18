// Package tools 是纯业务层：13 个 MCP 工具的 Handler 不 import MCP SDK，
// 便于单元测试与 SDK 代际隔离。
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/meanshe/uart-mcp/internal/at"
	"github.com/meanshe/uart-mcp/internal/config"
	"github.com/meanshe/uart-mcp/internal/contracts"
	"github.com/meanshe/uart-mcp/internal/mcperrors"
	"github.com/meanshe/uart-mcp/internal/uart"
)

// Handler 是所有工具处理函数的统一签名。
type Handler[In any, Out any] func(ctx context.Context, rt *Runtime, in In) (Out, error)

// Runtime 是业务层共享的运行期依赖。
type Runtime struct {
	Cfg     *config.Config
	Store   *uart.Store
	AT      *at.Engine
	Presets *at.PresetStore
	Devices *DeviceRegistry
}

// NewRuntime 装配业务层。
func NewRuntime(cfg *config.Config) *Runtime {
	store := uart.NewStore(uart.StoreConfig{
		MaxSessions: cfg.MaxSessions, MaxLogLines: cfg.MaxLogLines,
		SessionTTLS: cfg.SessionTTLS, ReaperInterval: cfg.ReaperInterval,
		HistorySize: cfg.HistorySize,
		Capture: uart.CaptureConfig{
			Enabled: cfg.CaptureEnabled, Dir: cfg.CaptureDir,
			MaxBytes: cfg.CaptureMaxBytes, Retention: cfg.CaptureRetention,
			QueueSize: cfg.CaptureQueueSize,
		},
		RS485: uart.RS485Config{
			Enabled: cfg.Mode == "rs485", AutoDirection: true,
			RTSActiveHigh: cfg.RS485RTSActiveHi,
			DelayBeforeMS: cfg.RS485DelayBefore, DelayAfterMS: cfg.RS485DelayAfter,
		},
	})
	presets := at.NewPresetStore(cfg.Presets)
	portsFile := cfg.PortsFile
	if portsFile == "" {
		portsFile = filepath.Join("config", "ports.json")
	}
	devices := NewDeviceRegistry(config.ExpandHome(portsFile))
	if err := devices.Load(); err != nil {
		// 登记文件缺失/损坏不阻断启动，具体错误在 uart_devices 里呈现。
		devices.loadErr = err
	}
	return &Runtime{
		Cfg: cfg, Store: store, Presets: presets, Devices: devices,
		AT: &at.Engine{
			Presets: presets,
			Defaults: at.Defaults{
				TimeoutMS: cfg.ATDefaultTimeoutMS, Retries: cfg.ATDefaultRetries,
				RetryIntervalMS: cfg.ATRetryIntervalMS, MaxWaitMS: cfg.MaxWaitMS,
			},
		},
	}
}

// fail 统一填充失败时的平铺字段，并返回同一个 *mcperrors.Error 供 SDK 渲染文本块。
func fail(ok *bool, code, message, hint *string, err error) error {
	e := mcperrors.From(err)
	*ok = false
	*code = string(e.Code)
	*message = e.Message
	*hint = e.Hint
	return e
}

func requireSession(rt *Runtime, id string) (*uart.Session, error) {
	if strings.TrimSpace(id) == "" {
		return nil, mcperrors.New(mcperrors.CodeInvalidArg, "缺少参数 session", "给会话 id，或先用 uart_sessions 查询")
	}
	return rt.Store.Get(id)
}

func clampInt(v, min, max int) int {
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}

func defaultStr(v, def string) string {
	if strings.TrimSpace(v) == "" {
		return def
	}
	return v
}

func settingsFrom(cfg *config.Config) uart.Settings {
	return uart.Settings{
		Baudrate: cfg.DefaultBaud, Bytesize: cfg.DefaultBytesz,
		Parity: cfg.DefaultParity, Stopbits: cfg.DefaultStop,
		FlowControl: cfg.FlowControl, TimeoutS: cfg.ReadTimeoutS,
		Mode: uart.Mode(cfg.Mode),
	}
}

func applyOpenOverrides(s *uart.Settings, in contracts.OpenInput) {
	if in.Baudrate > 0 {
		s.Baudrate = in.Baudrate
	}
	if in.Bytesize > 0 {
		s.Bytesize = in.Bytesize
	}
	if in.Parity != "" {
		s.Parity = in.Parity
	}
	if in.Stopbits > 0 {
		s.Stopbits = in.Stopbits
	}
	if in.FlowControl != "" {
		s.FlowControl = in.FlowControl
	}
	if in.Mode != "" {
		s.Mode = uart.Mode(in.Mode)
	}
	if in.TimeoutS > 0 {
		s.TimeoutS = in.TimeoutS
	}
}

func rs485From(cfg *config.Config) uart.RS485Config {
	return uart.RS485Config{
		Enabled: true, AutoDirection: true,
		RTSActiveHigh: cfg.RS485RTSActiveHi,
		DelayBeforeMS: cfg.RS485DelayBefore, DelayAfterMS: cfg.RS485DelayAfter,
	}
}

func rs485InfoFrom(st uart.RS485State) contracts.RS485Info {
	return contracts.RS485Info{
		Mode: string(st.Mode), AutoDirection: st.AutoDirection,
		Backend: st.Backend, Capability: st.Capability,
		RTSActiveHigh: st.RTSActiveHigh,
		DelayBeforeMS: st.DelayBeforeMS, DelayAfterMS: st.DelayAfterMS,
	}
}

func settingsInfo(s uart.Settings) contracts.Settings {
	return contracts.Settings{
		Baudrate: s.Baudrate, Bytesize: s.Bytesize, Parity: s.Parity,
		Stopbits: s.Stopbits, FlowControl: s.FlowControl, TimeoutS: s.TimeoutS,
	}
}

// ---------- 端口别名登记 ----------

// DeviceRegistry 管理 ports.json 里的别名 → 物理端口 + 默认参数。
type DeviceRegistry struct {
	mu      sync.Mutex
	path    string
	entries []contracts.DeviceEntry
	loadErr error
}

// NewDeviceRegistry 创建登记仓库（不立即读文件）。
func NewDeviceRegistry(path string) *DeviceRegistry {
	return &DeviceRegistry{path: path}
}

// Load 读取登记文件；文件不存在不是错误。
func (d *DeviceRegistry) Load() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	b, err := os.ReadFile(d.path)
	if err != nil {
		if os.IsNotExist(err) {
			d.entries = nil
			return nil
		}
		return fmt.Errorf("读取登记文件 %s 失败: %w", d.path, err)
	}
	var doc struct {
		Ports []contracts.DeviceEntry `json:"ports"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return fmt.Errorf("解析登记文件 %s 失败: %w", d.path, err)
	}
	d.entries = doc.Ports
	return nil
}

// List 返回登记项副本。
func (d *DeviceRegistry) List() []contracts.DeviceEntry {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]contracts.DeviceEntry(nil), d.entries...)
}

// Resolve 按别名解析，命中时返回登记项。
func (d *DeviceRegistry) Resolve(name string) (contracts.DeviceEntry, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, e := range d.entries {
		if e.Name == name {
			return e, true
		}
	}
	return contracts.DeviceEntry{}, false
}

// Write 原子覆盖写登记文件（临时文件 + rename）。
func (d *DeviceRegistry) Write(entries []contracts.DeviceEntry) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, e := range entries {
		if strings.TrimSpace(e.Name) == "" || strings.TrimSpace(e.Port) == "" {
			return mcperrors.New(mcperrors.CodeInvalidArg, "登记项非法", "每条登记至少需要 name 和 port")
		}
	}
	if err := os.MkdirAll(filepath.Dir(d.path), 0o755); err != nil {
		return mcperrors.New(mcperrors.CodeInvalidArg, "创建登记目录失败", "检查目录权限").WithDetail(err.Error())
	}
	b, err := json.MarshalIndent(struct {
		Ports []contracts.DeviceEntry `json:"ports"`
	}{Ports: entries}, "", "  ")
	if err != nil {
		return mcperrors.New(mcperrors.CodeInternal, "序列化登记项失败", "查看服务端 stderr 日志").WithDetail(err.Error())
	}
	tmp := d.path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return mcperrors.New(mcperrors.CodeInvalidArg, "写入登记文件失败", "检查目录是否存在、是否有写权限").WithDetail(err.Error())
	}
	if err := os.Rename(tmp, d.path); err != nil {
		_ = os.Remove(tmp)
		return mcperrors.New(mcperrors.CodeInvalidArg, "替换登记文件失败", "检查目录权限").WithDetail(err.Error())
	}
	d.entries = entries
	d.loadErr = nil
	return nil
}

// LoadError 返回启动时的登记文件错误（供 uart_devices 呈现）。
func (d *DeviceRegistry) LoadError() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.loadErr
}

// Path 返回登记文件路径。
func (d *DeviceRegistry) Path() string { return d.path }
