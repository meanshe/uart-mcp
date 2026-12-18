// JSON-RPC 2.0 原文日志：在 stdio 的 NDJSON 字节流上做只读旁路，逐帧落盘。
//
// 与 tool_call 交互日志的区别：tool_call 是脱敏后的结构化事件（uart-mcp.log），
// 这里是收发字节的原文（jsonrpc.rx.jsonl / jsonrpc.tx.jsonl），每行一帧、可直接 jq / grep。
// 原文可能含 tools/call 的 text/hex 与账户口令，故默认关闭，只在显式开启时落盘，
// 目录 0700、文件 0600，且绝不写 stdout、绝不混入串口采集目录。
package mcp

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/meanshe/uart-mcp/internal/logx"
)

const (
	RPCLogRXFile = "jsonrpc.rx.jsonl"
	RPCLogTXFile = "jsonrpc.tx.jsonl"

	// maxRPCFrameBytes 对齐 SDK 的 DefaultMaxLineLength，防止半行无限堆积。
	maxRPCFrameBytes = 16 * 1024 * 1024
)

// RPCLogger 是双向原文日志的独占写者，读写方向的组帧各自独立。
type RPCLogger struct {
	mu      sync.Mutex
	dir     string
	rxPath  string
	txPath  string
	rx, tx  *os.File
	closed  bool
	dropped int
	warned  bool
}

// OpenRPCLogger 在指定目录创建（或追加打开）两个原文文件。
func OpenRPCLogger(dir string) (*RPCLogger, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("创建 RPC 原文日志目录 %s 失败: %w", dir, err)
	}
	rxPath := filepath.Join(dir, RPCLogRXFile)
	txPath := filepath.Join(dir, RPCLogTXFile)
	rx, err := openRPCFile(rxPath)
	if err != nil {
		return nil, err
	}
	tx, err := openRPCFile(txPath)
	if err != nil {
		_ = rx.Close()
		return nil, err
	}
	l := &RPCLogger{dir: dir, rxPath: rxPath, txPath: txPath, rx: rx, tx: tx}
	logx.Info("rpc_log_started", "dir", dir, "rx", RPCLogRXFile, "tx", RPCLogTXFile)
	logx.Warn("rpc_log_sensitive", "note", "原文含 tools/call 的 text/hex 及可能的凭据，仅本地排障期间开启")
	return l, nil
}

func openRPCFile(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("打开 RPC 原文日志 %s 失败: %w", path, err)
	}
	return f, nil
}

// Paths 返回收 / 发原文文件路径，供日志与自检使用。
func (l *RPCLogger) Paths() (string, string) { return l.rxPath, l.txPath }

// writeFrame 追加一帧原文（含行尾换行），失败只告警、不影响串口与 MCP 传输。
func (l *RPCLogger) writeFrame(f *os.File, line []byte) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return
	}
	buf := make([]byte, 0, len(line)+1)
	buf = append(buf, line...)
	buf = append(buf, '\n')
	if _, err := f.Write(buf); err != nil {
		l.dropped++
		if !l.warned {
			l.warned = true
			logx.Warn("rpc_log_write_failed", "dir", l.dir, "detail", err.Error())
		}
	}
}

// Close 关闭两个文件句柄；可重复调用。
func (l *RPCLogger) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil
	}
	l.closed = true
	err := errors.Join(l.rx.Close(), l.tx.Close())
	if l.dropped > 0 {
		logx.Warn("rpc_log_dropped", "frames", l.dropped)
	}
	return err
}

// frameTap 把任意分片的字节流按 \n 组回完整 NDJSON 帧；空行不记。
type frameTap struct {
	mu      sync.Mutex
	pending []byte
	sink    func([]byte)
}

func (t *frameTap) accept(p []byte) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.pending = append(t.pending, p...)
	for {
		i := bytes.IndexByte(t.pending, '\n')
		if i < 0 {
			break
		}
		line := t.pending[:i]
		t.pending = append([]byte(nil), t.pending[i+1:]...)
		if len(line) > 0 {
			t.sink(line)
		}
	}
	if len(t.pending) > maxRPCFrameBytes {
		t.pending = nil
		logx.Warn("rpc_log_frame_oversize", "bytes", maxRPCFrameBytes)
	}
}

type tapReader struct {
	r   io.ReadCloser
	tap *frameTap
}

func (t *tapReader) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	if n > 0 {
		t.tap.accept(p[:n])
	}
	return n, err
}
func (t *tapReader) Close() error { return t.r.Close() }

type tapWriter struct {
	w   io.WriteCloser
	tap *frameTap
}

func (t *tapWriter) Write(p []byte) (int, error) {
	n, err := t.w.Write(p)
	if n > 0 {
		t.tap.accept(p[:n])
	}
	return n, err
}
func (t *tapWriter) Close() error { return t.w.Close() }

// nopCloseWriter 让 stdout 保持打开：stdio 传输关闭时不能关掉进程标准输出。
type nopCloseWriter struct{ io.Writer }

func (nopCloseWriter) Close() error { return nil }

// NewRPCLogIOTransport 用带原文旁路的 IO 流构造 NDJSON 传输。
// 生产走 NewRPCLogStdioTransport；测试传入 net.Pipe 的一端即可在进程内验证。
func NewRPCLogIOTransport(l *RPCLogger, r io.ReadCloser, w io.WriteCloser) sdk.Transport {
	rxTap := &frameTap{sink: func(line []byte) { l.writeFrame(l.rx, line) }}
	txTap := &frameTap{sink: func(line []byte) { l.writeFrame(l.tx, line) }}
	return &sdk.IOTransport{
		Reader: &tapReader{r: r, tap: rxTap},
		Writer: &tapWriter{w: w, tap: txTap},
	}
}

// NewRPCLogStdioTransport 是 stdio 模式的装配入口：独占 os.Stdin / os.Stdout，
// 旁路只读，不额外启动 stdin 读者，不改变 JSON-RPC 帧的字节内容。
func NewRPCLogStdioTransport(l *RPCLogger) sdk.Transport {
	return NewRPCLogIOTransport(l, os.Stdin, nopCloseWriter{os.Stdout})
}
