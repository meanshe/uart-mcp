//go:build linux

package uart

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unsafe"

	"github.com/meanshe/uart-mcp/internal/logx"
	"github.com/meanshe/uart-mcp/internal/mcperrors"
	"golang.org/x/sys/unix"
)

func platformName() string { return "linux" }

func platformCapability() (string, string) { return BackendKernelIOCTL, CapFull }

func platformNewBackend() Backend { return &linuxBackend{lines: map[string]bool{}} }

// Linux UAPI 常量，来源 include/uapi/linux/serial.h。
// x/sys/unix 已导出 TIOCGRS485 / TIOCSRS485，这里只补标志位。
const (
	serRS485Enabled      = 0x01 // SER_RS485_ENABLED
	serRS485RTSOnSend    = 0x02 // SER_RS485_RTS_ON_SEND
	serRS485RTSAfterSend = 0x04 // SER_RS485_RTS_AFTER_SEND
)

// serialRS485 对应 struct serial_rs485；延时字段单位是毫秒。
type serialRS485 struct {
	flags              uint32
	delayRTSBeforeSend uint32
	delayRTSAfterSend  uint32
	delayRTSDuringSend uint32
	rxDuringTX         uint32
	closingDelay       uint32
	addrRecv           uint8
	addrDest           uint8
	padding            [2]uint8
	padding1           [4]uint32
}

var baudLinux = map[int]uint32{
	1200: unix.B1200, 2400: unix.B2400, 4800: unix.B4800, 9600: unix.B9600,
	19200: unix.B19200, 38400: unix.B38400, 57600: unix.B57600,
	115200: unix.B115200, 230400: unix.B230400, 460800: unix.B460800,
	921600: unix.B921600, 1500000: unix.B1500000,
}

type linuxBackend struct {
	mu       sync.Mutex
	fd       int
	port     string
	settings Settings
	rs485    RS485State
	lines    map[string]bool
	rs485On  bool // 内核 RS485 是否已启用，用于回滚
}

func (b *linuxBackend) Name() string { return "native-linux" }

func (b *linuxBackend) Open(port string, s Settings) error {
	fd, err := unix.Open(port, unix.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		return mcperrors.New(mcperrors.CodePortBusy,
			fmt.Sprintf("打开串口失败：%s", port),
			"检查端口名、权限（dialout 组）以及是否被其它进程占用").WithDetail(err.Error())
	}
	b.fd, b.port, b.settings = fd, port, s
	if err := b.applyTermios(s); err != nil {
		_ = unix.Close(fd)
		b.fd = -1
		return err
	}
	b.rs485 = RS485State{
		Mode: s.Mode, Backend: BackendNone, Capability: CapFull,
		RTSActiveHigh: true, AutoDirection: true,
	}
	return nil
}

func (b *linuxBackend) applyTermios(s Settings) error {
	t, err := unix.IoctlGetTermios(b.fd, unix.TCGETS)
	if err != nil {
		return mcperrors.New(mcperrors.CodeInvalidArg, "读取串口参数失败", "确认设备是 tty 而非普通文件").WithDetail(err.Error())
	}
	// raw 模式：关闭规范输入、回显、输出转换与软件流控。
	t.Iflag = 0
	t.Oflag = 0
	t.Lflag = 0
	t.Cflag &^= unix.CSIZE | unix.PARENB | unix.PARODD | unix.CSTOPB | unix.CRTSCTS
	t.Cflag |= unix.CREAD | unix.CLOCAL

	switch s.Bytesize {
	case 5:
		t.Cflag |= unix.CS5
	case 6:
		t.Cflag |= unix.CS6
	case 7:
		t.Cflag |= unix.CS7
	default:
		t.Cflag |= unix.CS8
	}
	switch s.Parity {
	case "E":
		t.Cflag |= unix.PARENB
	case "O":
		t.Cflag |= unix.PARENB | unix.PARODD
	case "M", "S":
		t.Cflag |= unix.PARENB | unix.CMSPAR
	}
	switch s.Stopbits {
	case 2:
		t.Cflag |= unix.CSTOPB
	case 1.5:
		return mcperrors.New(mcperrors.CodeInvalidArg,
			"Linux termios 不支持 1.5 停止位", "改用 1 或 2；1.5 停止位仅在 Windows DCB 下可用")
	}
	switch s.FlowControl {
	case "none":
		// 已在上面清掉 IXON/IXOFF/CRTSCTS
	case "xonxoff":
		t.Iflag |= unix.IXON | unix.IXOFF
	case "rtscts":
		t.Cflag |= unix.CRTSCTS
	case "dsrdtr":
		return mcperrors.New(mcperrors.CodeInvalidArg,
			"Linux termios 不支持 dsrdtr 流控", "改用 none / xonxoff / rtscts")
	}
	baud, ok := baudLinux[s.Baudrate]
	if !ok {
		return mcperrors.New(mcperrors.CodeInvalidArg,
			fmt.Sprintf("不支持的波特率 %d", s.Baudrate), "使用标准速率表")
	}
	// VMIN=0 + VTIME=1：无数据时 read 最多阻塞 100ms 后返回 0 字节。
	t.Cc[unix.VMIN] = 0
	t.Cc[unix.VTIME] = 1
	t.Ispeed, t.Ospeed = baud, baud
	if err := unix.IoctlSetTermios(b.fd, unix.TCSETS, t); err != nil {
		return mcperrors.New(mcperrors.CodeInvalidArg, "设置串口参数失败", "检查参数是否被设备支持").WithDetail(err.Error())
	}
	return nil
}

func (b *linuxBackend) SetSettings(s Settings) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := s.Normalize(); err != nil {
		return mcperrors.New(mcperrors.CodeInvalidArg, "串口参数非法", err.Error())
	}
	if err := b.applyTermios(s); err != nil {
		return err
	}
	b.settings = s
	logx.Info("uart_settings_changed", "port", b.port, "baud", s.Baudrate,
		"bytesize", s.Bytesize, "parity", s.Parity, "mode", string(s.Mode))
	return nil
}

func (b *linuxBackend) GetSettings() Settings {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.settings
}

func (b *linuxBackend) Read(p []byte) (int, error) {
	n, err := unix.Read(b.fd, p)
	if err == unix.EINTR || err == unix.EAGAIN {
		return n, nil
	}
	if err != nil {
		return n, err
	}
	return n, nil
}

func (b *linuxBackend) Write(p []byte) (int, error) {
	// Linux 下 RS485 方向由内核根据 TIOCSRS485 配置自动翻转，无需用户态干预。
	n, err := unix.Write(b.fd, p)
	if err != nil {
		return n, mcperrors.New(mcperrors.CodeTransportLost, "串口写入失败", "检查设备是否仍在线").WithDetail(err.Error())
	}
	return n, nil
}

func (b *linuxBackend) SetLine(line string, value bool) (string, error) {
	bit := unix.TIOCM_RTS
	if line == "dtr" {
		bit = unix.TIOCM_DTR
	}
	req := uint(unix.TIOCMBIC)
	if value {
		req = uint(unix.TIOCMBIS)
	}
	if err := unix.IoctlSetInt(b.fd, req, int(bit)); err != nil {
		return "", mcperrors.New(mcperrors.CodeInvalidArg,
			fmt.Sprintf("设置 %s 失败", line), "检查设备是否支持该控制线").WithDetail(err.Error())
	}
	b.mu.Lock()
	b.lines[line] = value
	b.mu.Unlock()
	return "hardware-readback", nil
}

func (b *linuxBackend) GetLine(line string) (bool, string, error) {
	v, err := unix.IoctlGetInt(b.fd, uint(unix.TIOCMGET))
	if err != nil {
		b.mu.Lock()
		v := b.lines[line]
		b.mu.Unlock()
		return v, "software-tracked", nil
	}
	bit := unix.TIOCM_RTS
	if line == "dtr" {
		bit = unix.TIOCM_DTR
	}
	return v&int(bit) != 0, "hardware-readback", nil
}

// ApplyRS485 通过 TIOCSRS485 让内核在 write 前后自动控制 RTS/DE。
func (b *linuxBackend) ApplyRS485(cfg RS485Config) (RS485State, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var rs serialRS485
	if cfg.Enabled && cfg.AutoDirection {
		rs.flags = serRS485Enabled
		if cfg.RTSActiveHigh {
			rs.flags |= serRS485RTSOnSend
		} else {
			rs.flags |= serRS485RTSAfterSend
		}
		rs.delayRTSBeforeSend = uint32(cfg.DelayBeforeMS)
		rs.delayRTSAfterSend = uint32(cfg.DelayAfterMS)
	}
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(b.fd),
		uintptr(unix.TIOCSRS485), uintptr(unsafe.Pointer(&rs)))
	if errno != 0 {
		logx.Error("rs485_ioctl_failed", "port", b.port, "detail", errno.Error())
		return b.rs485, mcperrors.New(mcperrors.CodeRS485DirectionFailed,
			"TIOCSRS485 ioctl 失败",
			"按 spec §9.3 回滚到 RS232；确认内核/驱动支持 RS485（CONFIG_SERIAL_8250_RS485）").
			WithDetail(errno.Error())
	}
	b.rs485On = cfg.Enabled && cfg.AutoDirection
	b.settings.Mode = ModeRS485
	b.rs485 = RS485State{
		Mode: ModeRS485, AutoDirection: cfg.AutoDirection,
		Backend: BackendKernelIOCTL, Capability: CapFull,
		RTSActiveHigh: cfg.RTSActiveHigh,
		DelayBeforeMS: cfg.DelayBeforeMS, DelayAfterMS: cfg.DelayAfterMS,
	}
	if !cfg.Enabled {
		b.settings.Mode = ModeRS232
		b.rs485.Mode = ModeRS232
		b.rs485.Backend = BackendNone
	}
	return b.rs485, nil
}

func (b *linuxBackend) RS485State() RS485State {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.rs485
}

// RollbackRS485 高危操作回滚：关闭内核 RS485 并复位 RTS。
func (b *linuxBackend) RollbackRS485() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.fd < 0 {
		return nil
	}
	var firstErr error
	if b.rs485On {
		var rs serialRS485 // flags=0 → 关闭内核 RS485
		_, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(b.fd),
			uintptr(unix.TIOCSRS485), uintptr(unsafe.Pointer(&rs)))
		if errno != 0 {
			firstErr = errno
			logx.Error("rs485_rollback", "event", "ioctl_failed", "port", b.port, "detail", errno.Error())
		} else {
			logx.Info("rs485_rollback", "event", "disabled", "port", b.port)
		}
		b.rs485On = false
	}
	if err := unix.IoctlSetInt(b.fd, uint(unix.TIOCMBIC), int(unix.TIOCM_RTS)); err != nil && firstErr == nil {
		firstErr = err
	}
	b.rs485 = RS485State{Mode: ModeRS232, Capability: CapFull, Backend: BackendNone, AutoDirection: true}
	b.settings.Mode = ModeRS232
	return firstErr
}

func (b *linuxBackend) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.fd < 0 {
		return nil
	}
	err := unix.Close(b.fd)
	b.fd = -1
	return err
}

// ---------- 端口枚举 ----------

var serialPrefixes = []string{
	"ttyS", "ttyUSB", "ttyACM", "ttyAMA", "ttySAC", "ttyO", "ttyGS", "ttyMFD", "ttyXRUSB", "ttyGS",
}

func platformListPorts() ([]PortInfo, error) {
	entries, err := os.ReadDir("/dev")
	if err != nil {
		return nil, fmt.Errorf("读取 /dev 失败: %w", err)
	}
	out := make([]PortInfo, 0, 8)
	for _, e := range entries {
		name := e.Name()
		if !hasSerialPrefix(name) {
			continue
		}
		dev := filepath.Join("/dev", name)
		busy := false
		fd, openErr := unix.Open(dev, unix.O_RDWR|unix.O_NOCTTY|unix.O_NONBLOCK, 0)
		if openErr != nil {
			busy = true
		} else {
			_ = unix.Close(fd)
		}
		info := PortInfo{
			Device: dev, Description: "串口设备", HWID: name,
			Busy: busy, Source: "sysfs",
		}
		// best-effort：从 sysfs 补 USB VID/PID 与描述。
		base := filepath.Join("/sys/class/tty", name, "device")
		for _, rel := range []string{"../../idVendor", "../../../idVendor", "../..//idVendor"} {
			if v := readSysfs(filepath.Join(base, rel)); v != "" {
				info.VID = strings.ToLower(strings.TrimPrefix(v, "0x"))
				break
			}
		}
		for _, rel := range []string{"../../idProduct", "../../../idProduct"} {
			if v := readSysfs(filepath.Join(base, rel)); v != "" {
				info.PID = strings.ToLower(strings.TrimPrefix(v, "0x"))
				break
			}
		}
		if v := readSysfs(filepath.Join(base, "../../manufacturer")); v != "" {
			info.Manufacturer = v
		}
		if v := readSysfs(filepath.Join(base, "../../product")); v != "" {
			info.Product = v
		}
		out = append(out, info)
	}
	return out, nil
}

func hasSerialPrefix(name string) bool {
	for _, p := range serialPrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

func readSysfs(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}
