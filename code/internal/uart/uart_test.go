package uart

import (
	"strings"
	"testing"
)

func TestParseHex(t *testing.T) {
	cases := []struct {
		in   string
		want string
		bad  bool
	}{
		{"A0B1", "a0b1", false},
		{"a0 b1 02", "a0b102", false},
		{"0xA0 0xB1", "a0b1", false},
		{"A0-B1_02,FF", "a0b102ff", false},
		{"A0B", "", true},
		{"ZZ", "", true},
		{"", "", true},
	}
	for _, c := range cases {
		got, err := ParseHex(c.in)
		if c.bad {
			if err == nil {
				t.Errorf("ParseHex(%q) 期望报错，实际返回 %x", c.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseHex(%q) 意外报错: %v", c.in, err)
			continue
		}
		if HexString(got) != c.want {
			t.Errorf("ParseHex(%q) = %s, 期望 %s", c.in, HexString(got), c.want)
		}
	}
}

func TestLineEnding(t *testing.T) {
	cases := map[string]string{
		"": "", "none": "", "nl": "0a", "lf": "0a", "cr": "0d", "crlf": "0d0a",
	}
	for spec, want := range cases {
		got, err := LineEnding(spec)
		if err != nil {
			t.Fatalf("LineEnding(%q) 报错: %v", spec, err)
		}
		if HexString(got) != want {
			t.Errorf("LineEnding(%q) = %s, 期望 %s", spec, HexString(got), want)
		}
	}
}

func TestFindFrame(t *testing.T) {
	buf := []byte("line1\nline2\n")
	f, rest, consumed, ok := FindFrame(buf, WaitLine, nil)
	if !ok || string(f) != "line1\n" || string(rest) != "line2\n" || consumed != 6 {
		t.Fatalf("line 模式异常: f=%q rest=%q consumed=%d ok=%v", f, rest, consumed, ok)
	}
	f, _, consumed, ok = FindFrame(buf, WaitAny, nil)
	if !ok || len(f) != len(buf) || consumed != len(buf) {
		t.Fatalf("any 模式异常: f=%q consumed=%d", f, consumed)
	}
	data := []byte("ABC<END>TAIL")
	f, rest, consumed, ok = FindFrame(data, WaitUntil, []byte("<END>"))
	if !ok || string(f) != "ABC" || string(rest) != "TAIL" || consumed != len("<END>")+3 {
		t.Fatalf("until 模式异常: f=%q rest=%q consumed=%d ok=%v", f, rest, consumed, ok)
	}
	_, _, _, ok = FindFrame([]byte("ABC"), WaitUntil, []byte("Z"))
	if ok {
		t.Fatal("until 未找到分隔符时不应成帧")
	}
}

func TestBuffer(t *testing.T) {
	b := NewBuffer(8)
	b.Append([]byte("12345"))
	b.Append([]byte("67890"))
	buffered, dropped, records, lastSeq, bytesRX := b.Stats()
	if buffered != 8 || dropped != 2 || records != 2 || lastSeq != 2 || bytesRX != 10 {
		t.Fatalf("环形缓冲统计异常: buffered=%d dropped=%d records=%d seq=%d rx=%d",
			buffered, dropped, records, lastSeq, bytesRX)
	}
	got := b.Take(3)
	if string(got) != "345" {
		t.Fatalf("Take(3) = %q, 期望 345（超出容量应丢最旧）", got)
	}
	recs, first, last := b.Query(0, 0, 0, 0, -1, "")
	if len(recs) != 2 || *first != 1 || *last != 2 {
		t.Fatalf("Query 异常: %d 条, first=%v last=%v", len(recs), first, last)
	}
	b.Clear()
	if buffered, _, _, _, _ := b.Stats(); buffered != 0 {
		t.Fatalf("Clear 后仍有 %d 字节", buffered)
	}
}

func TestSettingsNormalize(t *testing.T) {
	s := Settings{}
	if err := s.Normalize(); err != nil {
		t.Fatalf("默认参数应通过校验: %v", err)
	}
	if s.Baudrate != 115200 || s.Bytesize != 8 || s.Parity != "N" || s.Stopbits != 1 || s.Mode != ModeRS232 {
		t.Fatalf("默认值填充异常: %+v", s)
	}
	bad := []Settings{
		{Baudrate: 12345},
		{Baudrate: 115200, Bytesize: 9},
		{Baudrate: 115200, Bytesize: 8, Parity: "X"},
		{Baudrate: 115200, Bytesize: 8, Stopbits: 3},
		{Baudrate: 115200, Bytesize: 8, FlowControl: "bogus"},
		{Baudrate: 115200, Bytesize: 8, Mode: "can"},
	}
	for _, b := range bad {
		if err := b.Normalize(); err == nil {
			t.Errorf("非法参数应报错: %+v", b)
		}
	}
}

func TestSettingsNormalizeHighBaud(t *testing.T) {
	s := Settings{Baudrate: 1500000}
	if err := s.Normalize(); err != nil {
		t.Fatalf("1500000 应通过校验: %v", err)
	}
	if s.Bytesize != 8 || s.Parity != "N" || s.Stopbits != 1 || s.FlowControl != "none" {
		t.Fatalf("高波特率下默认值填充异常: %+v", s)
	}
	bad := Settings{Baudrate: 3000000}
	if err := bad.Normalize(); err == nil {
		t.Fatal("速率表之外的波特率仍应被拒绝")
	}
}

func TestDecodeText(t *testing.T) {
	txt, err := DecodeText([]byte("hello"), "utf-8", "replace")
	if err != nil || txt != "hello" {
		t.Fatalf("DecodeText 异常: %q %v", txt, err)
	}
	if _, err := DecodeText([]byte{0xff}, "utf-8", "strict"); err == nil {
		t.Fatal("strict 模式下非法 UTF-8 应报错")
	}
	txt, _ = DecodeText([]byte{0x41, 0xff, 0x42}, "utf-8", "ignore")
	if !strings.Contains(txt, "AB") {
		t.Fatalf("ignore 模式异常: %q", txt)
	}
}
