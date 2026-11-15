//go:build windows

package uart

import (
	"fmt"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/meanshe/uart-mcp/internal/logx"
	"github.com/meanshe/uart-mcp/internal/mcperrors"
	"golang.org/x/sys/windows/registry"
)

func platformName() string { return "windows" }

// Windows 无标准 TIOCSRS485 等价接口，只能用户态翻转 RTS，故能力为 degraded。
func platformCapability() (string, string) { return BackendRTSSoftware, CapDegraded }

func platformNewBackend() Backend { return &winBackend{lines: map[string]bool{}} }

var (
	kernel32            = syscall.NewLazyDLL("kernel32.dll")
	procCreateFileW     = kernel32.NewProc("CreateFileW")
	procCloseHandle     = kernel32.NewProc("CloseHandle")
	procSetCommState    = kernel32.NewProc("SetCommState")
	procGetCommState    = kernel32.NewProc("GetCommState")
	procSetCommTimeouts = kernel32.NewProc("SetCommTimeouts")
	procSetupComm       = kernel32.NewProc("SetupComm")
	procPurgeComm       = kernel32.NewProc("PurgeComm")
	procReadFile        = kernel32.NewProc("ReadFile")
	procWriteFile       = kernel32.NewProc("WriteFile")
	procEscapeComm      = kernel32.NewProc("EscapeCommFunction")
)

const (
	genericRead  = 0x80000000
	genericWrite = 0x40000000
	openExisting = 3

	purgeTXAbort = 0x0001
	purgeRXAbort = 0x0002
	purgeTXClear = 0x0004
	purgeRXClear = 0x0008

	escapeSetDTR = 5
	escapeClrDTR = 6
	escapeSetRTS = 3
	escapeClrRTS = 4

	maxDword = 0xFFFFFFFF
)

// dcb 对应 Win32 DCB 结构（28 字节）。位域合并进 flags 一个 DWORD。
type dcb struct {
	DCBlength  uint32
	BaudRate   uint32
	flags      uint32
	wReserved  uint16
	XonLim     uint16
	XoffLim    uint16
	ByteSize   uint8
	Parity     uint8
	StopBits   uint8
	XonChar    byte
	XoffChar   byte
	ErrorChar  byte
	EofChar    byte
	EvtChar    byte
	wReserved1 uint16
}

// DCB 位域（低→高按 DCB 声明顺序）。
const (
	dcbFBinary       = 1 << 0
	dcbFParity       = 1 << 1
	dcbFOutxCtsFlow  = 1 << 2
	dcbFOutxDsrFlow  = 1 << 3
	dcbFDtrEnable    = 1 << 4 // fDtrControl = 1
	dcbFOutX         = 1 << 8
	dcbFInX          = 1 << 9
	dcbFRtsHandShake = 2 << 12 // fRtsControl = 2 (handshake)
)

type commTimeouts struct {
	ReadIntervalTimeout         uint32
	ReadTotalTimeoutMultiplier  uint32
	ReadTotalTimeoutConstant    uint32
	WriteTotalTimeoutMultiplier uint32
	WriteTotalTimeoutConstant   uint32
}

func callErr(e error) error {
	if e == nil {
		return nil
	}
	if errno, ok := e.(syscall.Errno); ok && errno == 0 {
		return nil
	}
	return e
}

func openComPort(port string) (syscall.Handle, error) {
	path := `\\.\` + port
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	h, _, e := procCreateFileW.Call(
		uintptr(unsafe.Pointer(p)),
		uintptr(genericRead|genericWrite),
		0, 0, uintptr(openExisting), 0, 0)
	if h == 0 || h == ^uintptr(0) {
		return 0, mcperrors.New(mcperrors.CodePortBusy,
			fmt.Sprintf("打开串口失败：%s", port),
			"检查端口名（COM3）、是否被其它程序占用、驱动是否安装").WithDetail(fmt.Sprint(callErr(e)))
	}
	return syscall.Handle(h), nil
}

type winBackend struct {
	mu       sync.Mutex
	h        syscall.Handle
	port     string
	settings Settings
	rs485    RS485State
	rs485Cfg RS485Config
	lines    map[string]bool
}

func (b *winBackend) Name() string { return "native-windows" }

func (b *winBackend) Open(port string, s Settings) error {
	h, err := openComPort(port)
	if err != nil {
		return err
	}
	b.h, b.port, b.settings = h, port, s
	if r, _, e := procSetupComm.Call(uintptr(h), 8192, 8192); r == 0 {
		_ = syscall.CloseHandle(h)
		return mcperrors.New(mcperrors.CodeInvalidArg, "SetupComm 失败", "检查串口驱动").WithDetail(fmt.Sprint(callErr(e)))
	}
	if r, _, e := procPurgeComm.Call(uintptr(h),
		uintptr(purgeTXAbort|purgeRXAbort|purgeTXClear|purgeRXClear)); r == 0 {
		logx.Warn("purge_comm_failed", "port", port, "detail", fmt.Sprint(callErr(e)))
	}
	if err := b.applyDCB(s); err != nil {
		_ = syscall.CloseHandle(h)
		return err
	}
	ct := commTimeouts{
		ReadIntervalTimeout:       maxDword,
		ReadTotalTimeoutConstant:  100, // 无数据时 100ms 返回 0 字节
		WriteTotalTimeoutConstant: 1000,
	}
	if r, _, e := procSetCommTimeouts.Call(uintptr(h), uintptr(unsafe.Pointer(&ct))); r == 0 {
		_ = syscall.CloseHandle(h)
		return mcperrors.New(mcperrors.CodeInvalidArg, "SetCommTimeouts 失败", "检查串口驱动").WithDetail(fmt.Sprint(callErr(e)))
	}
	b.rs485 = RS485State{
		Mode: s.Mode, Backend: BackendNone, Capability: CapDegraded,
		RTSActiveHigh: true, AutoDirection: true,
	}
	return nil
}

func (b *winBackend) applyDCB(s Settings) error {
	var d dcb
	d.DCBlength = uint32(unsafe.Sizeof(d))
	if r, _, e := procGetCommState.Call(uintptr(b.h), uintptr(unsafe.Pointer(&d))); r == 0 {
		return mcperrors.New(mcperrors.CodeInvalidArg, "GetCommState 失败", "检查串口驱动").WithDetail(fmt.Sprint(callErr(e)))
	}
	d.BaudRate = uint32(s.Baudrate)
	d.ByteSize = uint8(s.Bytesize)
	d.flags = dcbFBinary | dcbFDtrEnable
	switch s.Parity {
	case "N":
		d.Parity = 0 // NOPARITY
	case "O":
		d.Parity, d.flags = 1, d.flags|dcbFParity // ODDPARITY
	case "E":
		d.Parity, d.flags = 2, d.flags|dcbFParity // EVENPARITY
	case "M":
		d.Parity, d.flags = 3, d.flags|dcbFParity // MARKPARITY
	case "S":
		d.Parity, d.flags = 4, d.flags|dcbFParity // SPACEPARITY
	}
	switch s.Stopbits {
	case 1:
		d.StopBits = 0 // ONESTOPBIT
	case 1.5:
		d.StopBits = 1 // ONE5STOPBITS
	case 2:
		d.StopBits = 2 // TWOSTOPBITS
	}
	switch s.FlowControl {
	case "xonxoff":
		d.flags |= dcbFOutX | dcbFInX
	case "rtscts":
		d.flags |= dcbFOutxCtsFlow | dcbFRtsHandShake
	case "dsrdtr":
		d.flags |= dcbFOutxDsrFlow
	}
	if r, _, e := procSetCommState.Call(uintptr(b.h), uintptr(unsafe.Pointer(&d))); r == 0 {
		return mcperrors.New(mcperrors.CodeInvalidArg, "SetCommState 失败", "检查参数是否被驱动支持").WithDetail(fmt.Sprint(callErr(e)))
	}
	// CH340 / CP210x 等 USB-UART 驱动可能把请求速率近似成别的值。
	// 回读 DCB 确认实际生效值，避免"打开成功"却静默跑在错误波特率上（spec §9.5 不静默假装成功）。
	var actual dcb
	actual.DCBlength = uint32(unsafe.Sizeof(actual))
	if r, _, _ := procGetCommState.Call(uintptr(b.h), uintptr(unsafe.Pointer(&actual))); r != 0 &&
		int(actual.BaudRate) != s.Baudrate {
		logx.Warn("baudrate_mismatch", "port", b.port,
			"requested", s.Baudrate, "actual", actual.BaudRate,
			"note", "驱动回读值与请求值不一致，实际速率以驱动回读为准")
	}
	return nil
}

func (b *winBackend) SetSettings(s Settings) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := s.Normalize(); err != nil {
		return mcperrors.New(mcperrors.CodeInvalidArg, "串口参数非法", err.Error())
	}
	if err := b.applyDCB(s); err != nil {
		return err
	}
	b.settings = s
	logx.Info("uart_settings_changed", "port", b.port, "baud", s.Baudrate, "mode", string(s.Mode))
	return nil
}

func (b *winBackend) GetSettings() Settings {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.settings
}

func (b *winBackend) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	var n uint32
	r, _, e := procReadFile.Call(uintptr(b.h), uintptr(unsafe.Pointer(&p[0])),
		uintptr(len(p)), uintptr(unsafe.Pointer(&n)), 0)
	if r == 0 {
		return 0, fmt.Errorf("ReadFile: %v", callErr(e))
	}
	return int(n), nil
}

// setLineRaw 不加锁，供持锁路径（Write 的 RS485 翻转）复用。
func (b *winBackend) setLineRaw(line string, value bool) error {
	var fn uintptr
	switch line {
	case "dtr":
		if value {
			fn = escapeSetDTR
		} else {
			fn = escapeClrDTR
		}
	case "rts":
		if value {
			fn = escapeSetRTS
		} else {
			fn = escapeClrRTS
		}
	default:
		return fmt.Errorf("未知控制线 %q", line)
	}
	r, _, e := procEscapeComm.Call(uintptr(b.h), fn)
	if r == 0 {
		return fmt.Errorf("EscapeCommFunction(%s): %v", line, callErr(e))
	}
	b.lines[line] = value
	return nil
}

func (b *winBackend) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	cfg := b.rs485Cfg
	if cfg.Enabled && cfg.AutoDirection {
		// Windows 降级路径：用户态在 write 前置 RTS/DE，写完恢复。
		if err := b.setLineRaw("rts", cfg.RTSActiveHigh); err != nil {
			return 0, mcperrors.New(mcperrors.CodeRS485DirectionFailed,
				"RS485 方向切换失败", "按 spec §9.3 回滚到 RS232").WithDetail(err.Error())
		}
		if cfg.DelayBeforeMS > 0 {
			time.Sleep(time.Duration(cfg.DelayBeforeMS) * time.Millisecond)
		}
	}
	total := 0
	for total < len(p) {
		var n uint32
		chunk := p[total:]
		r, _, e := procWriteFile.Call(uintptr(b.h), uintptr(unsafe.Pointer(&chunk[0])),
			uintptr(len(chunk)), uintptr(unsafe.Pointer(&n)), 0)
		if r == 0 {
			return total, mcperrors.New(mcperrors.CodeTransportLost, "串口写入失败", "检查设备是否仍在线").WithDetail(fmt.Sprint(callErr(e)))
		}
		if n == 0 {
			break
		}
		total += int(n)
	}
	if cfg.Enabled && cfg.AutoDirection {
		if cfg.DelayAfterMS > 0 {
			time.Sleep(time.Duration(cfg.DelayAfterMS) * time.Millisecond)
		}
		if err := b.setLineRaw("rts", !cfg.RTSActiveHigh); err != nil {
			logx.Error("rs485_rts_restore_failed", "port", b.port, "detail", err.Error())
		}
	}
	return total, nil
}

func (b *winBackend) SetLine(line string, value bool) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.setLineRaw(line, value); err != nil {
		return "", mcperrors.New(mcperrors.CodeInvalidArg,
			fmt.Sprintf("设置 %s 失败", line), "检查设备是否支持该控制线").WithDetail(err.Error())
	}
	return "software-tracked", nil
}

func (b *winBackend) GetLine(line string) (bool, string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.lines[line], "software-tracked", nil
}

// ApplyRS485 在 Windows 上启用用户态 RTS 翻转降级路径。
func (b *winBackend) ApplyRS485(cfg RS485Config) (RS485State, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	// 切到 RS485 前先复位 RTS，避免残留发送态。
	if err := b.setLineRaw("rts", !cfg.RTSActiveHigh); err != nil {
		logx.Warn("rs485_rts_reset_failed", "port", b.port, "detail", err.Error())
	}
	b.rs485Cfg = cfg
	b.rs485 = RS485State{
		Mode: ModeRS485, AutoDirection: cfg.AutoDirection,
		Backend: BackendRTSSoftware, Capability: CapDegraded,
		RTSActiveHigh: cfg.RTSActiveHigh,
		DelayBeforeMS: cfg.DelayBeforeMS, DelayAfterMS: cfg.DelayAfterMS,
	}
	if !cfg.Enabled {
		b.rs485.Mode = ModeRS232
		b.rs485.Backend = BackendNone
		b.settings.Mode = ModeRS232
	} else {
		b.settings.Mode = ModeRS485
	}
	logx.Warn("rs485_degraded", "port", b.port,
		"note", "Windows 无内核 RS485 ioctl，方向翻转为用户态 RTS，受调度抖动影响不保证微秒级精度")
	return b.rs485, nil
}

func (b *winBackend) RS485State() RS485State {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.rs485
}

// RollbackRS485 回滚：停止软件翻转、恢复 RTS 默认态、切回 RS232。
func (b *winBackend) RollbackRS485() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.h == 0 {
		return nil
	}
	b.rs485Cfg = RS485Config{}
	if err := b.setLineRaw("rts", false); err != nil {
		logx.Error("rs485_rollback", "event", "rts_reset_failed", "port", b.port, "detail", err.Error())
		return err
	}
	b.rs485 = RS485State{Mode: ModeRS232, Capability: CapDegraded, Backend: BackendNone, AutoDirection: true}
	b.settings.Mode = ModeRS232
	logx.Info("rs485_rollback", "event", "restored_rs232", "port", b.port)
	return nil
}

func (b *winBackend) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.h == 0 {
		return nil
	}
	r, _, e := procCloseHandle.Call(uintptr(b.h))
	b.h = 0
	if r == 0 {
		return fmt.Errorf("CloseHandle: %v", callErr(e))
	}
	return nil
}

// ---------- 端口枚举 ----------

func platformListPorts() ([]PortInfo, error) {
	vidpid := map[string][2]string{}
	// best-effort：从 USB Enum 里补 VID/PID，失败不影响基础枚举。
	if root, err := registry.OpenKey(registry.LOCAL_MACHINE,
		`SYSTEM\CurrentControlSet\Enum\USB`, registry.QUERY_VALUE); err == nil {
		if vendors, err := root.ReadValueNames(-1); err == nil {
			_ = vendors
		}
		if keys, err := readSubKeys(root); err == nil {
			for _, vk := range keys {
				vid, pid := parseVIDPID(vk)
				if vid == "" {
					continue
				}
				if sub, err := registry.OpenKey(root, vk, registry.QUERY_VALUE); err == nil {
					if instances, err := readSubKeys(sub); err == nil {
						for _, inst := range instances {
							if dp, err := registry.OpenKey(sub, inst+`\Device Parameters`, registry.QUERY_VALUE); err == nil {
								if name, _, err := dp.GetStringValue("PortName"); err == nil {
									vidpid[strings.ToUpper(name)] = [2]string{vid, pid}
								}
								_ = dp.Close()
							}
						}
					}
					_ = sub.Close()
				}
			}
		}
		_ = root.Close()
	}

	k, err := registry.OpenKey(registry.LOCAL_MACHINE,
		`HARDWARE\DEVICEMAP\SERIALCOMM`, registry.QUERY_VALUE)
	if err != nil {
		return nil, fmt.Errorf("读取串口注册表失败: %w", err)
	}
	defer k.Close()
	names, err := k.ReadValueNames(-1)
	if err != nil {
		return nil, fmt.Errorf("读取串口值名失败: %w", err)
	}
	out := make([]PortInfo, 0, len(names))
	for _, n := range names {
		dev, _, err := k.GetStringValue(n)
		if err != nil || dev == "" {
			continue
		}
		busy := false
		h, openErr := openComPort(dev)
		if openErr != nil {
			busy = true
		} else {
			_ = syscall.CloseHandle(h)
		}
		info := PortInfo{
			Device: dev, Description: n, HWID: n, Busy: busy, Source: "registry",
		}
		if vp, ok := vidpid[strings.ToUpper(dev)]; ok {
			info.VID, info.PID = vp[0], vp[1]
		}
		out = append(out, info)
	}
	return out, nil
}

func readSubKeys(k registry.Key) ([]string, error) { return k.ReadSubKeyNames(-1) }

func parseVIDPID(key string) (string, string) {
	// 键形如 VID_0403&PID_6001
	parts := strings.Split(key, "&")
	var vid, pid string
	for _, p := range parts {
		if strings.HasPrefix(strings.ToUpper(p), "VID_") {
			vid = strings.ToLower(p[4:])
		}
		if strings.HasPrefix(strings.ToUpper(p), "PID_") {
			pid = strings.ToLower(p[4:])
		}
	}
	return vid, pid
}
