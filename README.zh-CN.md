# uart-mcp

> English: [README.md](README.md)

这是一个 ARM 板端串口工具的 MCP 服务，支持 stdio、streamable-http。

- **源码**：[`code/`](code/)（Go，`CGO_ENABLED=0` 单文件静态二进制）
- **技术规范（唯一事实来源）**：[`docs/spec.md`](docs/spec.md)
- **使用说明**：[`code/README.md`](code/README.md)
- **工具使用指南**：[`docs/examples/ssh.config.md`](docs/examples/ssh.config.md)（多串口别名选路、双工交互配方、落盘与过滤；含开通 SSH 的真机案例）
- **构建**：`cd code && ./build.sh`（门禁 + 6 平台交叉编译 + 投放）

功能范围：串口枚举与打开/关闭、配置别名与多串口并行、参数配置、文本/十六进制收发、实时采集落盘与正则过滤、
RS232 与 RS485 双模式、AT 指令预设与响应解析。交互模型为双工：发送纯写、日志按 seq 增量读；别名即会话 id。

安装态产物投放到 `arm-devtool` 仓库的
`arm-devtool/tools/mcp/packages/uart-mcp/`，
接入规范见该仓库的 `编译规范.md`。
