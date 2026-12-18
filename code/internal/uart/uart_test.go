package uart

import (
	"os"
	"path/filepath"
	"regexp"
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

func TestLogAppendAndQuery(t *testing.T) {
	l := NewLog(100)
	l.Append([]byte("line1\nline"), DirRX)
	l.Append([]byte("2\n"), DirRX)
	res := l.Query(QuerySpec{Dir: DirRX})
	if len(res.Lines) != 2 || res.Lines[0].Text != "line1" || res.Lines[1].Text != "line2" {
		t.Fatalf("跨片行化异常: %+v", res.Lines)
	}
	if res.NextSeq != 2 || res.Lines[0].Seq != 1 || res.Lines[1].Seq != 2 {
		t.Fatalf("序号异常: next=%d first=%d last=%d", res.NextSeq, res.Lines[0].Seq, res.Lines[1].Seq)
	}
	inc := l.Query(QuerySpec{SinceSeq: 2, Dir: DirRX})
	if len(inc.Lines) != 1 || inc.Lines[0].Text != "line2" {
		t.Fatalf("增量游标异常: %+v", inc.Lines)
	}
	if len(l.Query(QuerySpec{Dir: DirRX}).Lines) != 2 {
		t.Fatal("只读查询不应消费日志")
	}
}

func TestLogPatternAndNoEcho(t *testing.T) {
	l := NewLog(100)
	l.Append([]byte("uname -a\r"), DirTX)
	l.Flush()
	l.Append([]byte("uname -a\r\nLinux board 6.1\r\n"), DirRX)
	all := l.Query(QuerySpec{Dir: DirRX})
	if len(all.Lines) != 2 {
		t.Fatalf("应有回显行与输出行: %+v", all.Lines)
	}
	clean := l.Query(QuerySpec{Dir: DirRX, NoEcho: true})
	if len(clean.Lines) != 1 || clean.Lines[0].Text != "Linux board 6.1" {
		t.Fatalf("no_echo 未排除命令行回显: %+v", clean.Lines)
	}
	hit := l.Query(QuerySpec{Dir: DirRX, Pattern: regexp.MustCompile("Linux board"), NoEcho: true})
	if len(hit.Lines) != 1 {
		t.Fatalf("正则过滤异常: %+v", hit.Lines)
	}
	ctx := l.Query(QuerySpec{Pattern: regexp.MustCompile("Linux board"), Context: 1})
	if len(ctx.Lines) != 2 || ctx.Lines[0].Seq != 2 || ctx.Lines[1].Seq != 3 {
		t.Fatalf("context 应带出命中行的前一行: %+v", ctx.Lines)
	}
}

func TestCaptureFiles(t *testing.T) {
	dir := t.TempDir()
	c := NewCapture(CaptureConfig{
		Enabled: true, Dir: dir, MaxBytes: 1 << 20, Retention: 2, QueueSize: 16,
	}, "s1", "COM13")
	defer c.Close()
	l := NewLog(100)
	chunk := []byte("hello\n")
	c.Enqueue(chunk, l.Append(chunk, DirRX))
	c.Close()
	rawPath, jsonlPath, errText, dropped, _, _ := c.Status()
	if errText != "" || dropped != 0 {
		t.Fatalf("采集降级: err=%s dropped=%d", errText, dropped)
	}
	if rawPath == "" || jsonlPath == "" {
		t.Fatal("未返回落盘路径")
	}
	raw, err := os.ReadFile(rawPath)
	if err != nil || string(raw) != "hello\n" {
		t.Fatalf("raw 内容异常: %q %v", raw, err)
	}
	jf, err := os.ReadFile(jsonlPath)
	if err != nil || !strings.Contains(string(jf), `"text":"hello"`) {
		t.Fatalf("jsonl 内容异常: %q %v", jf, err)
	}
	_ = filepath.Base(rawPath)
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
