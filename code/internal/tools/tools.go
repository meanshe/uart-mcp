// Package tools 是纯业务层：MCP 工具的 Handler 不 import MCP SDK，
// 便于单元测试与 SDK 代际隔离。
package tools

import (
	"context"
	"sort"
	"strings"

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
}

// NewRuntime 装配业务层。别名登记表直接来自配置 [port.*] 段，不读额外文件。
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
	return &Runtime{
		Cfg: cfg, Store: store, Presets: presets,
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
		return nil, mcperrors.New(mcperrors.CodeInvalidArg, "缺少参数 session", "给会话 id（别名或物理端口名），或先用 uart_ports 查询")
	}
	return rt.Store.Get(id)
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

// applyPortDef 把别名段的声明覆盖到默认参数上；未声明的键保持内置默认。
func applyPortDef(s *uart.Settings, d config.PortDef) {
	if d.Baudrate > 0 {
		s.Baudrate = d.Baudrate
	}
	if d.Bytesize > 0 {
		s.Bytesize = d.Bytesize
	}
	if d.Parity != "" {
		s.Parity = d.Parity
	}
	if d.Stopbits > 0 {
		s.Stopbits = d.Stopbits
	}
	if d.FlowControl != "" {
		s.FlowControl = d.FlowControl
	}
	if d.Mode != "" {
		s.Mode = uart.Mode(d.Mode)
	}
	if d.TimeoutS > 0 {
		s.TimeoutS = d.TimeoutS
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

// ---------- 端口别名（配置 [port.<alias>] 段） ----------

// aliasDefs 返回按别名排序的登记项，保证多次查询结果稳定。
func aliasDefs(rt *Runtime) []config.PortDef {
	defs := make([]config.PortDef, 0, len(rt.Cfg.Ports))
	for _, d := range rt.Cfg.Ports {
		defs = append(defs, d)
	}
	sort.Slice(defs, func(i, j int) bool { return defs[i].Name < defs[j].Name })
	return defs
}

// portPresence 返回当前枚举到的物理端口集合（含被占用端口）。
func portPresence() map[string]bool {
	ports, err := uart.ListPorts()
	if err != nil {
		return map[string]bool{}
	}
	m := make(map[string]bool, len(ports))
	for _, p := range ports {
		m[p.Device] = true
	}
	return m
}

func aliasInfo(rt *Runtime, d config.PortDef, present map[string]bool) contracts.AliasInfo {
	a := contracts.AliasInfo{
		Name: d.Name, Port: d.Port, Description: d.Description,
		Baudrate: d.Baudrate, Note: d.Note, Present: present[d.Port],
	}
	if s, err := rt.Store.Get(d.Name); err == nil {
		a.Session, a.Active = s.ID, true
	}
	return a
}

// aliasCatalog 构造别名目录：description 是 agent 选串口的依据，present 标出当前在位端口。
func aliasCatalog(rt *Runtime) []contracts.AliasInfo {
	present := portPresence()
	defs := aliasDefs(rt)
	out := make([]contracts.AliasInfo, 0, len(defs))
	for _, d := range defs {
		out = append(out, aliasInfo(rt, d, present))
	}
	return out
}

// aliasByPort 按物理端口反查别名，用于给枚举结果补 alias 字段。
func aliasByPort(rt *Runtime) map[string]string {
	out := map[string]string{}
	for _, d := range aliasDefs(rt) {
		if _, exists := out[d.Port]; !exists {
			out[d.Port] = d.Name
		}
	}
	return out
}

// sessionID 由目标名生成稳定的会话 id：别名直接用，物理端口去掉 /dev/ 前缀并替换非法字符。
func sessionID(target string) string {
	id := strings.TrimPrefix(target, "/dev/")
	var b strings.Builder
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "port"
	}
	return b.String()
}
