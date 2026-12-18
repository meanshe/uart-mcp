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

// New 装配 MCP Server：注册 10 个工具（8 核心 + 2 可选扩展）并设置统一错误边界。
func New(rt *tools.Runtime) (*sdk.Server, error) {
	srv := sdk.NewServer(&sdk.Implementation{
		Name: ServerName, Version: ServerVersion,
	}, nil)

	register(srv, rt, "uart_ports",
		"列出本机可用串口与配置声明的别名目录 aliases[]（name/description/present/active）；description 是选择哪路串口的依据，别名同时是会话 id。",
		tools.PortsHandler, contracts.PortsInput{}, contracts.PortsOutput{})

	register(srv, rt, "uart_open",
		"打开一路串口并建立会话，同时自动开始实时采集落盘。port 用配置别名或物理端口名；会话 id 等于别名（或直接打开时的端口名），多个别名可同时打开、互不干扰。返回 capture_raw / capture_jsonl 路径。",
		tools.OpenHandler, contracts.OpenInput{}, contracts.OpenOutput{})

	register(srv, rt, "uart_close",
		"关闭一个串口会话并释放端口；session 填别名或物理端口名，all=true 关闭全部。关闭时自动恢复 RS485 / RTS 方向态。",
		tools.CloseHandler, contracts.CloseInput{}, contracts.CloseOutput{})

	register(srv, rt, "uart_sessions",
		"列出当前所有串口会话（每路一个别名），含状态、参数、收发字节数、序号与空闲时长。",
		tools.SessionsHandler, contracts.SessionsInput{}, contracts.SessionsOutput{})

	register(srv, rt, "uart_config",
		"查询或运行中修改串口参数（波特率/数据位/停止位/校验/流控/电气模式）与 RS485 方向控制参数。空参是纯查询，失败自动回滚到原参数。",
		tools.ConfigHandler, contracts.ConfigInput{}, contracts.ConfigOutput{})

	register(srv, rt, "uart_send",
		"向串口发送数据（文本 / 十六进制），纯写不等待响应；返回 tx_seq 作为日志游标，用 uart_log 读输出。",
		tools.SendHandler, contracts.SendInput{}, contracts.SendOutput{})

	register(srv, rt, "uart_control",
		"控制 DTR / RTS：查询、置位、复位、翻转、脉冲（用于复位目标板或进 bootloader）。",
		tools.ControlHandler, contracts.ControlInput{}, contracts.ControlOutput{})

	register(srv, rt, "uart_log",
		"查询串口追加日志：RE2 正则过滤、since_seq 增量读、tail/context/正则反选、no_echo 排除命令回显、follow_s 长轮询等新行；只读不消费。返回可用于 tail -F 的落盘路径。",
		tools.LogHandler, contracts.LogInput{}, contracts.LogOutput{})

	register(srv, rt, "uart_devices",
		"列出配置文件 [port.<别名>] 段声明的所有串口：别名、物理端口、用途说明、波特率、在位与会话状态，以及当前活动会话。别名只能通过配置文件声明。",
		tools.DevicesHandler, contracts.DevicesInput{}, contracts.DevicesOutput{})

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
