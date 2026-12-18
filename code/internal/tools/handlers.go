package tools

import (
	"context"
	"fmt"
	"regexp"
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
	out.Lines, out.LastSeq = snap.Lines, snap.LastSeq
	out.CaptureRaw, out.CaptureJsonl = snap.CaptureRaw, snap.CaptureJsonl
	out.CaptureError, out.CaptureEnabled = snap.CaptureError, snap.CaptureEnabled
	out.Created, out.Open = snap.Created, snap.Open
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
	// 用 > 0 判空，避免"只查询"被误判成改参、进而重新下发 DCB。
	if in.TimeoutS > 0 {
		next.TimeoutS = in.TimeoutS
	}
	paramChanged := next != old
	rs485Requested := in.Mode != "" || in.RTSActiveHigh != nil || in.AutoDirection != nil ||
		in.DelayBeforeMS > 0 || in.DelayAfterMS > 0
	out.Changed = paramChanged || rs485Requested
	if paramChanged {
		if err := sess.Backend.SetSettings(next); err != nil {
			_ = sess.Backend.SetSettings(old)
			out.RolledBack = true
			logx.Error("uart_config_rollback", "session", sess.ID, "detail", err.Error())
			return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint, err)
		}
	}
	if rs485Requested {
		st := sess.Backend.RS485State()
		if in.Mode != "" && next.Mode != uart.ModeRS232 && next.Mode != uart.ModeRS485 {
			return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint,
				mcperrors.New(mcperrors.CodeInvalidArg, fmt.Sprintf("mode=%q 非法", next.Mode), "mode 取值：rs232 / rs485"))
		}
		cfg := uart.RS485Config{
			Enabled:       next.Mode == uart.ModeRS485,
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
			if paramChanged {
				_ = sess.Backend.SetSettings(old)
			}
			_ = sess.Backend.RollbackRS485()
			out.RolledBack = true
			logx.Error("rs485_rollback", "event", "config_apply_failed", "session", sess.ID, "detail", err.Error())
			return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint, err)
		}
		if newState.Capability == uart.CapDegraded {
			out.Note = "当前平台无内核 RS485 ioctl，方向翻转为用户态 RTS（degraded），需示波器实测时序"
		}
	} else if paramChanged && next.Mode != old.Mode && next.Mode == uart.ModeRS232 {
		if err := sess.Backend.RollbackRS485(); err != nil {
			logx.Error("rs485_rollback", "event", "config_mode_switch", "session", sess.ID, "detail", err.Error())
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
	// 纯写：不等响应、不取走任何数据。响应统一由 uart_log 按 seq 增量读取。
	n, err := sess.Write(wire)
	if err != nil {
		return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint, mcperrors.From(err).WithSession(sess.ID))
	}
	out.Session = sess.ID
	out.SentBytes, out.SentHex = n, uart.HexString(wire[:n])
	out.PayloadBytes, out.PayloadHex = len(payload), uart.HexString(payload)
	out.LineEnding, out.TxSeq = in.LineEnding, sess.Log.LastSeq()
	logx.Debug("uart_tx", "session", sess.ID, "port", sess.Port, "bytes", n)
	return out, nil
}

// ---------------- 7. uart_control ----------------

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

// ---------------- 8. uart_log（唯一查询入口） ----------------

func LogHandler(_ context.Context, rt *Runtime, in contracts.LogInput) (contracts.LogOutput, error) {
	out := contracts.LogOutput{OK: true, Lines: []contracts.LineInfo{}}
	sess, err := requireSession(rt, in.Session)
	if err != nil {
		return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint, err)
	}
	mode := defaultStr(in.Mode, "text")
	if mode != "text" && mode != "hex" {
		return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint,
			mcperrors.New(mcperrors.CodeInvalidArg, fmt.Sprintf("mode=%q 非法", mode), "mode 取值：text / hex"))
	}
	dir := defaultStr(in.Dir, uart.DirRX)
	if dir != uart.DirRX && dir != uart.DirTX {
		return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint,
			mcperrors.New(mcperrors.CodeInvalidArg, fmt.Sprintf("dir=%q 非法", dir), "dir 取值：rx / tx"))
	}
	var re *regexp.Regexp
	if strings.TrimSpace(in.Pattern) != "" {
		re, err = regexp.Compile(in.Pattern)
		if err != nil {
			return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint,
				mcperrors.New(mcperrors.CodeInvalidArg, "pattern 正则非法", err.Error()))
		}
	}
	limit := in.Limit
	if limit <= 0 {
		limit = 200
	}
	follow := in.FollowS
	if follow < 0 {
		follow = 0
	}
	if follow > rt.Cfg.MaxReadS {
		follow = rt.Cfg.MaxReadS
	}
	spec := uart.QuerySpec{
		SinceSeq: in.SinceSeq, Dir: dir, Pattern: re, Invert: in.Invert,
		Context: in.Context, Tail: in.Tail, Limit: limit, NoEcho: in.NoEcho,
	}
	deadline := time.Now().Add(time.Duration(follow * float64(time.Second)))
	var res uart.QueryResult
	for {
		// 长轮询前吐出残留半行，保证「等提示符」不依赖固定 sleep。
		if sess.Cap != nil {
			sess.Cap.Enqueue(nil, sess.Log.Flush())
		} else {
			_ = sess.Log.Flush()
		}
		res = sess.Log.Query(spec)
		if len(res.Lines) > 0 || follow <= 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	var raw []byte
	for _, ln := range res.Lines {
		out.Lines = append(out.Lines, contracts.LineInfo{
			Seq: ln.Seq, T: ln.T, Dir: ln.Dir, Len: len(ln.Raw), Text: ln.Text,
		})
		raw = append(raw, ln.Raw...)
	}
	if len(res.Lines) > 0 {
		first, last := res.Lines[0].Seq, res.Lines[len(res.Lines)-1].Seq
		out.FirstSeq, out.LastSeq = &first, &last
	}
	text, _, derr := uart.DecodeOutput(raw, mode, "utf-8", "replace")
	if derr != nil {
		return out, fail(&out.OK, &out.Code, &out.Message, &out.Hint,
			mcperrors.New(mcperrors.CodeInvalidArg, "解码日志失败", derr.Error()))
	}
	if sess.Cap != nil {
		out.CaptureRaw, out.CaptureJsonl, out.CaptureError, out.CaptureDropped, _, _ = sess.Cap.Status()
	}
	out.Session, out.LineCount, out.Bytes = sess.ID, len(res.Lines), len(raw)
	out.Text, out.Hex, out.NextSeq = text, uart.HexString(raw), res.NextSeq
	out.Candidates, out.TimedOut = res.Candidates, follow > 0 && len(res.Lines) == 0
	return out, nil
}

// ---------------- 9. uart_devices（可选扩展） ----------------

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

// ---------------- 10. uart_at_run（可选扩展） ----------------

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
