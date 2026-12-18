// Package logx 提供只写 stderr 的结构化日志。
//
// MCP stdio 传输独占 stdout：stdout 上出现任何非协议帧内容都会破坏 JSON-RPC 握手。
// 因此本包的 out 固定为 os.Stderr（SetOutput 仅供测试替换）。
package logx

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
)

var (
	mu      sync.Mutex
	level             = "info"
	out     io.Writer = os.Stderr
	outFile *os.File  // 由 SetFile 打开的日志文件，替换输出时必须关闭
)

var levels = map[string]int{"debug": 0, "info": 1, "warn": 2, "error": 3}

// Init 设置日志级别。与参考实现不同：非法级别显式报错，不静默忽略。
func Init(lvl string) error {
	if strings.TrimSpace(lvl) == "" {
		return nil
	}
	v := strings.ToLower(strings.TrimSpace(lvl))
	if _, ok := levels[v]; !ok {
		return fmt.Errorf("非法日志级别 %q：只能是 debug / info / warn / error", lvl)
	}
	mu.Lock()
	level = v
	mu.Unlock()
	return nil
}

// Level 返回当前级别，供 CLI 打印与测试断言。
func Level() string {
	mu.Lock()
	defer mu.Unlock()
	return level
}

// swapOutput 在持锁状态下替换输出目标，并关闭上一个由 SetFile 打开的文件。
// Windows 上未关闭的句柄会让日志文件无法删除或轮转，故替换即关闭。
func swapOutput(w io.Writer, f *os.File) {
	mu.Lock()
	defer mu.Unlock()
	if outFile != nil && outFile != f {
		_ = outFile.Close()
	}
	out, outFile = w, f
}

// SetOutput 替换输出目标，仅供测试使用。
func SetOutput(w io.Writer) { swapOutput(w, nil) }

// SetFile 把日志追加写入指定文件（--log-file）。失败时返回错误，由调用方决定降级。
func SetFile(path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("打开日志文件 %s: %w", path, err)
	}
	swapOutput(f, f)
	return nil
}

func Debug(msg string, kv ...any) { emit("debug", msg, kv...) }
func Info(msg string, kv ...any)  { emit("info", msg, kv...) }
func Warn(msg string, kv ...any)  { emit("warn", msg, kv...) }
func Error(msg string, kv ...any) { emit("error", msg, kv...) }

func emit(lvl, msg string, kv ...any) {
	mu.Lock()
	defer mu.Unlock()
	if levels[lvl] < levels[level] {
		return
	}
	var b strings.Builder
	b.WriteString(time.Now().UTC().Format(time.RFC3339))
	b.WriteString(" [")
	b.WriteString(strings.ToUpper(lvl))
	b.WriteString("] ")
	b.WriteString(msg)
	for i := 0; i+1 < len(kv); i += 2 {
		b.WriteString(" ")
		b.WriteString(fmt.Sprint(kv[i]))
		b.WriteString("=")
		b.WriteString(fmt.Sprint(kv[i+1]))
	}
	b.WriteString("\n")
	_, _ = io.WriteString(out, b.String())
}
