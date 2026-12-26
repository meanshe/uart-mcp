# uart-mcp（源码仓）

ARM 板端串口调试的 MCP 服务。Go 实现，`CGO_ENABLED=0` 单文件静态二进制，目标机零运行时依赖。
支持 **stdio** 与 **Streamable HTTP** 两种传输。

> 技术规范（唯一事实来源）：[`../docs/spec.md`](../docs/spec.md)

---

## 1. 能力一览

| 能力 | 说明 |
|---|---|
| 设备枚举 | `uart_ports`，含 VID/PID、描述、占用状态，以及配置别名目录 `aliases[]` |
| 打开/关闭 | `uart_open` 用别名打开，返回同名 `session`；`uart_close` 显式释放；多路串口可并行 |
| 参数配置 | 端口、波特率、数据位、停止位、校验、流控；打开时指定或运行中修改 |
| 原始收发 | `uart_send` 纯写（text / hex）+ `uart_log` 按 seq 增量读 |
| 实时采集 | `uart_open` 自动落盘 `*.raw`（`tail -F`）与 `*.jsonl`（grep）；双工，发送与查询互不阻塞 |
| RS232 / RS485 | 双模式；RS485 半双工方向自动控制（Linux 内核 ioctl / Windows RTS 降级） |
| AT 指令 | 配置段预设、响应正则匹配、超时与重试、`+CME ERROR` 错误码提取、命名捕获 |
| 辅助 | `uart_sessions` / `uart_config` / `uart_log` / `uart_control` / `uart_devices` |

## 2. 快速开始

```bash
# 编译当前平台
make build            # 或 ./build.sh（会跑门禁并出 6 份 + 投放）

# 查看版本
./bin/uart_mcp version

# stdio 模式（MCP 客户端拉起；不带子命令默认 serve）
./bin/uart_mcp serve --config ./config/uart-mcp.conf --log-level info

# HTTP 模式
./bin/uart_mcp serve --http --addr 127.0.0.1:8767
```

客户端配置示例见 [`.mcp.json.example`](.mcp.json.example) 与 [`.mcp.json.http.example`](.mcp.json.http.example)。

## 3. CLI 参数

| 参数 | 作用域 | 默认 | 说明 |
|---|---|---|---|
| `--config` | 全局 | 依次尝试 3 个候选路径 | 配置文件路径 |
| `--log-level` | 全局 | 配置文件值 | debug / info / warn / error；非法值显式报错 |
| `--http` | serve | false | 使用 Streamable HTTP |
| `--addr` | serve | `127.0.0.1:8767` | HTTP 监听地址 |
| `--token-file` | serve | `~/.config/uart-mcp/token` | Bearer token 文件（0600），不存在时自动生成 |
| `--pid-file` | serve | 空 | 写 PID 文件 |
| `--log-file` | serve | 空 | 日志追加落盘（默认只写 stderr） |
| `--rpc-log` | serve | false | 落盘 JSON-RPC 2.0 原文（默认关闭；原文可能含凭据） |
| `--rpc-log-dir` | serve | 跟随运行日志目录 | 原文日志目录（0700 / 0600） |
| `--no-auth` | serve | false | 关闭鉴权，仅限隔离网络 |
| `--session-timeout` | serve | 0 | HTTP 侧会话空闲回收时间 |

子命令：`version`（`--short`）、`token`（`--show`）、`serve`。根命令不带子命令时默认 `serve`。

原文日志用法：`./bin/uart_mcp serve --rpc-log --rpc-log-dir ~/.uart-mcp/log`，之后 `grep '"name":"uart_send"' ~/.uart-mcp/log/jsonrpc.rx.jsonl`、`tail -F ~/.uart-mcp/log/jsonrpc.tx.jsonl`。

## 4. MCP 工具（10 个：8 核心 + 2 可选扩展）

| 工具 | 用途 | 关键参数 |
|---|---|---|
| `uart_ports` | 枚举串口设备与别名目录 | `include_busy`；返回 `aliases[]`（`description` / `present` / `active`） |
| `uart_open` | 打开串口建会话 | `port`（必填，推荐用别名）、可选参数覆盖别名段声明；`session` = 别名 |
| `uart_close` | 关闭会话 | `session`、`all` |
| `uart_sessions` | 列出会话 | `include_closed`、`limit` |
| `uart_config` | 查询/修改参数（含 RS485） | `session`（必填）+ 各参数（0/空表示不改） |
| `uart_send` | 发送数据（纯写不等待） | `session`、`text`/`hex`、`line_ending`；返回 `tx_seq` |
| `uart_control` | DTR/RTS 控制 | `session`、`line`、`action`、`value`、`duration_ms` |
| `uart_log` | 查询追加日志（唯一读入口） | `session`、`since_seq`、`pattern`、`follow_s`、`tail`、`context`、`no_echo`、`dir` |
| `uart_devices` | 列出配置别名目录（可选） | `action=list`；别名只在配置文件声明 |
| `uart_at_run` | 执行 AT 指令（可选） | `session`、`preset`/`cmd`、`expect`、`error_re`、`captures`、`timeout_ms`、`retries` |

**双工用法**：`uart_ports` 看 `aliases[].description` 选路 → `uart_open {port:"console"}` → `uart_send {session:"console"}` 返回 `tx_seq` → `uart_log {session:"console", since_seq: tx_seq+1, pattern, follow_s}` 读输出；人侧 `tail -F <capture_raw>` 并行观察，互不干扰。多个别名各跑一条链即多串口并行。

**每个工具的完整入参类型、默认值、枚举、返回字段与边界行为见 [`../docs/spec.md` §6](../docs/spec.md)。**

## 5. 配置

`config/uart-mcp.conf` 只声明要用的串口，一个 `[port.<别名>]` 段就是一路：

```ini
[port.console]
port = /dev/ttyUSB0
baudrate = 1500000
description = ARM 板卡调试串口，登录 console
```

端口名按平台改：Linux 用 `/dev/ttyUSB<N>`，Windows 用 `COM<N>`。

别名即会话 id，agent 按 `description` 选路；多个别名可同时打开。支持 `#` 行注释、`${VAR}` 展开与 `[at.preset.*]` 段。
优先级：**环境变量 > 配置文件 > 内置默认值**；全局高级项不写进文件，用同名环境变量覆盖（见 spec §4.3）。样例见
[`config/uart-mcp.conf.example`](config/uart-mcp.conf.example)。

> ⚠️ 解析器不剥行内注释，**值后面不要写 `# xxx`**。

## 6. 错误语义

- 成功：`isError=false`，SDK 自动填 `StructuredContent` 与 JSON 文本块。
- 失败：`isError=true` 文本块，格式固定五段：

```
<CODE>: <message>
提示：<hint>
原始错误：<detail>
会话：<session>
```

- Output 里平铺 `ok`（恒出现）、`code` / `message` / `hint`（失败时非空），**没有嵌套 error 对象**。
- 26 个业务错误码与触发条件见 spec §7。SDK 推断的 schema 默认 `additionalProperties=false`，未知字段会在进 handler 前被拒。

## 7. RS485 高危操作

| 项 | 说明 |
|---|---|
| Linux | `TIOCSRS485` ioctl，内核自动翻转 RTS/DE，`capability=full` |
| Windows | 用户态在 write 前后翻转 RTS，`capability=degraded`，**不保证微秒级精度** |
| 延时单位 | **毫秒**（与 `struct serial_rs485` 一致），默认 0 = 内核默认，不填猜测值 |
| 回滚 | 关 RS485 模式 → 复位 RTS → 关闭会话 → 以 RS232 重新打开；详见 spec §9.3 |
| 实测 | 调整时序必须用示波器抓 RTS/DE 与 TX 波形，附验收报告（spec §9.4） |

## 8. 构建与门禁

```bash
# 一键：门禁 + 6 份交叉编译 + 投放 + 3 条软链 + SHA256 校验
./build.sh

# 仅本地构建/测试
make build && make check && make race
```

门禁：`gofmt -l .` 为空、`go vet ./...`、`go test ./...`、`go test -race ./...`。
交叉编译参数集固定为 `编译规范.md §6.2`（`GOAMD64=v1` / `GOARM64=v8.0` / `GOARM=5,7` / `-buildmode=exe`），
**不使用**上游 ssh-mcp 的 4 平台参数集。

## 9. 测试分层

| 层 | 位置 | 覆盖 |
|---|---|---|
| 单元 | `internal/uart/uart_test.go` | hex 编解码、行尾、行化 / seq 游标 / no_echo、采集落盘、参数校验 |
| 单元 | `internal/at/at_test.go` | mock 后端的 OK / ERROR / `+CME ERROR: 3` / 超时 / 重试 / 捕获 / 预设 |
| 单元 | `internal/mcperrors/errors_test.go` | 26 码唯一性、五段渲染、截断 |
| 端到端 | `tests/integration_test.go` | SDK InMemoryTransport：10 工具注册、双工契约断言、成功/错误边界、负载校验、日志级别 |
| 端到端 | `tests/duplex_selfcheck_test.go` | `uart_send` 后按 `tx_seq+1` 抓跨 12B 分片的完整 RX 行、no_echo、follow_s、只读不消费 |
| 端到端 | `tests/tool_log_selfcheck_test.go` | 每次 `tools/call` 的交互日志留痕、白名单脱敏、与采集日志隔离 |
| 端到端 | `tests/rpc_log_selfcheck_test.go` | JSON-RPC 2.0 收发原文逐帧落盘、7B 分片组帧、与交互/采集日志隔离 |
| 单元 | `internal/mcp/rpclog_test.go` | 原文旁路的跨分片 / CRLF 组帧、空行跳过 |

全部自检**不依赖真实串口硬件**。

## 10. 安全边界

- stdout 在 stdio 模式下**绝不写日志**（只写 JSON-RPC 帧）；日志一律 stderr。
- `info` 只记元数据（session / port / 长度 / 耗时 / 错误码），`debug` 只追加白名单参数摘要；结构化运行日志绝不记 token / 凭据。
- 每次 `tools/call` 记一行 `tool_call`（info）；`debug` 的参数摘要走白名单，`text` / `hex` / 口令不落盘；交互日志在 `uart-mcp.log`，不进采集的 `*.jsonl`。
- `UART_MCP_RPC_LOG=1` / `--rpc-log` 才落 JSON-RPC 2.0 报文原文（`jsonrpc.rx.jsonl` / `jsonrpc.tx.jsonl`，完整不截断、不脱敏）；原文可能含口令，只在本地排障开启、用完删除，开启时打 `rpc_log_sensitive` warn。HTTP 模式不落原文并打 `rpc_log_http_unsupported` warn。
- 配置文件与日志**不含 token 明文**；token 文件权限 0600、父目录 0700。
- HTTP 默认只绑 `127.0.0.1`；`--no-auth` 会打 warn 日志。
- 包内 `.sh` 遵守 `编译规范.md §5.1`：UTF-8 无 BOM、纯 LF、`set -euo pipefail`、仅 bash+coreutils、0755。

## 11. 故障速查

| 现象 | 检查 |
|---|---|
| `PORT_BUSY` | 端口被本进程或外部占用；`uart_sessions` → `uart_close` |
| `INVALID_ARG` 非标准波特率 | 只用标准速率表（见 spec §1.2） |
| `RS485_UNSUPPORTED` / `degraded` | Windows 无内核 ioctl；需严格时序请换 Linux |
| `RS485_DIRECTION_FAILED` | 按 spec §9.3 回滚；检查内核 `CONFIG_SERIAL_8250_RS485` |
| `AT_TIMEOUT` | 增大 `timeout_ms`，或检查 `expect` 是否匹配设备响应 |
| `AT_RETRY_EXHAUSTED` | 检查设备在线、波特率、行尾（`crlf` vs `nl`） |
| MCP 握手无响应 | 确认 stdout 没有被日志/脚本污染；stdin 只能有一个读者 |
| 工具调用被 schema 拒绝 | SDK 默认 `additionalProperties=false`，只传契约里声明的字段 |

## 12. 本期非目标

不做 Modbus / 自定义二进制协议解析、base64 收发、非标准波特率 `BOTHER` 适配、预设持久化写回、
`--daemon` 后台化与 `stop` 子命令（HTTP 常驻由外部服务管理器托管）。详见 spec §1.2。
