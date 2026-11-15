// Package mcp 是本项目唯一 import MCP SDK 的文件。
//
// 业务层 internal/tools 与能力层 internal/uart / internal/at 完全不依赖 SDK，
// SDK 代际变化只影响这里。
package mcp

import (
	"context"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/meanshe/uart-mcp/internal/contracts"
	"github.com/meanshe/uart-mcp/internal/mcperrors"
	"github.com/meanshe/uart-mcp/internal/tools"
	"github.com/meanshe/uart-mcp/internal/version"
)

const ServerName = "uart-mcp"

// ServerVersion 与命令行 `uart_mcp version` 共用同一份来源。
var ServerVersion = version.Version

// StdioTransport 是 SDK 的 stdio 传输，供 CLI 装配时引用。
type StdioTransport = sdk.StdioTransport

// New 装配 MCP Server：注册 13 个工具并设置统一错误边界。
func New(rt *tools.Runtime) (*sdk.Server, error) {
	srv := sdk.NewServer(&sdk.Implementation{
		Name: ServerName, Version: ServerVersion,
	}, nil)

	register(srv, rt, "uart_ports",
		"列出本机可用串口：设备名、描述、硬件 ID、VID/PID、是否被占用。",
		tools.PortsHandler, contracts.PortsInput{}, contracts.PortsOutput{})

	register(srv, rt, "uart_open",
		"打开一个串口并建立会话。可用物理端口名（如 COM3 / /dev/ttyUSB0）或登记别名；返回 session 供后续工具使用。",
		tools.OpenHandler, contracts.OpenInput{}, contracts.OpenOutput{})

	register(srv, rt, "uart_close",
		"关闭一个串口会话并释放端口；all=true 关闭全部。关闭时自动恢复 RS485 / RTS 方向态。",
		tools.CloseHandler, contracts.CloseInput{}, contracts.CloseOutput{})

	register(srv, rt, "uart_sessions",
		"列出当前所有串口会话，含状态、参数、收发字节数、序号与空闲时长。",
		tools.SessionsHandler, contracts.SessionsInput{}, contracts.SessionsOutput{})

	register(srv, rt, "uart_config",
		"查询或运行中修改串口参数（波特率/数据位/停止位/校验/流控/电气模式）。修改前 drain 缓冲，失败自动回滚到原参数。",
		tools.ConfigHandler, contracts.ConfigInput{}, contracts.ConfigOutput{})

	register(srv, rt, "uart_send",
		"向串口发送数据（文本 / 十六进制），可按 any/line/until 等待响应。无响应 timed_out=true 不是错误。",
		tools.SendHandler, contracts.SendInput{}, contracts.SendOutput{})

	register(srv, rt, "uart_read",
		"读取串口数据（取走并清空缓冲）。可等待指定时长，支持 text/hex 输出。无数据不是错误。",
		tools.ReadHandler, contracts.ReadInput{}, contracts.ReadOutput{})

	register(srv, rt, "uart_control",
		"控制 DTR / RTS：查询、置位、复位、翻转、脉冲（用于复位目标板或进 bootloader）。",
		tools.ControlHandler, contracts.ControlInput{}, contracts.ControlOutput{})

	register(srv, rt, "uart_log",
		"查询接收记录（只读，不清空缓冲）。支持时间窗、序号、条数上限与 grep 过滤。",
		tools.LogHandler, contracts.LogInput{}, contracts.LogOutput{})

	register(srv, rt, "uart_devices",
		"端口登记：列出别名登记项，或原子覆盖写入登记文件（别名 → 物理端口 + 默认参数）。",
		tools.DevicesHandler, contracts.DevicesInput{}, contracts.DevicesOutput{})

	register(srv, rt, "uart_rs485_config",
		"查询或设置 RS232/RS485 电气模式与半双工方向自动控制参数。Linux 用内核 TIOCSRS485，Windows 降级为用户态 RTS 翻转；失败自动回滚到 RS232。",
		tools.RS485Handler, contracts.RS485Input{}, contracts.RS485Output{})

	register(srv, rt, "uart_at_presets",
		"AT 指令模板/预设管理：list / get / register。register 仅进程内有效，不写盘。",
		tools.ATPresetsHandler, contracts.ATPresetsInput{}, contracts.ATPresetsOutput{})

	register(srv, rt, "uart_at_run",
		"同步执行 AT 指令：发送 → 等待匹配 → 重试 → 解析。超时与重试耗尽是正常结果（isError=false），返回 error_code、captures、attempts 等。",
		tools.ATRunHandler, contracts.ATRunInput{}, contracts.ATRunOutput{})

	return srv, nil
}

// register 是唯一调用 sdk.AddTool 的地方，把纯业务 Handler 包成 SDK Handler。
func register[In any, Out any](
	srv *sdk.Server,
	rt *tools.Runtime,
	name, desc string,
	h tools.Handler[In, Out],
	in In,
	out Out,
) {
	sdk.AddTool(srv, &sdk.Tool{Name: name, Description: desc},
		func(ctx context.Context, req *sdk.CallToolRequest, input In) (*sdk.CallToolResult, Out, error) {
			o, err := h(ctx, rt, input)
			if err != nil {
				// SDK 把 err 转成 IsError=true 文本块；错误五要素都在 err.Error() 里。
				// 注意：此时 SDK 不填 StructuredContent，故 Output 里的
				// ok/code/message/hint 只是给未来切结构化用的第二通道。
				return nil, o, err
			}
			return nil, o, nil
		})
}

// DescribeError 把任意错误渲染为带五要素的业务错误，供框架层与测试断言复用。
func DescribeError(err error) *mcperrors.Error { return mcperrors.From(err) }
