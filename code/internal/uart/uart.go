// Package uart 提供跨平台串口能力：端口枚举、参数配置、读写缓冲、
// 帧提取与会话管理，以及 RS232 / RS485 双模式的方向控制。
//
// 平台相关实现位于 platform_linux.go / platform_windows.go，
// 通过 build tag 隔离，CGO_ENABLED=0 下即可静态编译。
package uart

import (
	"fmt"
	"strings"
)

// Mode 是电气模式。
type Mode string

const (
	ModeRS232 Mode = "rs232"
	ModeRS485 Mode = "rs485"
)

// RS485 方向控制能力三态。
const (
	CapFull        = "full"        // 内核 TIOCSRS485 ioctl
	CapDegraded    = "degraded"    // 用户态 RTS 软件翻转
	CapUnsupported = "unsupported" // 后端不支持
)

// RS485 方向控制实现名。
const (
	BackendKernelIOCTL = "kernel-ioctl"
	BackendRTSSoftware = "rts-software"
	BackendNone        = "none"
)

// Settings 是串口参数。零值字段由 Normalize 填默认值。
type Settings struct {
	Baudrate    int
	Bytesize    int
	Parity      string
	Stopbits    float64
	FlowControl string
	TimeoutS    float64
	Mode        Mode
}

// DefaultSettings 返回 8N1 / 115200 / 无流控 / rs232 的默认参数。
func DefaultSettings() Settings {
	return Settings{
		Baudrate: 115200, Bytesize: 8, Parity: "N", Stopbits: 1,
		FlowControl: "none", TimeoutS: 1, Mode: ModeRS232,
	}
}

// StandardBauds 是支持的标准波特率表。
// 1500000 是 Linux termios 的标准 B1500000 常量（ARM SoC 调试串口常用速率），
// Windows 侧则直接把数值写进 DCB.BaudRate，由驱动决定是否接受。
// 表外的非标准速率仍需 BOTHER / TCSETS2 适配，本期明确不做（见 spec §1.2）。
var StandardBauds = []int{
	1200, 2400, 4800, 9600, 19200, 38400, 57600,
	115200, 230400, 460800, 921600, 1500000,
}

// Normalize 填充默认值并校验枚举取值；非法值显式报错，不静默修正。
func (s *Settings) Normalize() error {
	if s.Baudrate == 0 {
		s.Baudrate = 115200
	}
	if s.Bytesize == 0 {
		s.Bytesize = 8
	}
	if s.Parity == "" {
		s.Parity = "N"
	}
	if s.Stopbits == 0 {
		s.Stopbits = 1
	}
	if s.FlowControl == "" {
		s.FlowControl = "none"
	}
	if s.TimeoutS == 0 {
		s.TimeoutS = 1
	}
	if s.Mode == "" {
		s.Mode = ModeRS232
	}

	if !isStandardBaud(s.Baudrate) {
		return fmt.Errorf("不支持的波特率 %d；支持的标准速率：%v（若驱动不接受高波特率会在 SetCommState / TCSETS 阶段报错）",
			s.Baudrate, StandardBauds)
	}
	if s.Bytesize < 5 || s.Bytesize > 8 {
		return fmt.Errorf("bytesize=%d 非法，只能是 5/6/7/8", s.Bytesize)
	}
	s.Parity = strings.ToUpper(strings.TrimSpace(s.Parity))
	if !strings.Contains("NEOMS", s.Parity) || len(s.Parity) != 1 {
		return fmt.Errorf("parity=%q 非法，只能是 N/E/O/M/S", s.Parity)
	}
	if s.Stopbits != 1 && s.Stopbits != 1.5 && s.Stopbits != 2 {
		return fmt.Errorf("stopbits=%v 非法，只能是 1 / 1.5 / 2", s.Stopbits)
	}
	s.FlowControl = strings.ToLower(strings.TrimSpace(s.FlowControl))
	switch s.FlowControl {
	case "none", "xonxoff", "rtscts", "dsrdtr":
	default:
		return fmt.Errorf("flow_control=%q 非法，只能是 none/xonxoff/rtscts/dsrdtr", s.FlowControl)
	}
	s.Mode = Mode(strings.ToLower(string(s.Mode)))
	if s.Mode != ModeRS232 && s.Mode != ModeRS485 {
		return fmt.Errorf("mode=%q 非法，只能是 rs232 / rs485", s.Mode)
	}
	if s.TimeoutS < 0 {
		return fmt.Errorf("timeout_s=%v 非法，必须 >= 0", s.TimeoutS)
	}
	return nil
}

func isStandardBaud(b int) bool {
	for _, v := range StandardBauds {
		if v == b {
			return true
		}
	}
	return false
}

// PortInfo 是一个枚举到的串口设备。
type PortInfo struct {
	Device       string
	Description  string
	HWID         string
	VID          string
	PID          string
	SerialNumber string
	Manufacturer string
	Product      string
	Location     string
	Busy         bool
	Source       string
}

// RS485Config 是半双工方向自动控制参数。
// 延时单位是毫秒，与 Linux struct serial_rs485 一致（见 spec §9.2）。
type RS485Config struct {
	Enabled       bool
	AutoDirection bool
	RTSActiveHigh bool
	DelayBeforeMS int
	DelayAfterMS  int
}

// RS485State 是方向控制的当前状态快照。
type RS485State struct {
	Mode          Mode
	AutoDirection bool
	Backend       string
	Capability    string
	RTSActiveHigh bool
	DelayBeforeMS int
	DelayAfterMS  int
}

// Backend 是平台串口后端必须实现的接口。
type Backend interface {
	Name() string
	Open(port string, s Settings) error
	Close() error
	Read(p []byte) (int, error)
	Write(p []byte) (int, error)
	SetSettings(s Settings) error
	GetSettings() Settings
	SetLine(line string, value bool) (string, error) // 返回电平来源
	GetLine(line string) (bool, string, error)
	// ApplyRS485 下发方向控制配置；不支持时返回 *mcperrors.Error（RS485_UNSUPPORTED）。
	ApplyRS485(cfg RS485Config) (RS485State, error)
	RS485State() RS485State
	// RollbackRS485 关闭方向自动控制并恢复 RTS 默认态，供高危操作回滚。
	RollbackRS485() error
}

// Capability 返回当前平台的 RS485 能力说明（供 uart_ports 的 backend 字段）。
func Capability() (backend string, capability string) {
	return platformCapability()
}

// ListPorts 枚举本机串口设备。
func ListPorts() ([]PortInfo, error) { return platformListPorts() }

// NewBackend 创建当前平台的串口后端。
func NewBackend() Backend { return platformNewBackend() }

// PlatformName 返回运行平台标识（供 environment 字段）。
func PlatformName() string { return platformName() }
