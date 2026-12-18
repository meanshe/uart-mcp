package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPortSectionsAreAliasRegistry(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "uart-mcp.conf")
	body := "# 精简配置：只声明要用的串口\n" +
		"UART_MCP_LOG_LEVEL=warn\n" +
		"[port.console]\n" +
		"port = COM13\n" +
		"baudrate = 1500000\n" +
		"description = 板卡调试串口\n" +
		"[port.mcu]\n" +
		"device = /dev/ttyUSB0\n" +
		"baudrate = 115200\n" +
		"[port.broken]\n" +
		"description = 缺少 port 的段应被忽略\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	if c.Path != path {
		t.Fatalf("配置文件路径异常: %q", c.Path)
	}
	if len(c.Ports) != 2 {
		t.Fatalf("应有 2 个有效别名，实际 %d: %+v", len(c.Ports), c.Ports)
	}
	console := c.Ports["console"]
	if console.Port != "COM13" || console.Baudrate != 1500000 || console.Description != "板卡调试串口" {
		t.Fatalf("console 别名解析异常: %+v", console)
	}
	if c.Ports["mcu"].Port != "/dev/ttyUSB0" || c.Ports["mcu"].Baudrate != 115200 {
		t.Fatalf("mcu 别名解析异常: %+v", c.Ports["mcu"])
	}
	if c.LogLevel != "warn" {
		t.Fatalf("全局键仍应生效: %q", c.LogLevel)
	}
	// 未写在文件里的可调项仍走内置默认。
	if c.DefaultBaud != defBaud || c.MaxLogLines != defMaxLogLines || !c.CaptureEnabled {
		t.Fatal("内置默认被意外覆盖")
	}
}

func TestEnvOverridesPortDeclarationAndPathEmpty(t *testing.T) {
	t.Setenv("UART_MCP_LOG_LEVEL", "debug")
	c, err := Load(filepath.Join(t.TempDir(), "none.conf"))
	if err != nil {
		t.Fatalf("加载内置默认失败: %v", err)
	}
	if c.Path != "" || len(c.Ports) != 0 {
		t.Fatalf("无配置文件时应只有内置默认: path=%q ports=%+v", c.Path, c.Ports)
	}
	if c.LogLevel != "debug" {
		t.Fatalf("环境变量优先级异常: %q", c.LogLevel)
	}
	red := c.Redact()
	if red["port_count"] != 0 || red["config_file"] != "" {
		t.Fatalf("Redact 未反映别名目录: %+v", red)
	}
}
