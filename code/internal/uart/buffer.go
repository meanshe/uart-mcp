package uart

import (
	"bytes"
	"sync"
	"time"
)

// Record 是一条接收记录。
type Record struct {
	Seq  int64
	T    float64
	Data []byte
}

// Buffer 是会话的接收缓冲：data 为「待消费字节」（环形，超出丢最旧），
// history 为「只读回看记录」（uart_log 用，不清空 data）。
type Buffer struct {
	mu         sync.Mutex
	data       []byte
	capacity   int
	history    []Record
	maxHistory int
	nextSeq    int64
	dropped    int64
	bytesRX    int64
}

// NewBuffer 创建指定容量的缓冲。
func NewBuffer(capacity int) *Buffer {
	if capacity < 1 {
		capacity = 1
	}
	return &Buffer{capacity: capacity, maxHistory: 4096}
}

// Append 写入一批接收到的数据。
func (b *Buffer) Append(chunk []byte) {
	if len(chunk) == 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.bytesRX += int64(len(chunk))
	b.nextSeq++
	b.history = append(b.history, Record{
		Seq: b.nextSeq, T: float64(time.Now().UnixNano()) / 1e9,
		Data: append([]byte(nil), chunk...),
	})
	if len(b.history) > b.maxHistory {
		b.history = b.history[len(b.history)-b.maxHistory:]
	}
	b.data = append(b.data, chunk...)
	if len(b.data) > b.capacity {
		cut := len(b.data) - b.capacity
		b.dropped += int64(cut)
		b.data = append([]byte(nil), b.data[cut:]...)
	}
}

// Peek 返回当前待消费字节的副本。
func (b *Buffer) Peek() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]byte(nil), b.data...)
}

// Take 取走前 n 字节（n > 现有长度时取全部）。
func (b *Buffer) Take(n int) []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	if n > len(b.data) {
		n = len(b.data)
	}
	out := append([]byte(nil), b.data[:n]...)
	b.data = append([]byte(nil), b.data[n:]...)
	return out
}

// TakeAll 取走并清空待消费缓冲。
func (b *Buffer) TakeAll() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := append([]byte(nil), b.data...)
	b.data = nil
	return out
}

// Clear 清空待消费缓冲（不影响 history）。
func (b *Buffer) Clear() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.data = nil
}

// Stats 返回缓冲统计。
func (b *Buffer) Stats() (buffered int, dropped int64, records int, lastSeq int64, bytesRX int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.data), b.dropped, len(b.history), b.nextSeq, b.bytesRX
}

// Query 按条件过滤 history（条件之间为「与」关系），返回记录副本。
func (b *Buffer) Query(sinceS, untilS float64, fromSeq int64, count, maxRecords int, grep string) ([]Record, *int64, *int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	gb := []byte(grep)
	out := make([]Record, 0, len(b.history))
	for _, r := range b.history {
		if sinceS > 0 && r.T < sinceS {
			continue
		}
		if untilS > 0 && r.T > untilS {
			continue
		}
		if fromSeq > 0 && r.Seq < fromSeq {
			continue
		}
		if len(gb) > 0 && !bytes.Contains(r.Data, gb) {
			continue
		}
		out = append(out, Record{Seq: r.Seq, T: r.T, Data: append([]byte(nil), r.Data...)})
	}
	if count > 0 && len(out) > count {
		out = out[len(out)-count:]
	}
	if maxRecords >= 0 && len(out) > maxRecords {
		if maxRecords == 0 {
			out = out[:0]
		} else {
			out = out[len(out)-maxRecords:]
		}
	}
	var first, last *int64
	if len(out) > 0 {
		f, l := out[0].Seq, out[len(out)-1].Seq
		first, last = &f, &l
	}
	return out, first, last
}

// JoinRecords 把记录拼接成原始字节流。
func JoinRecords(records []Record) []byte {
	n := 0
	for _, r := range records {
		n += len(r.Data)
	}
	out := make([]byte, 0, n)
	for _, r := range records {
		out = append(out, r.Data...)
	}
	return out
}

// RecordMeta 把记录转成元数据切片（供 contracts.RecordInfo 使用）。
func RecordMeta(records []Record) (seqs []int64, ts []float64, lens []int) {
	for _, r := range records {
		seqs = append(seqs, r.Seq)
		ts = append(ts, r.T)
		lens = append(lens, len(r.Data))
	}
	return
}
