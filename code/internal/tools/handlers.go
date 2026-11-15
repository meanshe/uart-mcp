package tools

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/meanshe/uart-mcp/internal/contracts"
	"github.com/meanshe/uart-mcp/internal/logx"
	"github.com/meanshe/uart-mcp/internal/mcperrors"
	"github.com/meanshe/uart-mcp/internal/uart"
)

// ---------------- 1. uart_ports ----------------

func PortsHandler(_ context.Context, rt *Runtime, in contracts.PortsInput) (contracts.PortsOutput, error) {
	out := contracts.PortsOutput{OK: true, Ports: []contracts.PortInfo{}}
	ports, err := uart.ListPorts()
	if err != nil {
		return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint,
			mcperrors.New(mcperrors.CodeInternal, "枚举串口失败", "检查系统串口设备权限").WithDetail(err.Error()))
	}
	if !in.IncludeBusy {
		kept := ports[:0]
		for _, p := range ports {
			if !p.Busy {
				kept = append(kept, p)
			}
		}
		ports = kept
	}
	for _, p := range ports {
		out.Ports = append(out.Ports, contracts.PortInfo{
			Device: p.Device, Description: p.Description, HWID: p.HWID,
			VID: p.VID, PID: p.PID, SerialNumber: p.SerialNumber,
			Manufacturer: p.Manufacturer, Product: p.Product, Location: p.Location,
			Busy: p.Busy, Source: p.Source,
		})
	}
	out.Count = len(out.Ports)
	out.Environment = contracts.EnvInfo{
		OSName: runtime.GOOS, Platform: runtime.GOOS + "/" + runtime.GOARCH,
		NativeBackend: true,
	}
	_, capability := uart.Capability()
	out.Backend = contracts.BackendInfo{
		Name:      "native-" + uart.PlatformName(),
		RS485Mode: rt.Cfg.Mode, RS485Capability: capability,
	}
	return out, nil
}

// ---------------- 2. uart_open ----------------

func OpenHandler(_ context.Context, rt *Runtime, in contracts.OpenInput) (contracts.OpenOutput, error) {
	out := contracts.OpenOutput{OK: true}
	if strings.TrimSpace(in.Port) == "" {
		return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint,
			mcperrors.New(mcperrors.CodeInvalidArg, "缺少参数 port", "给物理端口名或已登记的别名"))
	}
	target, source := in.Port, "direct"
	s := settingsFrom(rt.Cfg)
	if e, ok := rt.Devices.Resolve(in.Port); ok {
		target, source = e.Port, "registry"
		if e.Baudrate > 0 {
			s.Baudrate = e.Baudrate
		}
		if e.Bytesize > 0 {
			s.Bytesize = e.Bytesize
		}
		if e.Parity != "" {
			s.Parity = e.Parity
		}
		if e.Stopbits > 0 {
			s.Stopbits = e.Stopbits
		}
		if e.FlowControl != "" {
			s.FlowControl = e.FlowControl
		}
	}
	applyOpenOverrides(&s, in)
	sess, err := rt.Store.Open(target, in.Port, source, s, rs485From(rt.Cfg))
	if err != nil {
		return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint, err)
	}
	snap := sess.Snapshot()
	out.Session, out.Port, out.Target, out.Source = snap.Session, snap.Port, snap.Target, snap.Source
	out.Settings, out.RS485 = snap.Settings, snap.RS485
	out.BytesRX, out.BytesTX = snap.BytesRX, snap.BytesTX
	out.DroppedBytes, out.BufferedBytes = snap.DroppedBytes, snap.BufferedBytes
	out.Records, out.Created, out.Open = snap.Records, snap.Created, snap.Open
	return out, nil
}

// ---------------- 3. uart_close ----------------

func CloseHandler(_ context.Context, rt *Runtime, in contracts.CloseInput) (contracts.CloseOutput, error) {
	out := contracts.CloseOutput{OK: true, Closed: []string{}, AlreadyClosed: []string{}, NotFound: []string{}}
	// 关闭前取累计收发统计：关闭后会话移入历史，否则 bytes_rx / bytes_tx 恒为 0。
	var rx, tx int64
	if in.All {
		list, _, _ := rt.Store.List(false, 1<<30)
		for _, si := range list {
			rx += si.BytesRX
			tx += si.BytesTX
		}
	} else if s, e := rt.Store.Get(in.Session); e == nil {
		snap := s.Snapshot()
		rx, tx = snap.BytesRX, snap.BytesTX
	}
	out.BytesRX, out.BytesTX = rx, tx
	if in.All {
		ids, closeErr := rt.Store.CloseAll()
		out.Closed, out.CloseError = ids, closeErr
		return out, nil
	}
	if strings.TrimSpace(in.Session) == "" {
		return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint,
			mcperrors.New(mcperrors.CodeInvalidArg, "缺少参数 session", "给会话 id，或传 all:true"))
	}
	closed, already, notFound, closeErr, err := rt.Store.Close(in.Session)
	if err != nil {
		return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint, err)
	}
	if closed {
		out.Closed = append(out.Closed, in.Session)
	}
	if already {
		out.AlreadyClosed = append(out.AlreadyClosed, in.Session)
	}
	if notFound {
		out.NotFound = append(out.NotFound, in.Session)
	}
	out.CloseError = closeErr
	return out, nil
}

// ---------------- 4. uart_sessions ----------------

func SessionsHandler(_ context.Context, rt *Runtime, in contracts.SessionsInput) (contracts.SessionsOutput, error) {
	limit := in.Limit
	if limit <= 0 {
		limit = 50
	}
	list, total, active := rt.Store.List(in.IncludeClosed, limit)
	out := contracts.SessionsOutput{
		OK: true, Sessions: list, Total: total, Active: active,
		MaxSessions: rt.Store.MaxSessions(), ReaperIntervalS: rt.Store.ReaperIntervalS(),
	}
	return out, nil
}

// ---------------- 5. uart_config ----------------

func ConfigHandler(_ context.Context, rt *Runtime, in contracts.ConfigInput) (contracts.ConfigOutput, error) {
	out := contracts.ConfigOutput{OK: true}
	sess, err := requireSession(rt, in.Session)
	if err != nil {
		return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint, err)
	}
	out.Session = sess.ID
	old := sess.Backend.GetSettings()
	next := old
	if in.Baudrate > 0 {
		next.Baudrate = in.Baudrate
	}
	if in.Bytesize > 0 {
		next.Bytesize = in.Bytesize
	}
	if in.Parity != "" {
		next.Parity = in.Parity
	}
	if in.Stopbits > 0 {
		next.Stopbits = in.Stopbits
	}
	if in.FlowControl != "" {
		next.FlowControl = in.FlowControl
	}
	if in.Mode != "" {
		next.Mode = uart.Mode(strings.ToLower(in.Mode))
	}
	// TimeoutS 是 float64，JSON 缺省与显式 0 都会得到零值。
	// 用 > 0 判空，避免"只查询"被误判成改参、进而清空接收缓冲并重新下发 DCB。
	if in.TimeoutS > 0 {
		next.TimeoutS = in.TimeoutS
	}
	out.Changed = next != old
	if out.Changed {
		// 改参前 drain 缓冲，避免旧帧被误当响应。
		sess.Buf.Clear()
		st := sess.Backend.RS485State()
		if err := sess.Backend.SetSettings(next); err != nil {
			_ = sess.Backend.SetSettings(old)
			out.RolledBack = true
			logx.Error("uart_config_rollback", "session", sess.ID, "detail", err.Error())
			return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint, err)
		}
		if next.Mode != old.Mode {
			if next.Mode == uart.ModeRS485 {
				cfg := rs485From(rt.Cfg)
				cfg.Enabled = true
				if _, err := sess.Backend.ApplyRS485(cfg); err != nil {
					_ = sess.Backend.SetSettings(old)
					_ = sess.Backend.RollbackRS485()
					out.RolledBack = true
					return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint, err)
				}
			} else {
				if err := sess.Backend.RollbackRS485(); err != nil {
					logx.Error("rs485_rollback", "event", "config_mode_switch", "session", sess.ID, "detail", err.Error())
				}
			}
		} else if st.Mode == uart.ModeRS485 {
			cfg := rs485From(rt.Cfg)
			cfg.Enabled = true
			_, _ = sess.Backend.ApplyRS485(cfg)
		}
	}
	out.Settings = settingsInfo(sess.Backend.GetSettings())
	out.RS485 = rs485InfoFrom(sess.Backend.RS485State())
	return out, nil
}

// ---------------- 6. uart_send ----------------

func SendHandler(_ context.Context, rt *Runtime, in contracts.SendInput) (contracts.SendOutput, error) {
	out := contracts.SendOutput{OK: true}
	sess, err := requireSession(rt, in.Session)
	if err != nil {
		return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint, err)
	}
	payload, wire, err := uart.EncodePayload(in.Text, in.Hex, defaultStr(in.Encoding, "utf-8"), in.LineEnding)
	if err != nil {
		// 参考实现缺 try/except 会落到兜底异常；这里显式包装 INVALID_ARG 并带 hint。
		return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint,
			mcperrors.New(mcperrors.CodeInvalidArg, "发送数据编码失败",
				"text / hex 二选一；hex 必须为偶数个十六进制字符（可含空格与 0x 前缀）").WithDetail(err.Error()))
	}
	// WaitMS 用指针区分「未传（用默认）」与「显式 0（不等响应）」。
	waitMS := rt.Cfg.DefaultWaitMS
	if in.WaitMS != nil {
		waitMS = *in.WaitMS
	}
	waitMS = clampInt(waitMS, 0, rt.Cfg.MaxWaitMS)
	waitMode := defaultStr(in.WaitMode, uart.WaitAny)
	if !uart.IsValidWaitMode(waitMode) {
		return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint,
			mcperrors.New(mcperrors.CodeInvalidArg, fmt.Sprintf("wait_mode=%q 非法", waitMode),
				"wait_mode 取值：any / line / until"))
	}
	var delim []byte
	if waitMode == uart.WaitUntil {
		if strings.TrimSpace(in.Until) == "" {
			return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint,
				mcperrors.New(mcperrors.CodeInvalidArg, "wait_mode=until 需要同时给 until",
					"until 是字符串或 0x 开头的十六进制串"))
		}
		delim, err = uart.ParseUntil(in.Until)
		if err != nil {
			return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint,
				mcperrors.New(mcperrors.CodeInvalidArg, fmt.Sprintf("until=%q 非法", in.Until), err.Error()))
		}
	}

	unlock := sess.OpLock()
	defer unlock()
	n, err := sess.Write(wire)
	if err != nil {
		return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint, mcperrors.From(err).WithSession(sess.ID))
	}
	out.Session = sess.ID
	out.SentBytes, out.SentHex = n, uart.HexString(wire[:n])
	out.PayloadBytes, out.PayloadHex = len(payload), uart.HexString(payload)
	out.LineEnding, out.WaitMode, out.WaitMS = in.LineEnding, waitMode, waitMS
	if waitMS > 0 {
		frame, timedOut := sess.WaitFrame(waitMS, waitMode, delim)
		out.ResponseBytes, out.TimedOut = len(frame), timedOut
		if len(frame) > 0 {
			text, hexOut, derr := uart.DecodeOutput(frame, "text", defaultStr(in.Encoding, "utf-8"), "replace")
			out.ResponseText, out.ResponseHex = text, uart.HexString(frame)
			if derr != nil {
				out.ResponseText = ""
				out.ResponseHex = "decode failed: " + derr.Error()
			} else {
				_ = hexOut
			}
		}
	}
	logx.Debug("uart_tx", "session", sess.ID, "port", sess.Port, "bytes", n)
	return out, nil
}

// ---------------- 7. uart_read ----------------

func ReadHandler(_ context.Context, rt *Runtime, in contracts.ReadInput) (contracts.ReadOutput, error) {
	out := contracts.ReadOutput{OK: true}
	sess, err := requireSession(rt, in.Session)
	if err != nil {
		return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint, err)
	}
	duration := in.DurationS
	if duration < 0 {
		duration = 0
	}
	if duration > rt.Cfg.MaxReadS {
		duration = rt.Cfg.MaxReadS
	}
	if in.Clear {
		sess.Buf.Clear()
	}
	mode := defaultStr(in.Mode, "text")
	if mode != "text" && mode != "hex" {
		return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint,
			mcperrors.New(mcperrors.CodeInvalidArg, fmt.Sprintf("mode=%q 非法", mode), "mode 取值：text / hex"))
	}
	raw := sess.WaitBytes(duration)
	text, hexOut, derr := uart.DecodeOutput(raw, mode, defaultStr(in.Encoding, "utf-8"), defaultStr(in.Errors, "replace"))
	if derr != nil {
		return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint,
			mcperrors.New(mcperrors.CodeInvalidArg, "解码接收数据失败", errText(derr)).WithDetail(derr.Error()))
	}
	buffered, dropped, _, lastSeq, _ := sess.Buf.Stats()
	out.Session, out.Bytes, out.Mode = sess.ID, len(raw), mode
	out.Text, out.Hex = text, hexOut
	if mode == "hex" {
		out.Hex = uart.HexString(raw)
	}
	out.TimedOut = len(raw) == 0
	out.DroppedBytes, out.BufferedBytes, out.LastSeq = dropped, int64(buffered), lastSeq
	if in.Save != "" && len(raw) > 0 {
		path := in.Save
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint,
				mcperrors.New(mcperrors.CodeInvalidArg, fmt.Sprintf("保存失败：%s", path),
					"检查目录是否存在、是否有写权限").WithDetail(err.Error()))
		}
		abs, _ := os.Getwd()
		out.SavedTo = joinAbs(abs, path)
	}
	return out, nil
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func joinAbs(cwd, path string) string {
	if strings.HasPrefix(path, "/") || (len(path) > 1 && path[1] == ':') {
		return path
	}
	return cwd + string(os.PathSeparator) + path
}

// ---------------- 8. uart_control ----------------

func ControlHandler(_ context.Context, rt *Runtime, in contracts.ControlInput) (contracts.ControlOutput, error) {
	out := contracts.ControlOutput{OK: true}
	sess, err := requireSession(rt, in.Session)
	if err != nil {
		return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint, err)
	}
	line := defaultStr(strings.ToLower(in.Line), "dtr")
	action := defaultStr(strings.ToLower(in.Action), "get")
	if line != "dtr" && line != "rts" {
		return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint,
			mcperrors.New(mcperrors.CodeInvalidArg, fmt.Sprintf("line=%q 非法", line), "line 取值：dtr / rts"))
	}
	switch action {
	case "set", "reset", "pulse", "get", "toggle":
	default:
		return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint,
			mcperrors.New(mcperrors.CodeInvalidArg, fmt.Sprintf("action=%q 非法", action),
				"action 取值：set / reset / pulse / get / toggle"))
	}
	duration := in.DurationMS
	if duration <= 0 {
		duration = 100
	}
	var source string
	switch action {
	case "get":
		v, src, err := sess.Backend.GetLine(line)
		if err != nil {
			return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint, err)
		}
		out.Value, source = v, src
	case "toggle":
		prev, _, err := sess.Backend.GetLine(line)
		if err != nil {
			return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint, err)
		}
		prevCopy := prev
		out.PreviousValue = &prevCopy
		src, err := sess.Backend.SetLine(line, !prev)
		if err != nil {
			return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint, err)
		}
		v, _, _ := sess.Backend.GetLine(line)
		out.Value, source = v, src
	case "pulse":
		start := time.Now()
		if _, err := sess.Backend.SetLine(line, true); err != nil {
			return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint, err)
		}
		time.Sleep(time.Duration(duration) * time.Millisecond)
		src, err := sess.Backend.SetLine(line, false)
		if err != nil {
			return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint, err)
		}
		v, _, _ := sess.Backend.GetLine(line)
		out.Value, source = v, src
		out.DurationMS, out.ElapsedS = duration, time.Since(start).Seconds()
	default:
		target := action == "set"
		if action == "reset" {
			target = false
		}
		if in.Value != nil {
			target = *in.Value
		}
		src, err := sess.Backend.SetLine(line, target)
		if err != nil {
			return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint, err)
		}
		v, _, _ := sess.Backend.GetLine(line)
		out.Value, source = v, src
	}
	out.Session, out.Line, out.Action = sess.ID, line, action
	out.Source, out.Backend = source, sess.Backend.Name()
	return out, nil
}

// ---------------- 9. uart_log ----------------

func LogHandler(_ context.Context, rt *Runtime, in contracts.LogInput) (contracts.LogOutput, error) {
	out := contracts.LogOutput{OK: true, Records: []contracts.RecordInfo{}}
	sess, err := requireSession(rt, in.Session)
	if err != nil {
		return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint, err)
	}
	records, first, last := sess.Buf.Query(in.SinceS, in.UntilS, in.FromSeq, in.Count, in.MaxRecords, in.Grep)
	for _, r := range records {
		out.Records = append(out.Records, contracts.RecordInfo{Seq: r.Seq, T: r.T, Len: len(r.Data)})
	}
	raw := uart.JoinRecords(records)
	mode := defaultStr(in.Mode, "text")
	text, hexOut, derr := uart.DecodeOutput(raw, mode, defaultStr(in.Encoding, "utf-8"), defaultStr(in.Errors, "replace"))
	if derr != nil {
		return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint,
			mcperrors.New(mcperrors.CodeInvalidArg, "解码接收记录失败", derr.Error()))
	}
	buffered, dropped, _, _, _ := sess.Buf.Stats()
	out.Session, out.RecordCount, out.Bytes = sess.ID, len(records), len(raw)
	out.FirstSeq, out.LastSeq = first, last
	out.Text, out.Hex = text, hexOut
	if mode == "hex" {
		out.Hex = uart.HexString(raw)
	}
	out.SinceS, out.UntilS, out.FromSeq, out.Grep = in.SinceS, in.UntilS, in.FromSeq, in.Grep
	out.DroppedBytes, out.BufferedBytes = dropped, int64(buffered)
	return out, nil
}

// ---------------- 10. uart_devices ----------------

func DevicesHandler(_ context.Context, rt *Runtime, in contracts.DevicesInput) (contracts.DevicesOutput, error) {
	action := defaultStr(strings.ToLower(in.Action), "list")
	out := contracts.DevicesOutput{
		OK: true, Entries: []contracts.DeviceEntry{}, OpenSessions: []contracts.OpenSession{},
		PortsFile: rt.Devices.Path(),
	}
	if action == "write" {
		if len(in.Entries) == 0 {
			return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint,
				mcperrors.New(mcperrors.CodeInvalidArg, "entries 为空", "action=write 时必须给登记项数组"))
		}
		if err := rt.Devices.Write(in.Entries); err != nil {
			return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint, err)
		}
	} else if action != "list" {
		return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint,
			mcperrors.New(mcperrors.CodeInvalidArg, fmt.Sprintf("action=%q 非法", action), "action 取值：list / write"))
	}
	out.Entries = rt.Devices.List()
	out.Count = len(out.Entries)
	list, _, _ := rt.Store.List(false, 0)
	for _, s := range list {
		out.OpenSessions = append(out.OpenSessions, contracts.OpenSession{
			Session: s.Session, Port: s.Port, Target: s.Target, Open: s.Open,
		})
	}
	if e := rt.Devices.LoadError(); e != nil && action == "list" {
		logx.Warn("ports_registry_load", "path", rt.Devices.Path(), "detail", e.Error())
	}
	return out, nil
}

// ---------------- 11. uart_rs485_config ----------------

func RS485Handler(_ context.Context, rt *Runtime, in contracts.RS485Input) (contracts.RS485Output, error) {
	out := contracts.RS485Output{OK: true}
	sess, err := requireSession(rt, in.Session)
	if err != nil {
		return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint, err)
	}
	out.Session = sess.ID
	st := sess.Backend.RS485State()
	fillRS485 := func(s uart.RS485State) {
		out.Mode, out.AutoDirection = string(s.Mode), s.AutoDirection
		out.Backend, out.Capability = s.Backend, s.Capability
		out.RTSActiveHigh = s.RTSActiveHigh
		out.DelayBeforeMS, out.DelayAfterMS = s.DelayBeforeMS, s.DelayAfterMS
	}
	fillRS485(st)

	// mode 为空 → 纯查询。
	if strings.TrimSpace(in.Mode) == "" && in.RTSActiveHigh == nil && in.AutoDirection == nil &&
		in.DelayBeforeMS == 0 && in.DelayAfterMS == 0 {
		if out.Capability == uart.CapDegraded {
			out.Note = "当前平台无内核 RS485 ioctl，方向翻转为用户态 RTS（degraded），不保证微秒级精度"
		}
		return out, nil
	}
	mode := uart.Mode(strings.ToLower(defaultStr(in.Mode, string(st.Mode))))
	if mode != uart.ModeRS232 && mode != uart.ModeRS485 {
		return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint,
			mcperrors.New(mcperrors.CodeInvalidArg, fmt.Sprintf("mode=%q 非法", mode), "mode 取值：rs232 / rs485"))
	}
	cfg := uart.RS485Config{
		Enabled:       mode == uart.ModeRS485,
		AutoDirection: st.AutoDirection,
		RTSActiveHigh: st.RTSActiveHigh,
		DelayBeforeMS: st.DelayBeforeMS, DelayAfterMS: st.DelayAfterMS,
	}
	if in.AutoDirection != nil {
		cfg.AutoDirection = *in.AutoDirection
	}
	if in.RTSActiveHigh != nil {
		cfg.RTSActiveHigh = *in.RTSActiveHigh
	}
	if in.DelayBeforeMS > 0 {
		cfg.DelayBeforeMS = in.DelayBeforeMS
	}
	if in.DelayAfterMS > 0 {
		cfg.DelayAfterMS = in.DelayAfterMS
	}
	newState, err := sess.Backend.ApplyRS485(cfg)
	if err != nil {
		_ = sess.Backend.RollbackRS485()
		out.RolledBack = true
		logx.Error("rs485_rollback", "event", "apply_failed", "session", sess.ID, "detail", err.Error())
		return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint, err)
	}
	fillRS485(newState)
	out.Changed = true
	if newState.Capability == uart.CapDegraded {
		out.Note = "Windows 无内核 RS485 ioctl，方向翻转为用户态 RTS；时序精度受调度抖动影响，需示波器实测"
	}
	if newState.Capability == uart.CapUnsupported {
		out.Note = "后端不支持 RS485 方向控制"
	}
	logx.Info("rs485_config", "session", sess.ID, "port", sess.Port,
		"mode", out.Mode, "backend", out.Backend, "capability", out.Capability)
	return out, nil
}

// ---------------- 12. uart_at_presets ----------------

func ATPresetsHandler(_ context.Context, rt *Runtime, in contracts.ATPresetsInput) (contracts.ATPresetsOutput, error) {
	action := defaultStr(strings.ToLower(in.Action), "list")
	out := contracts.ATPresetsOutput{OK: true, Presets: []contracts.PresetEntry{}, Source: "config"}
	switch action {
	case "list":
		out.Presets = rt.Presets.List()
		out.Count = len(out.Presets)
	case "get":
		if strings.TrimSpace(in.Name) == "" {
			return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint,
				mcperrors.New(mcperrors.CodeInvalidArg, "缺少参数 name", "get 需要给预设名"))
		}
		p, src, ok := rt.Presets.Get(in.Name)
		if !ok {
			return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint,
				mcperrors.New(mcperrors.CodePresetNotFound, fmt.Sprintf("预设不存在：%s", in.Name),
					"用 uart_at_presets {action:\"list\"} 查看可用预设"))
		}
		copyP := p
		out.Preset, out.Source = &copyP, src
		out.Presets = []contracts.PresetEntry{{Name: in.Name, Source: src, Preset: p}}
		out.Count = 1
	case "register":
		if in.Preset == nil {
			return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint,
				mcperrors.New(mcperrors.CodeInvalidArg, "缺少参数 preset", "register 需要给预设体（至少含 cmd）"))
		}
		if err := rt.Presets.Register(in.Name, *in.Preset); err != nil {
			return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint, err)
		}
		copyP := *in.Preset
		out.Preset, out.Registered, out.Source = &copyP, true, "runtime"
		out.Presets = rt.Presets.List()
		out.Count = len(out.Presets)
	default:
		return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint,
			mcperrors.New(mcperrors.CodeInvalidArg, fmt.Sprintf("action=%q 非法", action),
				"action 取值：list / get / register"))
	}
	return out, nil
}

// ---------------- 13. uart_at_run ----------------

func ATRunHandler(ctx context.Context, rt *Runtime, in contracts.ATRunInput) (contracts.ATRunOutput, error) {
	out := contracts.ATRunOutput{OK: true, Captures: map[string]string{}}
	sess, err := requireSession(rt, in.Session)
	if err != nil {
		return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint, err)
	}
	res, err := rt.AT.Run(ctx, sess, in)
	if err != nil {
		return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint, mcperrors.From(err).WithSession(sess.ID))
	}
	out.Matched, out.OKResult = res.Matched, res.OKResult
	out.Captures, out.ErrorCode, out.ErrorText = res.Captures, res.ErrorCode, res.ErrorText
	out.Raw, out.DurationMS, out.Attempts = res.Raw, res.DurationMS, res.Attempts
	out.TimedOut, out.RetryExhausted = res.TimedOut, res.RetryExhausted
	out.PresetName, out.Cmd, out.Code = res.PresetName, res.Cmd, res.Code
	switch res.Code {
	case string(mcperrors.CodeATTimeout):
		out.Hint = "增大 timeout_ms，或检查 expect 是否与设备响应格式匹配"
	case string(mcperrors.CodeATRetryExhausted):
		out.Hint = "检查设备是否在线、波特率是否正确、expect 是否匹配"
	case string(mcperrors.CodeATErrorCode):
		out.Hint = "按 error_code 查模块 AT 指令手册"
	}
	return out, nil
}
