# uart-mcp

这是一个 ARM 板端串口工具的 MCP 服务，支持 stdio、streamable-http。

- **源码**：[`code/`](code/)（Go，`CGO_ENABLED=0` 单文件静态二进制）
- **技术规范（唯一事实来源）**：[`docs/spec.md`](docs/spec.md)
- **使用说明**：[`code/README.md`](code/README.md)
- **工具使用指南**：[`docs/examples/ssh.config.md`](docs/examples/ssh.config.md)（工具选用、串口 console 交互配方；含开通 SSH 的真机案例）
- **构建**：`cd code && ./build.sh`（门禁 + 6 平台交叉编译 + 投放）

功能范围：串口枚举与打开/关闭、串口参数配置、十六进制/文本原始数据收发、
RS232 与 RS485 双模式（RS485 半双工方向自动控制）、AT 指令模板预设与响应解析。

安装态产物投放在
`E:\meanshe\arm-devtool-mcp\arm-devtool\tools\mcp\packages\uart-mcp\`，
接入规范见该仓库的 `编译规范.md`。
