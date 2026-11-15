package uart

import "bytes"

// 帧提取模式（与参考实现 framing.py 语义一致）。
const (
	WaitAny   = "any"   // 收到任何数据即成帧
	WaitLine  = "line"  // 到第一个 \n（含换行符）
	WaitUntil = "until" // 到指定分隔符（不含分隔符，分隔符被消费）
)

var validWaitModes = map[string]bool{WaitAny: true, WaitLine: true, WaitUntil: true}

// IsValidWaitMode 判断等待模式是否合法。
func IsValidWaitMode(m string) bool { return validWaitModes[m] }

// FindFrame 从 buf 中取出一帧。
// 返回 frame、剩余字节 rest、consumed（本次应从缓冲消费的总字节数）、found。
// 找不到完整帧时 found=false、frame=nil、consumed=0，缓冲不被消费。
func FindFrame(buf []byte, mode string, delim []byte) (frame, rest []byte, consumed int, found bool) {
	switch mode {
	case WaitAny:
		if len(buf) == 0 {
			return nil, buf, 0, false
		}
		return append([]byte(nil), buf...), nil, len(buf), true
	case WaitLine:
		i := bytes.IndexByte(buf, '\n')
		if i < 0 {
			return nil, buf, 0, false
		}
		n := i + 1
		return append([]byte(nil), buf[:n]...), append([]byte(nil), buf[n:]...), n, true
	case WaitUntil:
		if len(delim) == 0 {
			return nil, buf, 0, false
		}
		i := bytes.Index(buf, delim)
		if i < 0 {
			return nil, buf, 0, false
		}
		return append([]byte(nil), buf[:i]...), append([]byte(nil), buf[i+len(delim):]...), i + len(delim), true
	default:
		// 未知模式不猜测，按「未找到」处理。
		return nil, buf, 0, false
	}
}

// FindFrameAnywhere 是宽松版：until 找不到分隔符时把已有数据当作一帧返回。
func FindFrameAnywhere(buf []byte, mode string, delim []byte) (frame []byte, consumed int, found bool) {
	f, _, c, ok := FindFrame(buf, mode, delim)
	if ok {
		return f, c, true
	}
	if mode == WaitUntil && len(buf) > 0 {
		return append([]byte(nil), buf...), len(buf), true
	}
	return nil, 0, false
}
