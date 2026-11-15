package uart

import (
	"encoding/hex"
	"fmt"
	"strings"
	"unicode/utf8"
)

// ParseHex 把十六进制串解析为字节。容忍空格、0x/0X 前缀、短横线与大小写。
// 奇数长度或非法字符返回明确错误，供上层包装成 INVALID_ARG。
func ParseHex(s string) ([]byte, error) {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '-' || r == '_' || r == ',':
			continue
		case r == 'x' || r == 'X':
			// 0x 前缀里的 x，仅在紧跟 0 时跳过
			if b.Len() > 0 && b.String()[b.Len()-1] == '0' {
				tmp := b.String()
				b.Reset()
				b.WriteString(tmp[:len(tmp)-1])
				continue
			}
			return nil, fmt.Errorf("十六进制串含非法字符 %q", r)
		default:
			b.WriteRune(r)
		}
	}
	clean := b.String()
	if clean == "" {
		return nil, fmt.Errorf("十六进制串为空")
	}
	if len(clean)%2 != 0 {
		return nil, fmt.Errorf("十六进制串长度为奇数（%d 个字符），必须成对", len(clean))
	}
	out, err := hex.DecodeString(clean)
	if err != nil {
		return nil, fmt.Errorf("十六进制串解析失败: %w", err)
	}
	return out, nil
}

// HexString 把字节编码为小写连续十六进制串。
func HexString(b []byte) string { return hex.EncodeToString(b) }

// LineEnding 把命名行尾或字面串编码为字节。
// none→""、nl/lf→\n、cr→\r、crlf→\r\n；其它值按字面使用（支持 \r \n \t 转义）。
func LineEnding(spec string) ([]byte, error) {
	switch strings.ToLower(strings.TrimSpace(spec)) {
	case "", "none":
		return nil, nil
	case "nl", "lf":
		return []byte{'\n'}, nil
	case "cr":
		return []byte{'\r'}, nil
	case "crlf":
		return []byte{'\r', '\n'}, nil
	}
	s := strings.ReplaceAll(spec, `\r`, "\r")
	s = strings.ReplaceAll(s, `\n`, "\n")
	s = strings.ReplaceAll(s, `\t`, "\t")
	s = strings.ReplaceAll(s, `\0`, "\x00")
	return []byte(s), nil
}

// EncodePayload 生成「原始负载」与「实际写出字节」。
// text / hex 二选一，优先级 text > hex（与参考实现一致）。
func EncodePayload(text, hexStr, encoding, lineEnding string) (payload, wire []byte, err error) {
	if text == "" && strings.TrimSpace(hexStr) == "" {
		return nil, nil, fmt.Errorf("缺少要发送的数据：text / hex 二选一")
	}
	if text != "" {
		payload, err = EncodeText(text, encoding)
		if err != nil {
			return nil, nil, err
		}
	} else {
		payload, err = ParseHex(hexStr)
		if err != nil {
			return nil, nil, err
		}
	}
	ending, err := LineEnding(lineEnding)
	if err != nil {
		return nil, nil, err
	}
	wire = make([]byte, 0, len(payload)+len(ending))
	wire = append(wire, payload...)
	wire = append(wire, ending...)
	return payload, wire, nil
}

// EncodeText 按编码把字符串编码为字节。
// 支持 utf-8 / ascii / latin-1；其它编码明确报错，避免静默错编。
func EncodeText(s, encoding string) ([]byte, error) {
	switch strings.ToLower(strings.TrimSpace(encoding)) {
	case "", "utf-8", "utf8":
		return []byte(s), nil
	case "ascii":
		out := make([]byte, 0, len(s))
		for _, r := range s {
			if r > 127 {
				return nil, fmt.Errorf("ascii 编码无法表示字符 %q", r)
			}
			out = append(out, byte(r))
		}
		return out, nil
	case "latin-1", "latin1", "iso-8859-1":
		out := make([]byte, 0, len(s))
		for _, r := range s {
			if r > 255 {
				return nil, fmt.Errorf("latin-1 编码无法表示字符 %q", r)
			}
			out = append(out, byte(r))
		}
		return out, nil
	default:
		return nil, fmt.Errorf("不支持的文本编码 %q：可用 utf-8 / ascii / latin-1", encoding)
	}
}

// DecodeText 按编码与错误处理策略把字节解码为文本。
// errors: replace / ignore / strict。
func DecodeText(b []byte, encoding, errMode string) (string, error) {
	mode := strings.ToLower(strings.TrimSpace(errMode))
	if mode == "" {
		mode = "replace"
	}
	switch mode {
	case "replace", "ignore", "strict":
	default:
		return "", fmt.Errorf("errors=%q 非法，只能是 replace / ignore / strict", errMode)
	}
	switch strings.ToLower(strings.TrimSpace(encoding)) {
	case "", "utf-8", "utf8":
		if utf8.Valid(b) {
			return string(b), nil
		}
		if mode == "strict" {
			return "", fmt.Errorf("字节流不是合法 UTF-8（strict）")
		}
		if mode == "ignore" {
			var sb strings.Builder
			for i := 0; i < len(b); {
				r, size := utf8.DecodeRune(b[i:])
				if r == utf8.RuneError && size == 1 {
					i++
					continue
				}
				sb.WriteRune(r)
				i += size
			}
			return sb.String(), nil
		}
		return strings.ToValidUTF8(string(b), "\uFFFD"), nil
	case "ascii":
		var sb strings.Builder
		for _, c := range b {
			if c < 128 {
				sb.WriteByte(c)
			} else if mode == "strict" {
				return "", fmt.Errorf("字节 0x%02x 超出 ascii 范围（strict）", c)
			} else if mode == "replace" {
				sb.WriteString("\uFFFD")
			}
		}
		return sb.String(), nil
	case "latin-1", "latin1", "iso-8859-1":
		runes := make([]rune, 0, len(b))
		for _, c := range b {
			runes = append(runes, rune(c))
		}
		return string(runes), nil
	default:
		return "", fmt.Errorf("不支持的文本编码 %q：可用 utf-8 / ascii / latin-1", encoding)
	}
}

// DecodeOutput 按输出模式生成 text / hex 两栏。
// 参考实现里解码失败会落到兜底异常，这里返回明确错误由上层包装为 INVALID_ARG。
func DecodeOutput(raw []byte, mode, encoding, errMode string) (text, hexOut string, err error) {
	if mode == "hex" {
		return "", HexString(raw), nil
	}
	text, err = DecodeText(raw, encoding, errMode)
	if err != nil {
		return "", HexString(raw), err
	}
	return text, "", nil
}

// ParseUntil 解析 until 分隔符：0x 前缀按十六进制，单字符按 latin-1，其余按 UTF-8。
func ParseUntil(s string) ([]byte, error) {
	if s == "" {
		return nil, fmt.Errorf("until 不能为空（wait_mode=until 时必须给分隔符）")
	}
	if strings.HasPrefix(strings.ToLower(s), "0x") {
		return ParseHex(s)
	}
	if len([]rune(s)) == 1 {
		r := []rune(s)[0]
		if r > 255 {
			return nil, fmt.Errorf("until=%q 不是单字节字符", s)
		}
		return []byte{byte(r)}, nil
	}
	return []byte(s), nil
}
