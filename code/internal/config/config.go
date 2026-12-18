// Package config 负责 uart-mcp 的配置加载。
//
// 优先级：进程环境变量 > uart-mcp.conf 文件 > 内置默认值。
// 文件格式：KEY=VALUE，# 行注释，支持 export 前缀、${VAR} 展开与 [段名]。
// [port.<别名>] 段声明串口及其别名，别名即会话 id；[at.preset.*] 段声明 AT 预设。
// 配置文件只需列端口；其余可调项走内置默认，必要时用环境变量覆盖。
// 注意：不剥行内 # 注释，配置文件里禁止写行内注释。
package config

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/meanshe/uart-mcp/internal/contracts"
	"github.com/meanshe/uart-mcp/internal/logx"
)

// PortDef 是配置文件 [port.<alias>] 段声明的一路串口。
// Name 即别名，也是该串口会话的 session id；agent 靠 Description 判断用途。
type PortDef struct {
	Name        string
	Port        string
	Description string
	Baudrate    int
	Bytesize    int
	Parity      string
	Stopbits    float64
	FlowControl string
	Mode        string
	TimeoutS    float64
	Note        string
}

// Config 是运行期全部可配置项。
type Config struct {
	DefaultPort    string
	DefaultBaud    int
	DefaultBytesz  int
	DefaultParity  string
	DefaultStop    float64
	FlowControl    string
	ReadTimeoutS   float64
	DefaultWaitMS  int
	MaxReadS       float64
	MaxWaitMS      int
	MaxLogLines    int
	MaxSessions    int
	SessionTTLS    int
	ReaperInterval int
	HistorySize    int

	Mode             string
	RS485RTSActiveHi bool
	RS485DelayBefore int
	RS485DelayAfter  int

	ATDefaultTimeoutMS int
	ATDefaultRetries   int
	ATRetryIntervalMS  int
	ATPresetFile       string

	CaptureEnabled   bool
	CaptureDir       string
	CaptureMaxBytes  int64
	CaptureRetention int
	CaptureQueueSize int

	LogLevel    string
	LogDir      string
	MaxLogFrame int
	MCPBind     string
	MCPPort     int
	TokenFile   string

	// RPCLogEnabled / RPCLogDir 控制 JSON-RPC 2.0 原文落盘（默认关闭）。
	RPCLogEnabled bool
	RPCLogDir     string

	// Path 是实际命中的配置文件路径；空表示全部走内置默认。
	Path    string
	Ports   map[string]PortDef
	Presets map[string]contracts.Preset
}

const (
	defBaud        = 115200
	defBytesz      = 8
	defParity      = "N"
	defStop        = 1.0
	defFlow        = "none"
	defReadTimeout = 1.0
	defWaitMS      = 1000
	defMaxReadS    = 60.0
	defMaxWaitMS   = 30000
	defMaxLogLines = 4096
	defMaxSessions = 16
	defSessionTTL  = 900
	defReaper      = 15
	defHistory     = 20
	defMode        = "rs232"
	defATTimeoutMS = 1000
	defATRetries   = 0
	defATRetryMS   = 200
	defLogLevel    = "info"
	defMaxLogFrame = 512
	defMCPBind     = "127.0.0.1"
	defMCPPort     = 8767

	defCaptureEnabled   = true
	defCaptureMaxBytes  = 64 * 1024 * 1024
	defCaptureRetention = 3
	defCaptureQueueSize = 1024
)

const envPrefix = "UART_MCP_"

func defaults() *Config {
	return &Config{
		DefaultBaud: defBaud, DefaultBytesz: defBytesz, DefaultParity: defParity,
		DefaultStop: defStop, FlowControl: defFlow,
		ReadTimeoutS: defReadTimeout, DefaultWaitMS: defWaitMS,
		MaxReadS: defMaxReadS, MaxWaitMS: defMaxWaitMS,
		MaxLogLines: defMaxLogLines, MaxSessions: defMaxSessions,
		SessionTTLS: defSessionTTL, ReaperInterval: defReaper, HistorySize: defHistory,
		CaptureEnabled: defCaptureEnabled, CaptureMaxBytes: defCaptureMaxBytes,
		CaptureRetention: defCaptureRetention, CaptureQueueSize: defCaptureQueueSize,
		Mode: defMode, RS485RTSActiveHi: true,
		ATDefaultTimeoutMS: defATTimeoutMS, ATDefaultRetries: defATRetries,
		ATRetryIntervalMS: defATRetryMS,
		LogLevel:          defLogLevel, MaxLogFrame: defMaxLogFrame,
		MCPBind: defMCPBind, MCPPort: defMCPPort,
		Ports: map[string]PortDef{}, Presets: map[string]contracts.Preset{},
	}
}

// confFile 是解析后的配置：顶层键值 + 命名段。
type confFile struct {
	kv       map[string]string
	sections map[string]map[string]string
}

// Load 加载配置。path 非空时只用该路径；为空时按三个候选路径依次尝试，命中即返回。
func Load(path string) (*Config, error) {
	cf, used, err := loadFile(path)
	if err != nil {
		return nil, err
	}
	c := defaults()
	c.Path = used

	get := func(key string) (string, bool) {
		if v, ok := os.LookupEnv(envPrefix + key); ok {
			return v, true
		}
		if cf != nil {
			if v, ok := cf.kv[key]; ok {
				return v, true
			}
		}
		return "", false
	}
	str := func(key string, dst *string) {
		if v, ok := get(key); ok {
			*dst = v
		}
	}
	num := func(key string, dst *int) error {
		v, ok := get(key)
		if !ok {
			return nil
		}
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			return fmt.Errorf("配置 %s=%q 不是合法整数: %w", key, v, err)
		}
		*dst = n
		return nil
	}
	flt := func(key string, dst *float64) error {
		v, ok := get(key)
		if !ok {
			return nil
		}
		f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil {
			return fmt.Errorf("配置 %s=%q 不是合法数字: %w", key, v, err)
		}
		*dst = f
		return nil
	}
	boolean := func(key string, dst *bool) {
		v, ok := get(key)
		if !ok {
			return
		}
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "1", "true", "yes", "on":
			*dst = true
		default:
			*dst = false
		}
	}

	str("DEFAULT_PORT", &c.DefaultPort)
	str("DEFAULT_PARITY", &c.DefaultParity)
	str("FLOW_CONTROL", &c.FlowControl)
	str("MODE", &c.Mode)
	str("AT_PRESET_FILE", &c.ATPresetFile)
	str("LOG_LEVEL", &c.LogLevel)
	str("LOG_DIR", &c.LogDir)
	str("RPC_LOG_DIR", &c.RPCLogDir)
	str("MCP_BIND", &c.MCPBind)
	str("TOKEN_FILE", &c.TokenFile)
	str("CAPTURE_DIR", &c.CaptureDir)
	boolean("RS485_RTS_ACTIVE_HIGH", &c.RS485RTSActiveHi)
	boolean("CAPTURE_ENABLED", &c.CaptureEnabled)
	boolean("RPC_LOG", &c.RPCLogEnabled)

	for _, item := range []struct {
		key string
		dst *int
	}{
		{"DEFAULT_BAUDRATE", &c.DefaultBaud},
		{"DEFAULT_BYTESIZE", &c.DefaultBytesz},
		{"DEFAULT_WAIT_MS", &c.DefaultWaitMS},
		{"MAX_WAIT_MS", &c.MaxWaitMS},
		{"MAX_LOG_LINES", &c.MaxLogLines},
		{"MAX_SESSIONS", &c.MaxSessions},
		{"SESSION_TTL_S", &c.SessionTTLS},
		{"REAPER_INTERVAL_S", &c.ReaperInterval},
		{"HISTORY_SIZE", &c.HistorySize},
		{"RS485_DELAY_BEFORE_MS", &c.RS485DelayBefore},
		{"RS485_DELAY_AFTER_MS", &c.RS485DelayAfter},
		{"AT_DEFAULT_TIMEOUT_MS", &c.ATDefaultTimeoutMS},
		{"AT_DEFAULT_RETRIES", &c.ATDefaultRetries},
		{"AT_RETRY_INTERVAL_MS", &c.ATRetryIntervalMS},
		{"MAX_LOG_FRAME_BYTES", &c.MaxLogFrame},
		{"MCP_PORT", &c.MCPPort},
		{"CAPTURE_RETENTION", &c.CaptureRetention},
		{"CAPTURE_QUEUE_SIZE", &c.CaptureQueueSize},
	} {
		if err := num(item.key, item.dst); err != nil {
			return nil, err
		}
	}
	for _, item := range []struct {
		key string
		dst *float64
	}{
		{"DEFAULT_STOPBITS", &c.DefaultStop},
		{"READ_TIMEOUT_S", &c.ReadTimeoutS},
		{"MAX_READ_S", &c.MaxReadS},
	} {
		if err := flt(item.key, item.dst); err != nil {
			return nil, err
		}
	}
	if v, ok := get("CAPTURE_MAX_BYTES"); ok {
		n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if err != nil {
			return nil, fmt.Errorf("配置 CAPTURE_MAX_BYTES=%q 不是合法整数: %w", v, err)
		}
		c.CaptureMaxBytes = n
	}
	if c.CaptureDir == "" {
		// 默认落在家目录，绝不写进安装态（安装态禁止本地数据文件）。
		if home, err := os.UserHomeDir(); err == nil {
			c.CaptureDir = filepath.Join(home, ".uart-mcp", "capture")
		}
	} else {
		c.CaptureDir = ExpandHome(c.CaptureDir)
	}

	// 端口别名：只看 [port.*] 段；别名即会话 id，配置文件是唯一登记处。
	if cf != nil {
		mergePorts(c.Ports, cf.sections)
	}
	// 预设：配置内 [at.preset.*] 段，再叠加独立预设文件（后者覆盖同名）。
	if cf != nil {
		mergePresets(c.Presets, cf.sections)
	}
	if c.ATPresetFile != "" {
		extra, err := parseConfFile(ExpandHome(c.ATPresetFile))
		if err != nil {
			return nil, err
		}
		if extra != nil {
			mergePresets(c.Presets, extra.sections)
		}
	}
	c.DefaultParity = strings.ToUpper(strings.TrimSpace(c.DefaultParity))
	c.FlowControl = strings.ToLower(strings.TrimSpace(c.FlowControl))
	c.Mode = strings.ToLower(strings.TrimSpace(c.Mode))
	if c.Mode == "" {
		c.Mode = defMode
	}
	return c, nil
}

// mergePorts 把 [port.<alias>] 段解析为别名登记表。缺少 port 的段忽略并告警。
func mergePorts(dst map[string]PortDef, sections map[string]map[string]string) {
	const prefix = "port."
	for sec, kv := range sections {
		if !strings.HasPrefix(sec, prefix) {
			continue
		}
		name := strings.TrimPrefix(sec, prefix)
		if name == "" {
			continue
		}
		p := PortDef{Name: name}
		for k, v := range kv {
			v = strings.TrimSpace(v)
			switch strings.ToLower(k) {
			case "port", "device":
				p.Port = v
			case "description", "desc":
				p.Description = v
			case "note":
				p.Note = v
			case "baudrate":
				p.Baudrate, _ = strconv.Atoi(v)
			case "bytesize":
				p.Bytesize, _ = strconv.Atoi(v)
			case "parity":
				p.Parity = v
			case "stopbits":
				p.Stopbits, _ = strconv.ParseFloat(v, 64)
			case "flow_control":
				p.FlowControl = v
			case "mode":
				p.Mode = v
			case "timeout_s":
				p.TimeoutS, _ = strconv.ParseFloat(v, 64)
			}
		}
		if p.Port == "" {
			logx.Warn("port_alias_missing_device", "alias", name, "note", "段内需要 port=物理端口名")
			continue
		}
		dst[name] = p
	}
}

func mergePresets(dst map[string]contracts.Preset, sections map[string]map[string]string) {
	const prefix = "at.preset."
	for sec, kv := range sections {
		if !strings.HasPrefix(sec, prefix) {
			continue
		}
		name := strings.TrimPrefix(sec, prefix)
		if name == "" {
			continue
		}
		p := contracts.Preset{}
		for k, v := range kv {
			switch strings.ToLower(k) {
			case "cmd":
				p.Cmd = v
			case "expect":
				p.Expect = v
			case "error_re":
				p.ErrorRe = v
			case "timeout_ms":
				p.TimeoutMS, _ = strconv.Atoi(strings.TrimSpace(v))
			case "retries":
				p.Retries, _ = strconv.Atoi(strings.TrimSpace(v))
			case "retry_interval_ms":
				p.RetryIntervalMS, _ = strconv.Atoi(strings.TrimSpace(v))
			case "mode":
				p.Mode = v
			case "line_ending":
				p.LineEnding = v
			}
		}
		if p.Cmd != "" {
			dst[name] = p
		}
	}
}

func loadFile(path string) (*confFile, string, error) {
	var candidates []string
	if path != "" {
		// 显式指定路径不存在时给出明确日志，避免静默回退到默认配置造成困惑。
		if _, err := os.Stat(path); err != nil && os.IsNotExist(err) {
			logx.Warn("config_file_missing", "path", path, "note", "使用内置默认配置")
		}
		candidates = []string{path}
	} else {
		candidates = []string{
			filepath.Join("config", "uart-mcp.conf"),
			filepath.Join(".", "uart-mcp.conf"),
		}
		if home, err := os.UserHomeDir(); err == nil {
			candidates = append(candidates, filepath.Join(home, ".config", "uart-mcp", "uart-mcp.conf"))
		}
	}
	for _, c := range candidates {
		cf, err := parseConfFile(c)
		if err != nil {
			return nil, "", err
		}
		if cf != nil {
			return cf, c, nil
		}
	}
	return &confFile{kv: map[string]string{}, sections: map[string]map[string]string{}}, "", nil
}

// parseConfFile 解析单个配置文件；文件不存在返回 (nil, nil)。
func parseConfFile(path string) (*confFile, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("打开配置文件 %s: %w", path, err)
	}
	defer f.Close()

	cf := &confFile{kv: map[string]string{}, sections: map[string]map[string]string{}}
	section := ""
	sc := bufio.NewScanner(f)
	line := 0
	for sc.Scan() {
		line++
		raw := strings.TrimSpace(sc.Text())
		if raw == "" || strings.HasPrefix(raw, "#") {
			continue
		}
		if strings.HasPrefix(raw, "[") && strings.HasSuffix(raw, "]") {
			section = strings.TrimSpace(raw[1 : len(raw)-1])
			if cf.sections[section] == nil {
				cf.sections[section] = map[string]string{}
			}
			continue
		}
		raw = strings.TrimPrefix(raw, "export ")
		k, v, ok := strings.Cut(raw, "=")
		if !ok {
			return nil, fmt.Errorf("配置文件 %s 第 %d 行格式错误: %q", path, line, raw)
		}
		key := strings.TrimSpace(k)
		val := strings.Trim(strings.TrimSpace(v), "\"'")
		val = os.ExpandEnv(val)
		if section == "" {
			// 顶层键统一存成「无前缀大写」形式，与 get() 的查询口径一致：
			// 文件里可写 UART_MCP_LOG_LEVEL，环境变量也用同一名字。
			key = strings.TrimPrefix(strings.ToUpper(key), envPrefix)
			cf.kv[key] = val
		} else {
			cf.sections[section][strings.ToLower(key)] = val
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("读取配置文件 %s: %w", path, err)
	}
	return cf, nil
}

// ExpandHome 把 ~ 展开为用户主目录。
func ExpandHome(p string) string {
	if p != "~" && !strings.HasPrefix(p, "~/") {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return p
	}
	if p == "~" {
		return home
	}
	return filepath.Join(home, p[2:])
}

// Redact 返回可安全写日志的配置快照：绝不含 token / 凭据。
func (c *Config) Redact() map[string]any {
	return map[string]any{
		"default_port": c.DefaultPort, "default_baud": c.DefaultBaud,
		"default_bytesize": c.DefaultBytesz, "default_parity": c.DefaultParity,
		"default_stopbits": c.DefaultStop, "flow_control": c.FlowControl,
		"read_timeout_s": c.ReadTimeoutS, "default_wait_ms": c.DefaultWaitMS,
		"max_read_s": c.MaxReadS, "max_wait_ms": c.MaxWaitMS,
		"max_log_lines": c.MaxLogLines, "max_sessions": c.MaxSessions,
		"session_ttl_s": c.SessionTTLS, "reaper_interval_s": c.ReaperInterval,
		"capture_enabled": c.CaptureEnabled, "capture_dir": c.CaptureDir,
		"capture_max_bytes": c.CaptureMaxBytes, "capture_retention": c.CaptureRetention,
		"mode": c.Mode, "rs485_rts_active_high": c.RS485RTSActiveHi,
		"rs485_delay_before_ms": c.RS485DelayBefore, "rs485_delay_after_ms": c.RS485DelayAfter,
		"at_default_timeout_ms": c.ATDefaultTimeoutMS, "at_default_retries": c.ATDefaultRetries,
		"log_level": c.LogLevel, "log_dir": c.LogDir,
		"mcp_bind": c.MCPBind, "mcp_port": c.MCPPort,
		"config_file": c.Path, "port_count": len(c.Ports), "preset_count": len(c.Presets),
	}
}
