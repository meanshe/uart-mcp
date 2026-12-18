package uart

import (
	"regexp"
	"sync"
	"time"
)

// 数据方向。TX 也入日志，查询侧可按 dir 排除命令行回显。
const (
	DirRX = "rx"
	DirTX = "tx"
)

// 行化参数：半行超过该长度或静止超过该时长即强制成行。
const (
	maxPendingBytes = 65536
	flushIdleS      = 0.2
)

// Line 是追加日志里的一行。Seq 单调递增，查询不消费数据。
type Line struct {
	Seq  int64
	T    float64
	Dir  string
	Text string
	Raw  []byte
}

// Log 是会话级的 append-only 行日志。
// 所有到达与发出的字节都无条件登记，唯一游标是 Seq；
// 不存在「待消费缓冲」，因此发送与查询可以真正并行（双工）。
type Log struct {
	mu           sync.Mutex
	lines        []Line
	maxLines     int
	nextSeq      int64
	pendingRX    []byte
	pendingTX    []byte
	lastAppend   float64
	bytesRX      int64
	bytesTX      int64
	droppedLines int64
}

// NewLog 创建指定保留行数的日志。
func NewLog(maxLines int) *Log {
	if maxLines < 1 {
		maxLines = 4096
	}
	return &Log{maxLines: maxLines}
}

func nowS() float64 { return float64(time.Now().UnixNano()) / 1e9 }

// Append 行化并追加一批字节，返回本次新增的行（供落盘）。
// 行化按 \n 切分、剥掉行尾 \r；未终止的半行保留在 pending 里，
// 静止超过 flushIdleS 或超过 maxPendingBytes 时强制成行。
func (l *Log) Append(chunk []byte, dir string) []Line {
	if len(chunk) == 0 {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := nowS()
	if dir == DirTX {
		l.bytesTX += int64(len(chunk))
	} else {
		l.bytesRX += int64(len(chunk))
	}
	var out []Line
	// 上一批数据已静止，先把双方半行吐出来，避免跨批粘连。
	if l.lastAppend > 0 && now-l.lastAppend > flushIdleS {
		out = append(out, l.flushLocked()...)
	}
	l.lastAppend = now
	pending := &l.pendingRX
	if dir == DirTX {
		pending = &l.pendingTX
	}
	*pending = append(*pending, chunk...)
	for {
		i := -1
		for j, b := range *pending {
			if b == '\n' {
				i = j
				break
			}
		}
		if i < 0 {
			break
		}
		raw := append([]byte(nil), (*pending)[:i+1]...)
		*pending = append([]byte(nil), (*pending)[i+1:]...)
		out = append(out, l.newLineLocked(raw, dir, now))
	}
	if len(l.pendingRX) > maxPendingBytes {
		out = append(out, l.newLineLocked(l.pendingRX, DirRX, now))
		l.pendingRX = nil
	}
	if len(l.pendingTX) > maxPendingBytes {
		out = append(out, l.newLineLocked(l.pendingTX, DirTX, now))
		l.pendingTX = nil
	}
	l.appendLocked(out)
	return out
}

func (l *Log) newLineLocked(raw []byte, dir string, t float64) Line {
	l.nextSeq++
	text := string(raw)
	// 只用于展示，Raw 保留原始字节（含 \r\n 与 ANSI）。
	text = trimLineEnd(text)
	return Line{Seq: l.nextSeq, T: t, Dir: dir, Text: text, Raw: raw}
}

func trimLineEnd(s string) string {
	for len(s) > 0 && (s[len(s)-1] == '\n' || s[len(s)-1] == '\r') {
		s = s[:len(s)-1]
	}
	return s
}

// flushLocked 把双方残留半行强制成行；调用方持锁。
func (l *Log) flushLocked() []Line {
	now := nowS()
	var out []Line
	if len(l.pendingRX) > 0 {
		out = append(out, l.newLineLocked(l.pendingRX, DirRX, now))
		l.pendingRX = nil
	}
	if len(l.pendingTX) > 0 {
		out = append(out, l.newLineLocked(l.pendingTX, DirTX, now))
		l.pendingTX = nil
	}
	return out
}

func (l *Log) appendLocked(lines []Line) {
	for _, ln := range lines {
		l.lines = append(l.lines, ln)
	}
	if len(l.lines) > l.maxLines {
		cut := len(l.lines) - l.maxLines
		l.droppedLines += int64(cut)
		l.lines = append([]Line(nil), l.lines[cut:]...)
	}
}

// Flush 强制吐出残留半行，返回新增行（供落盘）。仅在会话关闭等确定性收尾时使用。
func (l *Log) Flush() []Line {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := l.flushLocked()
	l.appendLocked(out)
	return out
}

// FlushIdle 只在半行静止超过 flushIdleS 时吐出，返回新增行（供落盘）。
// 供查询侧长轮询使用：数据仍在分片到达时不切行，避免跨片关键词被拆散。
func (l *Log) FlushIdle() []Line {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.lastAppend <= 0 || nowS()-l.lastAppend < flushIdleS {
		return nil
	}
	if len(l.pendingRX) == 0 && len(l.pendingTX) == 0 {
		return nil
	}
	out := l.flushLocked()
	l.appendLocked(out)
	return out
}

// QuerySpec 是 uart_log 的过滤条件，条件之间为「与」关系。
type QuerySpec struct {
	SinceSeq int64
	Dir      string
	Pattern  *regexp.Regexp
	Invert   bool
	Context  int
	Tail     int
	Limit    int
	NoEcho   bool
}

// QueryResult 是查询结果与下一次可用的游标。
type QueryResult struct {
	Lines      []Line
	NextSeq    int64
	Candidates int
}

// Query 只读查询，绝不消费或清空日志。
func (l *Log) Query(q QuerySpec) QueryResult {
	l.mu.Lock()
	defer l.mu.Unlock()
	// no_echo：终端会回显整条命令行，用已登记的 TX 行文本精确排除，
	// 避免「规则是否已存在」这类判定被命令行本身骗过。
	echo := map[string]bool{}
	if q.NoEcho {
		for _, ln := range l.lines {
			if ln.Dir == DirTX {
				echo[ln.Text] = true
			}
		}
		// TX 命令行常常没有 \n，仍停在半行里；不把它算进回显集合，
		// 发送后立刻到达的命令行回显就会漏过排除。
		if len(l.pendingTX) > 0 {
			echo[trimLineEnd(string(l.pendingTX))] = true
		}
	}
	candidates := make([]Line, 0, len(l.lines))
	for _, ln := range l.lines {
		if q.SinceSeq > 0 && ln.Seq < q.SinceSeq {
			continue
		}
		if q.Dir != "" && ln.Dir != q.Dir {
			continue
		}
		if q.NoEcho && ln.Dir == DirRX && echo[ln.Text] {
			continue
		}
		candidates = append(candidates, ln)
	}
	if q.Tail > 0 && len(candidates) > q.Tail {
		candidates = candidates[len(candidates)-q.Tail:]
	}
	keep := make([]bool, len(candidates))
	if q.Pattern == nil {
		for i := range keep {
			keep[i] = true
		}
	} else {
		for i, ln := range candidates {
			hit := q.Pattern.MatchString(ln.Text)
			if q.Invert {
				hit = !hit
			}
			keep[i] = hit
		}
		if q.Context > 0 && !q.Invert {
			expanded := make([]bool, len(keep))
			for i, ok := range keep {
				if !ok {
					continue
				}
				lo, hi := i-q.Context, i+q.Context
				if lo < 0 {
					lo = 0
				}
				if hi >= len(expanded) {
					hi = len(expanded) - 1
				}
				for j := lo; j <= hi; j++ {
					expanded[j] = true
				}
			}
			keep = expanded
		}
	}
	out := make([]Line, 0, len(candidates))
	for i, ln := range candidates {
		if keep[i] {
			out = append(out, ln)
		}
	}
	if q.Limit > 0 && len(out) > q.Limit {
		out = out[len(out)-q.Limit:]
	}
	return QueryResult{Lines: out, NextSeq: l.nextSeq, Candidates: len(candidates)}
}

// LastSeq 返回当前最后一行序号。
func (l *Log) LastSeq() int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.nextSeq
}

// Stats 返回日志统计：(行数, 最后序号, 接收字节, 发送字节, 溢出丢弃行数, RX 半行, TX 半行)。
func (l *Log) Stats() (int, int64, int64, int64, int64, int, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.lines), l.nextSeq, l.bytesRX, l.bytesTX, l.droppedLines,
		len(l.pendingRX), len(l.pendingTX)
}
