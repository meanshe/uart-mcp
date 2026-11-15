// Package mcperrors 定义 uart-mcp 的全部业务错误码与唯一渲染出口。
//
// 与参考实现 ssh-mcp 保持一致：错误不是嵌套 error 对象，而是
// MCP isError=true 的文本块 + Output 里平铺的 ok/code/message/hint。
package mcperrors

import (
	"errors"
	"strings"
)

// Code 是本项目全部业务错误码（19 个沿用 + 7 个新增 = 26 个）。
type Code string

const (
	// 通用
	CodeInvalidArg Code = "INVALID_ARG"
	CodeInternal   Code = "INTERNAL"

	// 会话（沿用 ssh-mcp）
	CodeSessionNotFound Code = "SESSION_NOT_FOUND"
	CodeSessionClosed   Code = "SESSION_CLOSED"
	CodeSessionDead     Code = "SESSION_DEAD"
	CodeSessionExists   Code = "SESSION_EXISTS"
	CodeSessionBusy     Code = "SESSION_BUSY"
	CodeSessionLimit    Code = "SESSION_LIMIT"
	CodeTransportLost   Code = "TRANSPORT_LOST"

	// 连接（沿用 ssh-mcp，串口侧多数不用，保留以对齐错误码体系）
	CodeConnectTimeout     Code = "CONNECT_TIMEOUT"
	CodeAuthFailed         Code = "AUTH_FAILED"
	CodeHostKeyRejected    Code = "HOST_KEY_REJECTED"
	CodeHostKeyUnsupported Code = "HOST_KEY_UNSUPPORTED"
	CodeConnectionRefused  Code = "CONNECTION_REFUSED"
	CodeDNSFailure         Code = "DNS_FAILURE"
	CodeExecTimeout        Code = "EXEC_TIMEOUT"
	CodeCwdUnavailable     Code = "CWD_UNAVAILABLE"
	CodeKeygenFailed       Code = "KEYGEN_FAILED"
	CodeInstallFailed      Code = "INSTALL_FAILED"

	// 新增：串口 / RS485 / AT
	CodePortBusy             Code = "PORT_BUSY"
	CodeRS485Unsupported     Code = "RS485_UNSUPPORTED"
	CodeRS485DirectionFailed Code = "RS485_DIRECTION_FAILED"
	CodeATTimeout            Code = "AT_TIMEOUT"
	CodeATRetryExhausted     Code = "AT_RETRY_EXHAUSTED"
	CodeATErrorCode          Code = "AT_ERROR_CODE"
	CodePresetNotFound       Code = "PRESET_NOT_FOUND"
)

const maxDetailLen = 512

// Error 是业务错误：带码、带可操作提示、带底层原文、带会话归属。
type Error struct {
	Code    Code
	Message string
	Hint    string
	Detail  string // 底层原文，截断 512 字节
	Session string
}

// New 构造一个业务错误。
func New(code Code, message, hint string) *Error {
	return &Error{Code: code, Message: message, Hint: hint}
}

// WithDetail 附上底层原始错误文本。
func (e *Error) WithDetail(detail string) *Error {
	e.Detail = truncate(detail, maxDetailLen)
	return e
}

// WithSession 标注会话归属。
func (e *Error) WithSession(s string) *Error {
	e.Session = s
	return e
}

// Error 是错误信息的唯一渲染出口（五段），保证 Agent 在文本块里就能拿到可操作信息。
func (e *Error) Error() string {
	var b strings.Builder
	b.WriteString(string(e.Code))
	b.WriteString(": ")
	b.WriteString(e.Message)
	if e.Hint != "" {
		b.WriteString("\n提示：")
		b.WriteString(e.Hint)
	}
	if e.Detail != "" {
		b.WriteString("\n原始错误：")
		b.WriteString(e.Detail)
	}
	if e.Session != "" {
		b.WriteString("\n会话：")
		b.WriteString(e.Session)
	}
	return b.String()
}

// From 把任意 error 归一化为 *Error；非业务错误归入 INTERNAL。
func From(err error) *Error {
	if err == nil {
		return nil
	}
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	return New(CodeInternal, "内部错误", "查看服务端 stderr 日志获取细节").WithDetail(err.Error())
}

// As 尝试把 err 转成 *Error。
func As(err error) (*Error, bool) {
	var e *Error
	ok := errors.As(err, &e)
	return e, ok
}

// Is 做码级比较。
func Is(err error, code Code) bool {
	e, ok := As(err)
	return ok && e.Code == code
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…(truncated)"
}
