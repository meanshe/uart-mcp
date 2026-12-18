// Package at 实现 AT 指令的预设管理、响应匹配、超时与重试、结果解析与错误码提取。
//
// 设计约定（spec §10）：超时与重试耗尽是「正常结果」，不是异常；
// Engine.Run 只在参数非法、会话不可用或写失败时返回 error。
package at

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/meanshe/uart-mcp/internal/contracts"
	"github.com/meanshe/uart-mcp/internal/logx"
	"github.com/meanshe/uart-mcp/internal/mcperrors"
	"github.com/meanshe/uart-mcp/internal/uart"
)

// 内置结果码规则（未配模板也生效，spec §10.2）。
var (
	reOK    = regexp.MustCompile(`(?m)^\s*OK\s*$`)
	reError = regexp.MustCompile(`(?m)^\s*ERROR\s*$`)
	reCME   = regexp.MustCompile(`\+CME ERROR:\s*(\d+)`)
	reCMS   = regexp.MustCompile(`\+CMS ERROR:\s*(\d+)`)
)

// PresetStore 管理配置/文件预设与运行时临时预设（不落盘）。
type PresetStore struct {
	mu      sync.RWMutex
	presets map[string]contracts.PresetEntry
}

// NewPresetStore 用配置中解析出的预设初始化。
func NewPresetStore(fromConfig map[string]contracts.Preset) *PresetStore {
	s := &PresetStore{presets: map[string]contracts.PresetEntry{}}
	for name, p := range fromConfig {
		s.presets[name] = contracts.PresetEntry{Name: name, Source: "config", Preset: p}
	}
	return s
}

// List 返回按名字排序的预设列表。
func (s *PresetStore) List() []contracts.PresetEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]contracts.PresetEntry, 0, len(s.presets))
	for _, e := range s.presets {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Get 取一个预设，返回预设内容与来源。
func (s *PresetStore) Get(name string) (contracts.Preset, string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	e, ok := s.presets[name]
	return e.Preset, e.Source, ok
}

// Register 临时注册（仅进程内有效，不写盘）。
func (s *PresetStore) Register(name string, p contracts.Preset) error {
	if strings.TrimSpace(name) == "" {
		return mcperrors.New(mcperrors.CodeInvalidArg, "预设名不能为空", "给 name 一个非空名字")
	}
	if strings.TrimSpace(p.Cmd) == "" {
		return mcperrors.New(mcperrors.CodeInvalidArg, "预设 cmd 不能为空", "模板必须包含要发送的指令")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.presets[name] = contracts.PresetEntry{Name: name, Source: "runtime", Preset: p}
	logx.Info("at_preset_registered", "name", name)
	return nil
}

// Result 是一次 AT 执行的结果。
type Result struct {
	Matched        bool
	OKResult       bool
	Captures       map[string]string
	ErrorCode      string
	ErrorText      string
	Raw            string
	DurationMS     int64
	Attempts       int
	TimedOut       bool
	RetryExhausted bool
	Code           string
	Cmd            string
	PresetName     string
}

// Defaults 是来自配置文件的默认超时/重试值。
type Defaults struct {
	TimeoutMS       int
	Retries         int
	RetryIntervalMS int
	MaxWaitMS       int
}

// Engine 执行 AT 指令。
type Engine struct {
	Presets  *PresetStore
	Defaults Defaults
}

// effective 把预设与调用参数合并成最终配置（调用参数优先）。
func (e *Engine) effective(in contracts.ATRunInput) (contracts.Preset, string, error) {
	var p contracts.Preset
	var name string
	if in.Preset != "" {
		got, _, ok := e.Presets.Get(in.Preset)
		if !ok {
			return p, "", mcperrors.New(mcperrors.CodePresetNotFound,
				fmt.Sprintf("预设不存在：%s", in.Preset),
				"检查配置文件 [at.preset.*] 段，或改用 cmd 直接给指令")
		}
		p, name = got, in.Preset
	}
	if in.Cmd != "" {
		p.Cmd = in.Cmd
	}
	if in.Expect != "" {
		p.Expect = in.Expect
	}
	if in.ErrorRe != "" {
		p.ErrorRe = in.ErrorRe
	}
	if len(in.Captures) > 0 {
		p.Captures = in.Captures
	}
	if in.Mode != "" {
		p.Mode = in.Mode
	}
	if in.LineEnding != "" {
		p.LineEnding = in.LineEnding
	}
	if in.TimeoutMS > 0 {
		p.TimeoutMS = in.TimeoutMS
	}
	if in.Retries > 0 {
		p.Retries = in.Retries
	}
	if in.RetryIntervalMS > 0 {
		p.RetryIntervalMS = in.RetryIntervalMS
	}
	if strings.TrimSpace(p.Cmd) == "" {
		return p, "", mcperrors.New(mcperrors.CodeInvalidArg,
			"缺少 AT 指令", "给 cmd，或指定一个已存在的 preset")
	}
	if p.TimeoutMS <= 0 {
		p.TimeoutMS = e.Defaults.TimeoutMS
	}
	if p.TimeoutMS <= 0 {
		p.TimeoutMS = 1000
	}
	if e.Defaults.MaxWaitMS > 0 && p.TimeoutMS > e.Defaults.MaxWaitMS {
		p.TimeoutMS = e.Defaults.MaxWaitMS
	}
	if p.Retries < 0 {
		p.Retries = 0
	}
	if p.RetryIntervalMS <= 0 {
		p.RetryIntervalMS = e.Defaults.RetryIntervalMS
	}
	if p.Mode == "" {
		p.Mode = "text"
	}
	if p.LineEnding == "" {
		p.LineEnding = "crlf"
	}
	return p, name, nil
}

// Run 同步完成「发送 → 等待匹配 → 重试 → 解析」。
func (e *Engine) Run(ctx context.Context, sess *uart.Session, in contracts.ATRunInput) (Result, error) {
	p, presetName, err := e.effective(in)
	if err != nil {
		return Result{}, err
	}
	var reExpect, reErr *regexp.Regexp
	if p.Expect != "" {
		reExpect, err = regexp.Compile(p.Expect)
		if err != nil {
			return Result{}, mcperrors.New(mcperrors.CodeInvalidArg, "expect 正则非法", err.Error())
		}
	}
	if p.ErrorRe != "" {
		reErr, err = regexp.Compile(p.ErrorRe)
		if err != nil {
			return Result{}, mcperrors.New(mcperrors.CodeInvalidArg, "error_re 正则非法", err.Error())
		}
	}
	captureRE := map[string]*regexp.Regexp{}
	for name, expr := range p.Captures {
		r, err := regexp.Compile(expr)
		if err != nil {
			return Result{}, mcperrors.New(mcperrors.CodeInvalidArg,
				fmt.Sprintf("捕获组 %q 的正则非法", name), err.Error())
		}
		captureRE[name] = r
	}

	textMode := strings.ToLower(p.Mode) != "hex"
	var wire []byte
	if textMode {
		_, wire, err = uart.EncodePayload(p.Cmd, "", "utf-8", p.LineEnding)
	} else {
		_, wire, err = uart.EncodePayload("", p.Cmd, "", p.LineEnding)
	}
	if err != nil {
		return Result{}, mcperrors.New(mcperrors.CodeInvalidArg, "AT 指令负载编码失败", err.Error())
	}

	unlock := sess.OpLock()
	defer unlock()

	start := time.Now()
	res := Result{Captures: map[string]string{}, Cmd: p.Cmd, PresetName: presetName}
	attempts := p.Retries + 1
	for attempt := 1; attempt <= attempts; attempt++ {
		select {
		case <-ctx.Done():
			return res, mcperrors.New(mcperrors.CodeInternal, "AT 执行被取消", "检查客户端是否断开").WithDetail(ctx.Err().Error())
		default:
		}
		res.Attempts = attempt
		// 事务游标必须在发送前取：设备可能在写返回时就已把响应灌入日志。
		since := sess.Log.LastSeq() + 1
		if _, err := sess.Write(wire); err != nil {
			return res, mcperrors.From(err).WithSession(sess.ID)
		}
		logx.Debug("at_tx", "session", sess.ID, "preset", presetName, "attempt", attempt, "bytes", len(wire))

		raw, timedOut := collect(sess, since, time.Duration(p.TimeoutMS)*time.Millisecond, reExpect, reErr)
		res.Raw = string(raw)
		if !timedOut {
			if ec, et := extractError(string(raw), reErr); ec != "" || et != "" {
				res.ErrorCode, res.ErrorText = ec, et
				res.Code = string(mcperrors.CodeATErrorCode)
				logx.Info("at_error_result", "session", sess.ID, "attempt", attempt,
					"error_code", ec, "preset", presetName)
				break
			}
			if matchedOK(string(raw), reExpect) {
				res.Matched, res.OKResult = true, true
				for name, r := range captureRE {
					if m := r.FindStringSubmatch(string(raw)); m != nil {
						if len(m) > 1 {
							res.Captures[name] = m[1]
						} else {
							res.Captures[name] = m[0]
						}
					}
				}
				logx.Info("at_ok_result", "session", sess.ID, "attempt", attempt, "preset", presetName)
				break
			}
		}
		res.TimedOut = true
		if attempt < attempts {
			logx.Warn("at_timeout_retry", "session", sess.ID, "attempt", attempt,
				"timeout_ms", p.TimeoutMS)
			if p.RetryIntervalMS > 0 {
				time.Sleep(time.Duration(p.RetryIntervalMS) * time.Millisecond)
			}
			continue
		}
		if attempts > 1 {
			res.Code = string(mcperrors.CodeATRetryExhausted)
			res.RetryExhausted = true
		} else {
			res.Code = string(mcperrors.CodeATTimeout)
		}
		logx.Warn("at_timeout", "session", sess.ID, "attempts", attempts,
			"code", res.Code, "preset", presetName)
	}
	res.DurationMS = time.Since(start).Milliseconds()
	return res, nil
}

// collect 按 seq 增量读追加日志，直到成功/错误规则命中或超时。
// 不消费、不清空任何数据，AT 事务与旁路采集可以共存。
func collect(sess *uart.Session, since int64, timeout time.Duration, reExpect, reErr *regexp.Regexp) ([]byte, bool) {
	deadline := time.Now().Add(timeout)
	var raw []byte
	for {
		if sess.Cap != nil {
			sess.Cap.Enqueue(nil, sess.Log.Flush())
		} else {
			_ = sess.Log.Flush()
		}
		res := sess.Log.Query(uart.QuerySpec{SinceSeq: since, Dir: uart.DirRX})
		for _, ln := range res.Lines {
			raw = append(raw, ln.Raw...)
		}
		if len(raw) > 0 {
			s := string(raw)
			if _, et := extractError(s, reErr); et != "" {
				return raw, false
			}
			if matchedOK(s, reExpect) {
				return raw, false
			}
		}
		if time.Now().After(deadline) {
			return raw, true
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func matchedOK(s string, reExpect *regexp.Regexp) bool {
	if reExpect != nil {
		return reExpect.MatchString(s)
	}
	return reOK.MatchString(s)
}

// extractError 返回 (错误码, 错误行原文)。
func extractError(s string, reErr *regexp.Regexp) (string, string) {
	if reErr != nil {
		if m := reErr.FindStringSubmatch(s); m != nil {
			if len(m) > 1 {
				return m[1], m[0]
			}
			return "", m[0]
		}
		return "", ""
	}
	if m := reCME.FindStringSubmatch(s); m != nil {
		return m[1], m[0]
	}
	if m := reCMS.FindStringSubmatch(s); m != nil {
		return m[1], m[0]
	}
	if m := reError.FindString(s); m != "" {
		return "", m
	}
	return "", ""
}
