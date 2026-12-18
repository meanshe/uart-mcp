// Package contracts 定义 10 个 MCP 工具的输入输出契约（8 核心 + 2 可选扩展）。
//
// 只放纯 struct 与 tag，不含业务逻辑，也不 import MCP SDK —— 这样
// internal/tools 与 internal/mcp 之间不会形成循环依赖。
// 注意：SDK 推断的 schema 默认 additionalProperties=false，任何字段
// （包括兼容/废弃字段）都必须在这里显式声明，否则调用会在进 handler 前被拒。
package contracts

// ---------- 公共辅助结构 ----------

// PortInfo 是一个枚举到的串口设备。
type PortInfo struct {
	Device       string `json:"device" jsonschema:"设备名，如 COM3 或 /dev/ttyUSB0"`
	Description  string `json:"description" jsonschema:"设备描述"`
	HWID         string `json:"hwid" jsonschema:"硬件 ID"`
	VID          string `json:"vid,omitempty" jsonschema:"USB 厂商 ID，非 USB 设备为空"`
	PID          string `json:"pid,omitempty" jsonschema:"USB 产品 ID，非 USB 设备为空"`
	SerialNumber string `json:"serial_number,omitempty" jsonschema:"序列号"`
	Manufacturer string `json:"manufacturer,omitempty" jsonschema:"制造商"`
	Product      string `json:"product,omitempty" jsonschema:"产品名"`
	Location     string `json:"location,omitempty" jsonschema:"总线位置"`
	Busy         bool   `json:"busy" jsonschema:"是否已被占用"`
	Source       string `json:"source" jsonschema:"枚举来源"`
	Alias        string `json:"alias,omitempty" jsonschema:"配置中登记该物理端口的别名，等于会话 id"`
}

// AliasInfo 是配置里声明的一路串口，agent 靠 description 判断与哪路通信。
type AliasInfo struct {
	Name        string `json:"name" jsonschema:"别名，同时是会话 id"`
	Port        string `json:"port" jsonschema:"物理端口名"`
	Description string `json:"description" jsonschema:"用途说明，agent 选串口的依据"`
	Baudrate    int    `json:"baudrate" jsonschema:"声明的波特率，0 表示用内置默认"`
	Note        string `json:"note,omitempty" jsonschema:"备注"`
	Session     string `json:"session,omitempty" jsonschema:"已打开时的会话 id，等于别名"`
	Active      bool   `json:"active" jsonschema:"是否已建立会话"`
	Present     bool   `json:"present" jsonschema:"物理端口当前是否被枚举到"`
}

// EnvInfo 描述运行环境。
type EnvInfo struct {
	OSName        string `json:"os_name" jsonschema:"操作系统名称"`
	Platform      string `json:"platform" jsonschema:"平台标识"`
	NativeBackend bool   `json:"native_backend" jsonschema:"是否使用原生串口后端"`
}

// BackendInfo 描述后端与 RS485 能力。
type BackendInfo struct {
	Name            string `json:"name" jsonschema:"后端名称"`
	RS485Mode       string `json:"rs485_mode" jsonschema:"当前 RS485 模式"`
	RS485Capability string `json:"rs485_capability" jsonschema:"能力：full / degraded / unsupported"`
}

// Settings 是串口参数快照。
type Settings struct {
	Baudrate    int     `json:"baudrate" jsonschema:"波特率"`
	Bytesize    int     `json:"bytesize" jsonschema:"数据位 5/6/7/8"`
	Parity      string  `json:"parity" jsonschema:"校验位 N/E/O/M/S"`
	Stopbits    float64 `json:"stopbits" jsonschema:"停止位 1 / 1.5 / 2"`
	FlowControl string  `json:"flow_control" jsonschema:"流控 none/xonxoff/rtscts/dsrdtr"`
	TimeoutS    float64 `json:"timeout_s" jsonschema:"底层读超时（秒）"`
}

// RS485Info 是 RS485 配置快照。
type RS485Info struct {
	Mode          string `json:"mode" jsonschema:"电气模式 rs232 / rs485"`
	AutoDirection bool   `json:"auto_direction" jsonschema:"是否启用半双工方向自动控制"`
	Backend       string `json:"backend" jsonschema:"方向控制实现：kernel-ioctl / rts-software / none"`
	Capability    string `json:"capability" jsonschema:"full / degraded / unsupported"`
	RTSActiveHigh bool   `json:"rts_active_high" jsonschema:"发送期间 RTS 有效电平"`
	DelayBeforeMS int    `json:"delay_before_ms" jsonschema:"置位后到发送的延时（毫秒）"`
	DelayAfterMS  int    `json:"delay_after_ms" jsonschema:"发完到恢复接收的延时（毫秒）"`
}

// SessionInfo 是会话快照。
type SessionInfo struct {
	Session        string    `json:"session" jsonschema:"会话 id，等于别名或物理端口名"`
	Alias          string    `json:"alias,omitempty" jsonschema:"配置别名；直接按物理端口打开时为空"`
	Port           string    `json:"port" jsonschema:"物理端口"`
	Target         string    `json:"target" jsonschema:"open 时传入的原始目标（可能是别名）"`
	Source         string    `json:"source" jsonschema:"alias / direct"`
	State          string    `json:"state" jsonschema:"opening / ready / busy / dead / closing / closed"`
	Settings       Settings  `json:"settings" jsonschema:"当前串口参数"`
	RS485          RS485Info `json:"rs485" jsonschema:"RS485 配置快照"`
	BytesRX        int64     `json:"bytes_rx" jsonschema:"累计接收字节"`
	BytesTX        int64     `json:"bytes_tx" jsonschema:"累计发送字节"`
	Lines          int       `json:"lines" jsonschema:"当前保留的日志行数"`
	DroppedLines   int64     `json:"dropped_lines" jsonschema:"因行数上限丢弃的行数"`
	PendingBytes   int       `json:"pending_bytes" jsonschema:"尚未成行的半行字节数"`
	LastSeq        int64     `json:"last_seq" jsonschema:"最后一行日志序号"`
	CaptureRaw     string    `json:"capture_raw,omitempty" jsonschema:"原始流落盘路径，可用于 tail -F"`
	CaptureJsonl   string    `json:"capture_jsonl,omitempty" jsonschema:"结构化行日志落盘路径"`
	CaptureError   string    `json:"capture_error,omitempty" jsonschema:"采集降级原因，空表示正常"`
	CaptureDropped int64     `json:"capture_dropped" jsonschema:"因队列满或采集未启用而未落盘的事件数"`
	CaptureBytes   int64     `json:"capture_bytes" jsonschema:"已写入 raw 文件的字节数"`
	CaptureEnabled bool      `json:"capture_enabled" jsonschema:"采集旁路是否启用"`
	Created        float64   `json:"created" jsonschema:"创建时间（epoch 秒）"`
	LastUsed       float64   `json:"last_used" jsonschema:"最后使用时间（epoch 秒）"`
	IdleS          float64   `json:"idle_s" jsonschema:"空闲秒数"`
	Open           bool      `json:"open" jsonschema:"是否处于打开状态"`
	Error          string    `json:"error,omitempty" jsonschema:"读线程异常信息"`
}

// LineInfo 是 uart_log 返回的一行。
type LineInfo struct {
	Seq  int64   `json:"seq" jsonschema:"行序号，单调递增"`
	T    float64 `json:"t" jsonschema:"时刻（epoch 秒）"`
	Dir  string  `json:"dir" jsonschema:"方向 rx / tx"`
	Len  int     `json:"len" jsonschema:"原始字节数"`
	Text string  `json:"text" jsonschema:"行文本（已剥行尾）"`
}

// OpenSession 是 devices 返回里的活动会话摘要。
type OpenSession struct {
	Session string `json:"session" jsonschema:"会话 id"`
	Port    string `json:"port" jsonschema:"物理端口"`
	Target  string `json:"target" jsonschema:"原始目标"`
	Open    bool   `json:"open" jsonschema:"是否打开"`
}

// Preset 是一条 AT 指令模板。
type Preset struct {
	Cmd             string            `json:"cmd" jsonschema:"指令内容，必填"`
	Expect          string            `json:"expect,omitempty" jsonschema:"成功匹配正则；空则用内置 OK 结果码"`
	ErrorRe         string            `json:"error_re,omitempty" jsonschema:"错误匹配正则；空则用内置 ERROR/+CME/+CMS 规则"`
	Captures        map[string]string `json:"captures,omitempty" jsonschema:"命名捕获组名到正则的映射"`
	TimeoutMS       int               `json:"timeout_ms,omitempty" jsonschema:"单次超时毫秒"`
	Retries         int               `json:"retries,omitempty" jsonschema:"重试次数"`
	RetryIntervalMS int               `json:"retry_interval_ms,omitempty" jsonschema:"重试间隔毫秒"`
	Mode            string            `json:"mode,omitempty" jsonschema:"负载模式 text / hex"`
	LineEnding      string            `json:"line_ending,omitempty" jsonschema:"追加行尾 none/nl/cr/lf/crlf 或自定义"`
}

// PresetEntry 是带名字与来源的预设。
type PresetEntry struct {
	Name   string `json:"name" jsonschema:"预设名"`
	Source string `json:"source" jsonschema:"来源 config / file / runtime"`
	Preset Preset `json:"preset" jsonschema:"预设内容"`
}

// ---------- 1. uart_ports（核心） ----------

type PortsInput struct {
	IncludeBusy bool `json:"include_busy,omitempty" jsonschema:"是否包含已被占用的端口，默认 false"`
}

type PortsOutput struct {
	OK          bool        `json:"ok" jsonschema:"查询是否成功"`
	Ports       []PortInfo  `json:"ports" jsonschema:"可用串口列表"`
	Aliases     []AliasInfo `json:"aliases" jsonschema:"配置声明的串口别名目录，按 description 选择"`
	Count       int         `json:"count" jsonschema:"端口数量"`
	Environment EnvInfo     `json:"environment" jsonschema:"运行环境"`
	Backend     BackendInfo `json:"backend" jsonschema:"后端与 RS485 能力"`
	Code        string      `json:"code,omitempty" jsonschema:"错误码，成功时为空"`
	Message     string      `json:"message,omitempty" jsonschema:"错误描述，成功时为空"`
	Hint        string      `json:"hint,omitempty" jsonschema:"可操作的修复建议，成功时为空"`
}

// ---------- 2. uart_open（核心） ----------

type OpenInput struct {
	Port        string  `json:"port" jsonschema:"物理端口名或登记别名，必填"`
	Baudrate    int     `json:"baudrate,omitempty" jsonschema:"波特率，默认 115200"`
	Bytesize    int     `json:"bytesize,omitempty" jsonschema:"数据位 5/6/7/8，默认 8"`
	Parity      string  `json:"parity,omitempty" jsonschema:"校验位 N/E/O/M/S，默认 N"`
	Stopbits    float64 `json:"stopbits,omitempty" jsonschema:"停止位 1 / 1.5 / 2，默认 1"`
	FlowControl string  `json:"flow_control,omitempty" jsonschema:"流控 none/xonxoff/rtscts/dsrdtr，默认 none"`
	Mode        string  `json:"mode,omitempty" jsonschema:"电气模式 rs232 / rs485，默认 rs232"`
	TimeoutS    float64 `json:"timeout_s,omitempty" jsonschema:"底层读超时（秒），默认 1"`
}

type OpenOutput struct {
	OK             bool      `json:"ok" jsonschema:"打开是否成功"`
	Session        string    `json:"session" jsonschema:"会话 id，等于别名或物理端口名"`
	Alias          string    `json:"alias,omitempty" jsonschema:"配置别名；直接按物理端口打开时为空"`
	Port           string    `json:"port" jsonschema:"物理端口"`
	Target         string    `json:"target" jsonschema:"open 时传入的原始目标"`
	Source         string    `json:"source" jsonschema:"alias / direct"`
	Settings       Settings  `json:"settings" jsonschema:"生效的串口参数"`
	RS485          RS485Info `json:"rs485" jsonschema:"RS485 配置快照"`
	CaptureRaw     string    `json:"capture_raw,omitempty" jsonschema:"原始流落盘路径，可直接 tail -F"`
	CaptureJsonl   string    `json:"capture_jsonl,omitempty" jsonschema:"结构化行日志落盘路径"`
	CaptureError   string    `json:"capture_error,omitempty" jsonschema:"采集降级原因，空表示正常"`
	CaptureEnabled bool      `json:"capture_enabled" jsonschema:"采集旁路是否启用"`
	BytesRX        int64     `json:"bytes_rx" jsonschema:"累计接收字节"`
	BytesTX        int64     `json:"bytes_tx" jsonschema:"累计发送字节"`
	Lines          int       `json:"lines" jsonschema:"当前日志行数"`
	LastSeq        int64     `json:"last_seq" jsonschema:"当前最后一行序号"`
	Created        float64   `json:"created" jsonschema:"创建时间（epoch 秒）"`
	Open           bool      `json:"open" jsonschema:"是否打开"`
	Code           string    `json:"code,omitempty" jsonschema:"错误码，成功时为空"`
	Message        string    `json:"message,omitempty" jsonschema:"错误描述，成功时为空"`
	Hint           string    `json:"hint,omitempty" jsonschema:"可操作的修复建议，成功时为空"`
}

// ---------- 3. uart_close（核心） ----------

type CloseInput struct {
	Session string `json:"session,omitempty" jsonschema:"会话 id；与 all 二选一"`
	All     bool   `json:"all,omitempty" jsonschema:"是否关闭全部活动会话"`
}

type CloseOutput struct {
	OK            bool     `json:"ok" jsonschema:"关闭是否成功"`
	Closed        []string `json:"closed" jsonschema:"本次实际关闭的会话 id"`
	AlreadyClosed []string `json:"already_closed" jsonschema:"本就处于已关闭状态的会话"`
	NotFound      []string `json:"not_found" jsonschema:"未找到的会话"`
	BytesRX       int64    `json:"bytes_rx" jsonschema:"累计接收字节"`
	BytesTX       int64    `json:"bytes_tx" jsonschema:"累计发送字节"`
	CloseError    string   `json:"close_error,omitempty" jsonschema:"关闭底层句柄时的错误原文"`
	Code          string   `json:"code,omitempty" jsonschema:"错误码，成功时为空"`
	Message       string   `json:"message,omitempty" jsonschema:"错误描述，成功时为空"`
	Hint          string   `json:"hint,omitempty" jsonschema:"可操作的修复建议，成功时为空"`
}

// ---------- 4. uart_sessions（核心） ----------

type SessionsInput struct {
	IncludeClosed bool `json:"include_closed,omitempty" jsonschema:"是否包含已关闭会话的历史记录"`
	Limit         int  `json:"limit,omitempty" jsonschema:"最多返回条数，默认 50"`
}

type SessionsOutput struct {
	OK              bool          `json:"ok" jsonschema:"查询是否成功"`
	Sessions        []SessionInfo `json:"sessions" jsonschema:"会话快照列表"`
	Total           int           `json:"total" jsonschema:"满足条件的会话总数"`
	Active          int           `json:"active" jsonschema:"当前活动会话数"`
	MaxSessions     int           `json:"max_sessions" jsonschema:"活动会话数上限"`
	ReaperIntervalS int           `json:"reaper_interval_s" jsonschema:"空闲回收扫描间隔秒数"`
	Code            string        `json:"code,omitempty" jsonschema:"错误码，成功时为空"`
	Message         string        `json:"message,omitempty" jsonschema:"错误描述，成功时为空"`
	Hint            string        `json:"hint,omitempty" jsonschema:"可操作的修复建议，成功时为空"`
}

// ---------- 5. uart_config（核心，含 RS485 方向参数） ----------

type ConfigInput struct {
	Session       string  `json:"session" jsonschema:"会话 id，必填"`
	Baudrate      int     `json:"baudrate,omitempty" jsonschema:"波特率，0 表示不改"`
	Bytesize      int     `json:"bytesize,omitempty" jsonschema:"数据位，0 表示不改"`
	Parity        string  `json:"parity,omitempty" jsonschema:"校验位，空表示不改"`
	Stopbits      float64 `json:"stopbits,omitempty" jsonschema:"停止位，0 表示不改"`
	FlowControl   string  `json:"flow_control,omitempty" jsonschema:"流控，空表示不改"`
	Mode          string  `json:"mode,omitempty" jsonschema:"电气模式 rs232 / rs485，空表示不改"`
	TimeoutS      float64 `json:"timeout_s,omitempty" jsonschema:"读超时秒数，0 或不传表示不改；有效值 > 0"`
	RTSActiveHigh *bool   `json:"rts_active_high,omitempty" jsonschema:"发送期间 RTS 有效电平，不传表示不改"`
	DelayBeforeMS int     `json:"delay_before_ms,omitempty" jsonschema:"置位后到发送的延时毫秒，0 表示不改"`
	DelayAfterMS  int     `json:"delay_after_ms,omitempty" jsonschema:"发完到恢复接收的延时毫秒，0 表示不改"`
	AutoDirection *bool   `json:"auto_direction,omitempty" jsonschema:"是否启用自动方向控制，不传表示不改"`
}

type ConfigOutput struct {
	OK         bool      `json:"ok" jsonschema:"操作是否成功"`
	Session    string    `json:"session" jsonschema:"会话 id"`
	Changed    bool      `json:"changed" jsonschema:"是否实际修改了参数"`
	Settings   Settings  `json:"settings" jsonschema:"生效后的完整参数"`
	RS485      RS485Info `json:"rs485" jsonschema:"RS485 配置快照"`
	RolledBack bool      `json:"rolled_back" jsonschema:"修改失败时是否已回滚到原参数"`
	Note       string    `json:"note,omitempty" jsonschema:"能力差异或降级说明"`
	Code       string    `json:"code,omitempty" jsonschema:"错误码，成功时为空"`
	Message    string    `json:"message,omitempty" jsonschema:"错误描述，成功时为空"`
	Hint       string    `json:"hint,omitempty" jsonschema:"可操作的修复建议，成功时为空"`
}

// ---------- 6. uart_send（核心，纯写不等待） ----------

type SendInput struct {
	Session    string `json:"session" jsonschema:"会话 id，必填"`
	Text       string `json:"text,omitempty" jsonschema:"文本负载；与 hex 二选一"`
	Hex        string `json:"hex,omitempty" jsonschema:"十六进制串，可含空格与 0x 前缀；与 text 二选一"`
	Encoding   string `json:"encoding,omitempty" jsonschema:"文本编码，默认 utf-8"`
	LineEnding string `json:"line_ending,omitempty" jsonschema:"追加行尾 none/nl/cr/lf/crlf 或自定义；不传则不追加"`
}

type SendOutput struct {
	OK           bool   `json:"ok" jsonschema:"发送是否成功"`
	Session      string `json:"session" jsonschema:"会话 id"`
	SentBytes    int    `json:"sent_bytes" jsonschema:"实际写出字节数（含行尾）"`
	SentHex      string `json:"sent_hex" jsonschema:"实际写出字节的十六进制"`
	PayloadBytes int    `json:"payload_bytes" jsonschema:"调用方原始负载长度"`
	PayloadHex   string `json:"payload_hex" jsonschema:"调用方原始负载的十六进制"`
	LineEnding   string `json:"line_ending" jsonschema:"本次使用的行尾说明"`
	TxSeq        int64  `json:"tx_seq" jsonschema:"写之前的日志末序号；用 uart_log 的 since_seq=tx_seq+1 读发送之后的全部行"`
	Code         string `json:"code,omitempty" jsonschema:"错误码，成功时为空"`
	Message      string `json:"message,omitempty" jsonschema:"错误描述，成功时为空"`
	Hint         string `json:"hint,omitempty" jsonschema:"可操作的修复建议，成功时为空"`
}

// ---------- 7. uart_control（核心） ----------

type ControlInput struct {
	Session    string `json:"session" jsonschema:"会话 id，必填"`
	Line       string `json:"line,omitempty" jsonschema:"控制线 dtr / rts，默认 dtr"`
	Action     string `json:"action,omitempty" jsonschema:"动作 set / reset / pulse / get / toggle，默认 get"`
	Value      *bool  `json:"value,omitempty" jsonschema:"set 动作的目标电平"`
	DurationMS int    `json:"duration_ms,omitempty" jsonschema:"pulse 动作的保持毫秒数，默认 100"`
}

type ControlOutput struct {
	OK            bool    `json:"ok" jsonschema:"操作是否成功"`
	Session       string  `json:"session" jsonschema:"会话 id"`
	Line          string  `json:"line" jsonschema:"控制线"`
	Action        string  `json:"action" jsonschema:"动作"`
	Value         bool    `json:"value" jsonschema:"操作后的电平"`
	PreviousValue *bool   `json:"previous_value,omitempty" jsonschema:"仅 toggle：操作前电平"`
	DurationMS    int     `json:"duration_ms,omitempty" jsonschema:"仅 pulse：保持毫秒数"`
	ElapsedS      float64 `json:"elapsed_s,omitempty" jsonschema:"仅 pulse：实际耗时秒"`
	Source        string  `json:"source" jsonschema:"电平来源 hardware-readback / software-tracked"`
	Backend       string  `json:"backend" jsonschema:"后端名称"`
	Code          string  `json:"code,omitempty" jsonschema:"错误码，成功时为空"`
	Message       string  `json:"message,omitempty" jsonschema:"错误描述，成功时为空"`
	Hint          string  `json:"hint,omitempty" jsonschema:"可操作的修复建议，成功时为空"`
}

// ---------- 8. uart_log（核心，唯一查询入口） ----------

type LogInput struct {
	Session  string  `json:"session" jsonschema:"会话 id，必填"`
	SinceSeq int64   `json:"since_seq,omitempty" jsonschema:"只取序号不小于该值的行；0 表示不过滤"`
	Pattern  string  `json:"pattern,omitempty" jsonschema:"RE2 正则；只保留匹配的行"`
	Invert   bool    `json:"invert,omitempty" jsonschema:"反转 pattern 匹配结果"`
	Context  int     `json:"context,omitempty" jsonschema:"命中行前后各保留 N 行"`
	Tail     int     `json:"tail,omitempty" jsonschema:"先只取最近 N 行再过滤"`
	Limit    int     `json:"limit,omitempty" jsonschema:"最多返回行数，0 表示不限制"`
	FollowS  float64 `json:"follow_s,omitempty" jsonschema:"无匹配行时等待新行的最长秒数（长轮询）"`
	Dir      string  `json:"dir,omitempty" jsonschema:"方向过滤 rx / tx，默认 rx"`
	Mode     string  `json:"mode,omitempty" jsonschema:"输出模式 text / hex，默认 text"`
	NoEcho   bool    `json:"no_echo,omitempty" jsonschema:"排除与已发送命令行文本相同的终端回显行"`
}

type LogOutput struct {
	OK             bool       `json:"ok" jsonschema:"查询是否成功"`
	Session        string     `json:"session" jsonschema:"会话 id"`
	Lines          []LineInfo `json:"lines" jsonschema:"匹配的行"`
	LineCount      int        `json:"line_count" jsonschema:"返回行数"`
	Bytes          int        `json:"bytes" jsonschema:"拼接后的原始字节数"`
	Text           string     `json:"text" jsonschema:"拼接文本"`
	Hex            string     `json:"hex" jsonschema:"拼接十六进制"`
	FirstSeq       *int64     `json:"first_seq,omitempty" jsonschema:"首行序号"`
	LastSeq        *int64     `json:"last_seq,omitempty" jsonschema:"末行序号"`
	NextSeq        int64      `json:"next_seq" jsonschema:"当前最后一行序号，可作为下次 since_seq 的基准"`
	Candidates     int        `json:"candidates" jsonschema:"过滤前的候选行数"`
	TimedOut       bool       `json:"timed_out" jsonschema:"follow_s 到期仍无匹配行时为 true（不是错误）"`
	CaptureRaw     string     `json:"capture_raw,omitempty" jsonschema:"原始流落盘路径，可直接 tail -F"`
	CaptureJsonl   string     `json:"capture_jsonl,omitempty" jsonschema:"结构化行日志落盘路径"`
	CaptureError   string     `json:"capture_error,omitempty" jsonschema:"采集降级原因，空表示正常"`
	CaptureDropped int64      `json:"capture_dropped" jsonschema:"未落盘的事件数"`
	Code           string     `json:"code,omitempty" jsonschema:"错误码，成功时为空"`
	Message        string     `json:"message,omitempty" jsonschema:"错误描述，成功时为空"`
	Hint           string     `json:"hint,omitempty" jsonschema:"可操作的修复建议，成功时为空"`
}

// ---------- 9. uart_devices（可选扩展） ----------

type DevicesInput struct {
	Action string `json:"action,omitempty" jsonschema:"仅支持 list，默认 list"`
}

type DevicesOutput struct {
	OK           bool          `json:"ok" jsonschema:"操作是否成功"`
	Aliases      []AliasInfo   `json:"aliases" jsonschema:"配置声明的串口别名目录"`
	Count        int           `json:"count" jsonschema:"别名数量"`
	OpenSessions []OpenSession `json:"open_sessions" jsonschema:"当前活动会话摘要"`
	ConfigFile   string        `json:"config_file" jsonschema:"别名来源的配置文件路径，空表示全走内置默认"`
	Code         string        `json:"code,omitempty" jsonschema:"错误码，成功时为空"`
	Message      string        `json:"message,omitempty" jsonschema:"错误描述，成功时为空"`
	Hint         string        `json:"hint,omitempty" jsonschema:"可操作的修复建议，成功时为空"`
}

// ---------- 10. uart_at_run（可选扩展） ----------

type ATRunInput struct {
	Session         string            `json:"session" jsonschema:"会话 id，必填"`
	Preset          string            `json:"preset,omitempty" jsonschema:"预设名；与 cmd 二选一"`
	Cmd             string            `json:"cmd,omitempty" jsonschema:"直接给出的指令文本；与 preset 二选一"`
	Expect          string            `json:"expect,omitempty" jsonschema:"成功匹配正则；空则用内置 OK 结果码"`
	ErrorRe         string            `json:"error_re,omitempty" jsonschema:"错误匹配正则；空则用内置 ERROR/+CME/+CMS 规则"`
	Captures        map[string]string `json:"captures,omitempty" jsonschema:"命名捕获组名到正则的映射"`
	TimeoutMS       int               `json:"timeout_ms,omitempty" jsonschema:"单次超时毫秒，默认 1000"`
	Retries         int               `json:"retries,omitempty" jsonschema:"重试次数，默认 0"`
	RetryIntervalMS int               `json:"retry_interval_ms,omitempty" jsonschema:"重试间隔毫秒，默认 200"`
	Mode            string            `json:"mode,omitempty" jsonschema:"负载模式 text / hex，默认 text"`
	LineEnding      string            `json:"line_ending,omitempty" jsonschema:"追加行尾，默认 crlf"`
}

type ATRunOutput struct {
	OK             bool              `json:"ok" jsonschema:"调用本身是否成功（超时/重试耗尽也是 true）"`
	Matched        bool              `json:"matched" jsonschema:"是否命中成功匹配"`
	OKResult       bool              `json:"ok_result" jsonschema:"是否收到 OK 类成功结果"`
	Captures       map[string]string `json:"captures" jsonschema:"命名捕获结果"`
	ErrorCode      string            `json:"error_code" jsonschema:"+CME ERROR / +CMS ERROR 抽出的错误码"`
	ErrorText      string            `json:"error_text" jsonschema:"错误行原文"`
	Raw            string            `json:"raw" jsonschema:"原始响应"`
	DurationMS     int64             `json:"duration_ms" jsonschema:"总耗时毫秒"`
	Attempts       int               `json:"attempts" jsonschema:"实际发送次数"`
	TimedOut       bool              `json:"timed_out" jsonschema:"是否单次超时"`
	RetryExhausted bool              `json:"retry_exhausted" jsonschema:"是否重试耗尽"`
	Code           string            `json:"code,omitempty" jsonschema:"AT_TIMEOUT / AT_RETRY_EXHAUSTED / AT_ERROR_CODE，成功为空"`
	PresetName     string            `json:"preset" jsonschema:"使用的预设名"`
	Cmd            string            `json:"cmd" jsonschema:"实际发送的指令"`
	Message        string            `json:"message,omitempty" jsonschema:"错误描述"`
	Hint           string            `json:"hint,omitempty" jsonschema:"可操作的修复建议"`
}
