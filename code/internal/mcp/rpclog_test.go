package mcp

import (
	"strings"
	"testing"
)

// TestFrameTapReassemblesChunks：stdout 的 NDJSON 帧可能被任意切片，
// 旁路必须自己组帧，否则原文会被切成多行（与串口行化的同类缺陷）。
func TestFrameTapReassemblesChunks(t *testing.T) {
	var got []string
	tap := &frameTap{sink: func(line []byte) { got = append(got, string(line)) }}
	frame := `{"jsonrpc":"2.0","id":7,"method":"tools/call"}` + "\r\n"
	for i := 0; i < len(frame); i += 5 {
		end := i + 5
		if end > len(frame) {
			end = len(frame)
		}
		tap.accept([]byte(frame[i:end]))
	}
	if len(got) != 1 || strings.TrimSuffix(got[0], "\r") != strings.TrimSuffix(frame, "\r\n") {
		t.Fatalf("分片组帧失败: %q", got)
	}
}

func TestFrameTapSkipsEmptyLines(t *testing.T) {
	var got []string
	tap := &frameTap{sink: func(line []byte) { got = append(got, string(line)) }}
	tap.accept([]byte("\n{\"jsonrpc\":\"2.0\"}\n\n"))
	if len(got) != 1 || got[0] != `{"jsonrpc":"2.0"}` {
		t.Fatalf("空行未跳过: %q", got)
	}
}
