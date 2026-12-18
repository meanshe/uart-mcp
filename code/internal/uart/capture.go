package uart

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/meanshe/uart-mcp/internal/logx"
)

// CaptureConfig 是采集落盘配置。
type CaptureConfig struct {
	Enabled   bool
	Dir       string
	MaxBytes  int64
	Retention int
	QueueSize int
}

// captureEvent 是一次写入：原始字节流 + 本次行化产生的行，保证 raw 与 jsonl 同源。
type captureEvent struct {
	chunk []byte
	lines []Line
}

// Capture 是采集旁路：有界队列 + 单写 goroutine，绝不阻塞串口读线程。
// 写失败只降级为内存日志并告警，不影响串口会话。
type Capture struct {
	cfg CaptureConfig

	rawPath   string
	jsonlPath string
	base      string

	queue chan captureEvent
	wg    sync.WaitGroup

	mu           sync.Mutex
	raw          *os.File
	jsonl        *os.File
	bytesWritten int64
	dropped      int64
	errText      string
	closed       bool
}

// jsonlLine 是 jsonl 文件的一行。
type jsonlLine struct {
	Seq  int64   `json:"seq"`
	T    float64 `json:"t"`
	Dir  string  `json:"dir"`
	Len  int     `json:"len"`
	Text string  `json:"text"`
}

func sanitize(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "port"
	}
	return b.String()
}

// NewCapture 创建采集器。失败不返回 error，降级状态由 Status 呈现（不静默假装成功）。
func NewCapture(cfg CaptureConfig, sessionID, port string) *Capture {
	c := &Capture{cfg: cfg}
	if !cfg.Enabled || strings.TrimSpace(cfg.Dir) == "" {
		c.errText = "采集未启用"
		return c
	}
	c.base = filepath.Join(cfg.Dir, sanitize(sessionID)+"-"+sanitize(port))
	c.rawPath, c.jsonlPath = c.base+".raw", c.base+".jsonl"
	if err := os.MkdirAll(cfg.Dir, 0o700); err != nil {
		c.errText = fmt.Sprintf("创建采集目录失败: %v", err)
		logx.Warn("capture_init_failed", "dir", cfg.Dir, "detail", err.Error())
		return c
	}
	if err := c.openFilesLocked(); err != nil {
		c.errText = err.Error()
		logx.Warn("capture_init_failed", "dir", cfg.Dir, "detail", err.Error())
		return c
	}
	size := cfg.QueueSize
	if size <= 0 {
		size = 1024
	}
	c.queue = make(chan captureEvent, size)
	c.wg.Add(1)
	go c.writeLoop()
	logx.Info("capture_started", "session", sessionID, "port", port,
		"raw", c.rawPath, "jsonl", c.jsonlPath)
	return c
}

// openFilesLocked 要求调用方持有 c.mu（或尚在构造期）。
func (c *Capture) openFilesLocked() error {
	raw, err := os.OpenFile(c.rawPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("打开 raw 文件失败: %w", err)
	}
	jf, err := os.OpenFile(c.jsonlPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		_ = raw.Close()
		return fmt.Errorf("打开 jsonl 文件失败: %w", err)
	}
	c.raw, c.jsonl = raw, jf
	if st, e := raw.Stat(); e == nil {
		c.bytesWritten = st.Size()
	}
	return nil
}

// Enqueue 非阻塞投递；队列满或采集未启用时只计数，绝不阻塞调用方。
func (c *Capture) Enqueue(chunk []byte, lines []Line) {
	c.mu.Lock()
	if c.queue == nil || c.closed {
		c.mu.Unlock()
		if len(chunk) > 0 && c.errText == "" {
			c.dropped++
		}
		return
	}
	q := c.queue
	c.mu.Unlock()
	ev := captureEvent{chunk: append([]byte(nil), chunk...)}
	for _, ln := range lines {
		ev.lines = append(ev.lines, ln)
	}
	select {
	case q <- ev:
	default:
		c.mu.Lock()
		c.dropped++
		c.mu.Unlock()
	}
}

func (c *Capture) writeLoop() {
	defer c.wg.Done()
	for ev := range c.queue {
		c.writeEvent(ev)
	}
}

func (c *Capture) writeEvent(ev captureEvent) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.raw == nil || c.jsonl == nil {
		return
	}
	if c.cfg.MaxBytes > 0 && c.bytesWritten+int64(len(ev.chunk)) > c.cfg.MaxBytes {
		if err := c.rotateLocked(); err != nil {
			c.failLocked("轮转失败: " + err.Error())
			return
		}
	}
	if len(ev.chunk) > 0 {
		n, err := c.raw.Write(ev.chunk)
		c.bytesWritten += int64(n)
		if err != nil {
			c.failLocked("写 raw 失败: " + err.Error())
			return
		}
	}
	for _, ln := range ev.lines {
		b, err := json.Marshal(jsonlLine{
			Seq: ln.Seq, T: ln.T, Dir: ln.Dir, Len: len(ln.Raw), Text: ln.Text,
		})
		if err != nil {
			c.failLocked("序列化日志行失败: " + err.Error())
			return
		}
		b = append(b, '\n')
		if _, err := c.jsonl.Write(b); err != nil {
			c.failLocked("写 jsonl 失败: " + err.Error())
			return
		}
	}
}

func (c *Capture) rotateLocked() error {
	_ = c.raw.Close()
	_ = c.jsonl.Close()
	c.raw, c.jsonl = nil, nil
	keep := c.cfg.Retention
	if keep <= 0 {
		keep = 3
	}
	for i := keep - 1; i >= 1; i-- {
		for _, ext := range []string{".raw", ".jsonl"} {
			from := fmt.Sprintf("%s%s.%d", c.base, ext, i)
			to := fmt.Sprintf("%s%s.%d", c.base, ext, i+1)
			_ = os.Rename(from, to)
		}
	}
	for _, ext := range []string{".raw", ".jsonl"} {
		_ = os.Rename(c.base+ext, c.base+ext+".1")
	}
	c.bytesWritten = 0
	if err := c.openFilesLocked(); err != nil {
		return err
	}
	logx.Info("capture_rotated", "base", c.base)
	return nil
}

func (c *Capture) failLocked(detail string) {
	if c.errText == "" {
		c.errText = detail
		logx.Warn("capture_degraded", "base", c.base, "detail", detail)
	}
	if c.raw != nil {
		_ = c.raw.Close()
		c.raw = nil
	}
	if c.jsonl != nil {
		_ = c.jsonl.Close()
		c.jsonl = nil
	}
}

// Status 返回采集状态（只读快照）。
func (c *Capture) Status() (rawPath, jsonlPath, errText string, dropped, bytesWritten int64, enabled bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.rawPath, c.jsonlPath, c.errText, c.dropped, c.bytesWritten, c.queue != nil && !c.closed
}

// Close 排空队列并关闭文件；会话关闭后日志文件仍保留。
func (c *Capture) Close() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	q := c.queue
	c.mu.Unlock()
	if q != nil {
		close(q)
		c.wg.Wait()
	}
	c.mu.Lock()
	if c.raw != nil {
		_ = c.raw.Close()
		c.raw = nil
	}
	if c.jsonl != nil {
		_ = c.jsonl.Close()
		c.jsonl = nil
	}
	c.mu.Unlock()
}
