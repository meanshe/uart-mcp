package mcperrors

import (
	"errors"
	"strings"
	"testing"
)

func TestCodeCatalog(t *testing.T) {
	codes := []Code{
		CodeInvalidArg, CodeInternal,
		CodeSessionNotFound, CodeSessionClosed, CodeSessionDead, CodeSessionExists,
		CodeSessionBusy, CodeSessionLimit, CodeTransportLost,
		CodeConnectTimeout, CodeAuthFailed, CodeHostKeyRejected, CodeHostKeyUnsupported,
		CodeConnectionRefused, CodeDNSFailure, CodeExecTimeout, CodeCwdUnavailable,
		CodeKeygenFailed, CodeInstallFailed,
		CodePortBusy, CodeRS485Unsupported, CodeRS485DirectionFailed,
		CodeATTimeout, CodeATRetryExhausted, CodeATErrorCode, CodePresetNotFound,
	}
	if len(codes) != 26 {
		t.Fatalf("错误码数量 = %d，spec §7 期望 26", len(codes))
	}
	seen := map[Code]bool{}
	for _, c := range codes {
		if seen[c] {
			t.Errorf("重复错误码 %s", c)
		}
		seen[c] = true
	}
}

func TestErrorRender(t *testing.T) {
	e := New(CodePortBusy, "端口已有会话：COM3", "先 uart_close 关掉 s1").
		WithDetail("PermissionError(13)").WithSession("s1")
	txt := e.Error()
	for _, want := range []string{
		"PORT_BUSY: 端口已有会话：COM3",
		"提示：先 uart_close 关掉 s1",
		"原始错误：PermissionError(13)",
		"会话：s1",
	} {
		if !strings.Contains(txt, want) {
			t.Errorf("渲染结果缺少 %q，实际：\n%s", want, txt)
		}
	}
}

func TestFromAndIs(t *testing.T) {
	plain := errors.New("boom")
	e := From(plain)
	if e.Code != CodeInternal || !strings.Contains(e.Detail, "boom") {
		t.Fatalf("非业务错误应归一化为 INTERNAL: %+v", e)
	}
	orig := New(CodeSessionNotFound, "missing", "list")
	if From(orig) != orig {
		t.Fatal("已是 *Error 时应原样返回")
	}
	if !Is(orig, CodeSessionNotFound) || Is(orig, CodeInternal) {
		t.Fatal("码级比较异常")
	}
	if From(nil) != nil {
		t.Fatal("From(nil) 应返回 nil")
	}
}

func TestDetailTruncation(t *testing.T) {
	e := New(CodeInternal, "内部错误", "看日志").WithDetail(strings.Repeat("x", 1000))
	if len(e.Detail) > 600 || !strings.HasSuffix(e.Detail, "…(truncated)") {
		t.Fatalf("Detail 未按 512 字节截断: len=%d", len(e.Detail))
	}
}
