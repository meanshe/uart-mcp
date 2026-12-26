# uart-mcp 技术规范（Spec）

> 版本 v3.1 ｜ 2026-12-19 ｜ 状态：多串口别名 + 双工采集模型已实现
> v3.1 变更：新增默认关闭的 JSON-RPC 2.0 原文日志（`jsonrpc.rx.jsonl` / `jsonrpc.tx.jsonl`），与脱敏交互日志、串口采集日志三通道分离。
> v3.0 变更：配置精简为 `[port.<别名>]` 端口声明；别名即会话 id，agent 按 description 选串口；修复带前缀配置键被忽略的缺陷。
> v2.0 变更：工具 13 → 10（8 核心 + 2 可选扩展）；取消消费型读，改为追加日志 + seq 游标；串口数据实时落盘。
> 本文件是 uart-mcp 的**唯一事实来源**：目录结构、MCP 工具契约、错误码、配置字段、构建矩阵与验收口径均以本文为准。

**变量约定**（公开仓库不写死任何机器的路径、网段或账户）：`{{REPO_ROOT}}` = 本源码仓根目录；`{{SRC_REPO}}` = `{{REPO_ROOT}}/code`；`{{INSTALL_ROOT}}` = 投放宿主 `arm-devtool` 仓库根目录；`{{REF_ROOT}}` = 参考实现所在目录；`{{SERIAL_PORT}}` / `{{BAUDRATE}}` / `{{SERIAL_USER}}` / `{{SERIAL_PASSWORD}}` / `{{BOARD_DISTRO}}` 分别代表现场串口设备、波特率、登录账户、口令与板卡发行版。shell 命令中的 `$VAR` 与构建脚本的 `REPO` / `VERSION` 为运行时环境变量。完整取值表见 `docs/examples/ssh.config.md` §0。

---

## 0. 决策记录（grill-me 设计树收敛结果）

| 编号 | 决策 | 结论 |
|---|---|---|
| Q1 | 交付闸门 | A：本 spec 为活文档，设计树走空并确认共识后才写实现 |
| Q2 | 源码/产物根目录 | A：源码在 `{{SRC_REPO}}`；`{{INSTALL_ROOT}}/arm-devtool/tools/mcp/packages/uart-mcp` 只放二进制、运行期脚本、配置与文档副本 |
| Q3 | 「单个二进制」 | A：每个平台各一份**单文件自包含静态二进制**，共 6 份，主交付 win-amd64 |
| Q4 | 契约基准 | C：错误体系沿用 Go 版 ssh-mcp，串口工具命名沿用 serial-mcp 风格改为 `uart_*` |
| Q5 | 会话模型 | A：多 `session_id` + 独立 `uart_config` 支持运行中改参数 |
| Q6 | RS485 | A：Linux `TIOCSRS485` ioctl / Windows RTS 软件翻转降级 + 回滚方案 + 实测要求 |
| Q7 | AT 预设 | D：`.conf` 内预设 + 运行时临时注册，不落盘 |
| Q8 | AT 执行 | A：同步 `uart_at_run`；超时与重试耗尽是**正常结果**，不是异常 |
| Q9 | 配置/日志/传输/验收 | 全按推荐：`.conf`、stderr 分级、stdio 默认 + HTTP Bearer、mock self-test |
| Q10 | `targets.json` 与打包 | 按推荐「是」执行（用户未单独作答，按默认推荐落地，可撤回） |
| Q11 | 交互模型（v2.0） | 放弃请求-响应 RPC 伪装：采集旁路 + 发送纯写 + `uart_log` 按 seq 增量查；工具收敛为 8 核心 + 2 可选 |
| Q12 | 配置与多串口（v3.0） | 配置只声明 `[port.<别名>]` 段，参数走内置默认；别名即会话 id，同时打开多路串口互不干扰；`uart_ports` / `uart_devices` 给出别名目录供 agent 选路 |

### 0.1 由环境事实钉死的硬约束（非决策项）

1. `{{REF_ROOT}}/ssh-mcp/` 下存在 Go 参考实现（`code/`），另有一份 Python 版 `serial-mcp/`；前者钉死错误体系与注册风格，后者仅作为**串口工具语义**参考。
2. `{{INSTALL_ROOT}}/编译规范.md` §7 已以 uart-mcp 为范例钉死：Go、`SRC_REPO={{SRC_REPO}}`、`CMD=./cmd/uart-mcp`、`NAME=uart_mcp`、6 平台静态编译门禁。
3. 两个参考实现的错误格式不一致：Go 版用 `mcperrors`（平铺 `code/message/hint/detail` + `isError` 文本块），Python 版用 `ToolError`（纯文本、无业务码）。**本文采用 Go 版**。
4. **RS485 与 AT 在参考实现中均不存在**：serial-mcp README 行 415 明确把 AT/Modbus 列为非目标，全仓无 RS485 代码。这两块是纯新增能力，无既有契约可照抄。
5. 本机 `go 1.26.8` 可用、`make` 不可用、无 socat/com0com、无 ARM gcc（Go 自带交叉编译不需要它）。
6. 模块缓存中 `go-sdk v1.8.0` / `cobra v1.10.2` / `x/sys v0.47.0` 齐备；**所有串口库均未缓存**。故串口层自研，零新增依赖。

### 0.2 与用户原话的偏离（已确认）

- 原话「在 `packages/uart-mcp` 内完成源码」与编译规范 §4.2（`.go` 全平台黑名单）冲突 → 按 Q2 A，源码在主仓，产物目录只放安装态文件。产物目录内 `docs/BUILD.md` 给出从源码仓一键重建的方法。
- 原话「单个自包含二进制」与规范 §6.2 的 6 份产物冲突 → 按 Q3 A，「单个」定义为单文件自包含、零运行时依赖，不是只交付一份。
- 配置文件不能叫 `config.env`（无扩展名不在 §4.1 白名单）→ 使用 `uart-mcp.conf`。

---

## 1. 目标、范围与非目标

### 1.1 功能范围（本期全部交付）

- [x] 串口设备枚举（含 VID/PID、描述、占用状态）；打开 / 关闭
- [x] 串口参数：端口号、波特率、数据位、停止位、校验位、流控；支持打开时指定与运行中修改
- [x] 原始数据收发：十六进制 / 文本两种模式
- [x] RS232 与 RS485 双模式；RS485 半双工收发方向自动控制
- [x] AT 指令：模板/预设管理、响应匹配、超时与重试、结果解析与错误码提取

### 1.2 非目标（明确不做，避免范围蔓延）

- 不做 Modbus / Modbus-RTU / 自定义二进制协议的报文解析（工具只认字节；AT 是唯一例外，由 `uart_at_run` 显式承担）。
- 不做 base64 收发模式（用户只要 hex / text 两种；参考实现的 base64 不复制）。
- 不做表外波特率的 `BOTHER`/`TCSETS2` 适配：仅支持标准速率表 `1200 … 921600 / 1500000`，表外速率返回 `INVALID_ARG` 并给出 hint。`1500000` 是 Linux `B1500000` 常量、Windows 侧直接写 DCB.BaudRate 数值，均不需要 `BOTHER`。
- 不做预设持久化写回配置文件（Q7 D）。
- 不做 `--daemon` 后台化与 `stop` 子命令：HTTP 常驻由外部服务管理器托管。
- 不输出未经验证的寄存器/时序猜测值；RS485 延时默认值取内核默认 0，实际值须由 SoC TRM 或厂商标定给出。

---

## 2. 目录结构

### 2.1 源码主仓 `{{REPO_ROOT}}/`

```
uart-mcp/
├── README.md  LICENSE  .gitignore(Go 模板)
├── docs/spec.md                       ← 本文件（唯一事实来源）
└── code/
    ├── go.mod  go.sum
    ├── Makefile  build.sh             ← 一键出 6 份静态二进制 + 投放
    ├── README.md
    ├── .mcp.json.example  .mcp.json.http.example
    ├── config/uart-mcp.conf.example
    ├── cmd/uart-mcp/main.go
    ├── internal/
    │   ├── version/    版本（CLI 与 MCP serverInfo 共用一份）
    │   ├── logx/       只写 stderr 的结构化日志
    │   ├── mcperrors/  26 个业务错误码与唯一渲染出口
    │   ├── config/     .conf 加载、优先级、Redact
    │   ├── contracts/  10 组 Input/Output，纯 struct，不 import SDK
    │   ├── uart/       端口枚举、参数、追加日志、采集落盘、会话
    │   │   ├── platform_linux.go     termios + TIOCSRS485
    │   │   └── platform_windows.go   kernel32 DCB + RTS 翻转降级
    │   ├── at/         预设、匹配、重试、结果解析
    │   ├── tools/      10 个纯业务 Handler，不 import SDK
    │   ├── mcp/        framework.go 工具注册 / tool_call 交互日志；rpclog.go JSON-RPC 原文旁路（SDK 依赖集中层）
    │   └── cli/        cobra 根命令 / serve / version / token
    └── tests/          单元测试 + 进程内端到端 + stdout 纯净断言
```

### 2.2 安装态 `{{INSTALL_ROOT}}/arm-devtool/tools/mcp/packages/uart-mcp/`

```
uart-mcp/
├── bin/win-amd64/uart_mcp.exe          ← 主交付
├── bin/linux-amd64/uart_mcp
├── bin/linux-aarch64/uart_mcp
├── target/linux-armv5/uart_mcp
├── target/linux-armv7/uart_mcp
├── target/linux-arm64/uart_mcp
├── scripts/install.sh                  ← 运行期安装器（附录 B 骨架）
├── config/uart-mcp.conf                ← 配置样例
├── docs/spec.md  docs/BUILD.md  README.md
```

> §4.1 白名单：`.sh` 只允许在 `packages/<pkg>/scripts/`；`.md` 在 `packages/<pkg>/`；配置扩展名限 `.json/.ini/.cfg/.conf/.yaml/.yml/.txt`。
> §4.2 黑名单：`.go/.py/.pyc/.so/.a/.o/.elf/.log/.tmp/.bak` 等一律不得进包。

---

## 3. 模块划分与接口风格

| 层 | 包 | 职责 | 是否 import MCP SDK |
|---|---|---|---|
| 协议适配 | `internal/mcp` | `sdk.NewServer` + 唯一一处泛型 `register[In,Out]` → `sdk.AddTool` | **是（唯一）** |
| 契约 | `internal/contracts` | 10 组 In/Out struct，`json` + `jsonschema` tag | 否 |
| 业务 | `internal/tools` | 纯函数 `Handler[In,Out]`，不碰 SDK，便于单测 | 否 |
| 能力 | `internal/uart` / `internal/at` | 串口平台层、`log.go` 追加日志、`capture.go` 采集落盘、会话、AT | 否 |
| 基础设施 | `config` / `logx` / `mcperrors` / `version` / `cli` | 配置、日志、错误、版本、命令 | 否 |

- 工具注册：`sdk.AddTool(srv, &sdk.Tool{Name, Description}, handler)`，集中在 `internal/mcp/framework.go`，10 次泛型 `register[...]` 调用，**实际 `AddTool` 只在泛型函数内出现 1 次**。
- `Handler[In,Out] = func(ctx, *Runtime, In) (Out, error)`。
- **成功** `return out, nil` → SDK 填 `StructuredContent` + JSON 文本块；**失败** `return out, err` → SDK 填 `IsError=true` 文本块（`err.Error()`），且**不填 StructuredContent**。因此错误三要素必须进 `err.Error()` 文本。
- ⚠️ SDK 推断的 schema 默认 `additionalProperties=false`：**任何废弃/兼容字段都必须显式声明**，否则调用在进 handler 前即被拒（参考 `ssh-mcp/contracts/types.go:179-182`）。
- 所有 Output 平铺 `ok`（恒出现、无 omitempty）+ `code/message/hint`（omitempty），**没有嵌套 error 对象**。

---

## 4. 配置文件

### 4.1 格式与优先级

- 文件：`uart-mcp.conf`（`KEY=VALUE`，`#` 行注释，支持 `export ` 前缀、`${VAR}` 展开、引号包裹）。
- 键统一 `UART_MCP_` 前缀，避免与宿主机同名变量冲突。
- 优先级：**进程环境变量 > 配置文件 > 内置默认值**。
- 候选路径（`--config` 非空时只用该路径）：`./config/uart-mcp.conf` → `./uart-mcp.conf` → `~/.config/uart-mcp/uart-mcp.conf`；命中第一个存在的文件即返回，**不合并多个文件**。
- 解析器：逐行 `strings.Cut(raw, "=")` 取首个 `=`（值里可含 `=`）；无 `=` 报带行号错误；**不剥行内 `#` 注释**（值里的 `#` 会保留），故配置文件里禁止写行内注释。顶层键统一去 `UART_MCP_` 前缀并大写后入表；段内键统一小写；段名保留原样。
- 段：`[port.<别名>]` 声明串口，`[at.preset.*]` 声明 AT 预设；两者共用同一解析器，段内缺 `port` 的端口段忽略并告警。
- `Redact()` 输出可安全写日志的快照，**绝不含 token / 凭据**。

### 4.2 配置文件内容（v3.0 精简）

配置文件**只做一件事：声明要用的串口**。每个段是一路串口，段名即别名，别名就是会话 id：

```ini
# 优先级：环境变量 > 本文件 > 内置默认；支持 ${VAR} 展开、# 行注释。
[port.console]
port = /dev/ttyUSB0
baudrate = 1500000
description = ARM 板卡调试串口，登录 console

[port.mcu]
port = /dev/ttyS1
baudrate = 115200
description = 示例串口，未接入时 uart_ports 标记 present=false
```

`[port.<alias>]` 段键：`port`（必填，别名也叫 `device`）/ `baudrate` / `bytesize` / `parity` / `stopbits` / `flow_control` / `mode` / `timeout_s` / `description` / `note`。未写的键用内置默认；`description` 是 agent 判断「与哪路串口通信」的依据；`uart_open` 的显式入参优先级高于段内声明。

全局键**默认不写进配置文件**，只有 4 个常用项必要时写：`UART_MCP_LOG_LEVEL`、`UART_MCP_CAPTURE_DIR`、`UART_MCP_SESSION_TTL_S`（长期 `tail -F` 设 0）、`UART_MCP_AT_PRESET_FILE`。顶层键在解析时统一去 `UART_MCP_` 前缀并大写，与环境变量同名同口径；**带前缀的配置文件键此前被静默忽略，v3.0 已修复**。

### 4.3 高级可调项（内置默认；仅用环境变量覆盖，不写进配置文件）

下表是唯一事实来源，保证「配置精简」不等于「能力消失」。

| 键 | 默认 | 说明 |
|---|---|---|
| `UART_MCP_DEFAULT_PORT` | 空 | 留空则每次 `uart_open` 必须显式给 port |
| `UART_MCP_DEFAULT_BAUDRATE` | 115200 | 波特率；ARM 调试串口常用 1500000 |
| `UART_MCP_DEFAULT_BYTESIZE` | 8 | 数据位 5/6/7/8 |
| `UART_MCP_DEFAULT_PARITY` | N | 校验 N/E/O/M/S |
| `UART_MCP_DEFAULT_STOPBITS` | 1 | 停止位 1/1.5/2 |
| `UART_MCP_FLOW_CONTROL` | none | none/xonxoff/rtscts/dsrdtr |
| `UART_MCP_READ_TIMEOUT_S` | 1 | 底层读超时（秒） |
| `UART_MCP_DEFAULT_WAIT_MS` | 1000 | 未指定 `wait_ms` 时的默认等待 |
| `UART_MCP_MAX_READ_S` | 60 | `duration_s` 上限 |
| `UART_MCP_MAX_WAIT_MS` | 30000 | `wait_ms` 上限 |
| `UART_MCP_MAX_LOG_LINES` | 4096 | 内存追加日志保留行数，超出丢最旧并计入 `dropped_lines` |
| `UART_MCP_MAX_SESSIONS` | 16 | 同时存在的最大会话数 |
| `UART_MCP_SESSION_TTL_S` | 900 | 空闲回收（秒） |
| `UART_MCP_REAPER_INTERVAL_S` | 15 | 回收扫描间隔 |
| `UART_MCP_HISTORY_SIZE` | 20 | 已关闭会话保留条数 |
| `UART_MCP_MODE` | rs232 | 默认电气模式 rs232 / rs485 |
| `UART_MCP_RS485_RTS_ACTIVE_HIGH` | 1 | 发送期间 RTS 有效电平 |
| `UART_MCP_RS485_DELAY_BEFORE_MS` | 0 | 发送前置位后的延时（内核 `serial_rs485` 单位：**毫秒**） |
| `UART_MCP_RS485_DELAY_AFTER_MS` | 0 | 恢复接收前的延时（毫秒） |
| `UART_MCP_AT_DEFAULT_TIMEOUT_MS` | 1000 | AT 指令默认超时 |
| `UART_MCP_AT_DEFAULT_RETRIES` | 0 | AT 默认重试次数 |
| `UART_MCP_AT_RETRY_INTERVAL_MS` | 200 | 重试间隔 |
| `UART_MCP_AT_PRESET_FILE` | 空 | 独立预设文件；留空只读配置内 `[at.preset.*]` 段 |
| `UART_MCP_LOG_LEVEL` | info | debug/info/warn/error，可由 `--log-level` 覆盖 |
| `UART_MCP_LOG_DIR` | 空 | **服务端运行日志**落盘目录（生成 `uart-mcp.log`，目录 0700）；留空只写 stderr。`--log-file` 优先 |
| `UART_MCP_RPC_LOG` | 0 | 置 1 落盘 **JSON-RPC 2.0 报文原文**（stdio NDJSON 双向逐帧）；原文可含 `text` / 口令，仅本地排障开启，可用 `--rpc-log` 打开 |
| `UART_MCP_RPC_LOG_DIR` | 跟随运行日志目录 | 原文日志目录（0700 / 文件 0600）；优先级 `--rpc-log-dir` > 本变量 > `--log-file` 所在目录 > `UART_MCP_LOG_DIR` > `~/.uart-mcp/log` |
| `UART_MCP_CAPTURE_ENABLED` | 1 | 串口数据实时采集旁路开关；置 0 只保留内存日志 |
| `UART_MCP_CAPTURE_DIR` | `~/.uart-mcp/capture` | **串口数据日志**目录（0700），必须避开安装态（安装态禁本地数据文件） |
| `UART_MCP_CAPTURE_MAX_BYTES` | 67108864 | raw 文件轮转阈值（字节），轮转后用 `tail -F` 而非 `tail -f` |
| `UART_MCP_CAPTURE_RETENTION` | 3 | 轮转保留份数 |
| `UART_MCP_CAPTURE_QUEUE_SIZE` | 1024 | 采集有界队列深度；满则丢弃并计 `capture_dropped`，绝不阻塞读线程 |
| `UART_MCP_MCP_BIND` | 127.0.0.1 | HTTP 绑定地址 |
| `UART_MCP_MCP_PORT` | 8767 | HTTP 端口 |
| `UART_MCP_TOKEN_FILE` | 空 | Bearer token 文件，**配置文件内不写 token 明文** |

### 4.4 预设段语法

```ini
[at.preset.ati]
cmd = ATI
expect = (?s)^.*\r?\nOK\r?\n$
error_re = (?:\+CME ERROR:\s*(\d+)|\+CMS ERROR:\s*(\d+)|^ERROR\r?$)
timeout_ms = 1000
retries = 2
retry_interval_ms = 200
mode = text
line_ending = crlf
```

> 段名 `[at.preset.<name>]`；`cmd` 必填，其余可省。预设文件与配置文件共用同一解析器。
> 预设仅来自配置文件 `[at.preset.*]` 段或 `UART_MCP_AT_PRESET_FILE`，**不提供运行时注册**。

---

## 5. 会话模型、双工交互与状态机

- `uart_open` 的 `session` **等于配置别名**（直接按物理端口打开时等于去 `/dev/` 前缀的端口名），后续所有工具都用这个 `session`；`uart_close` 显式释放。
- 多串口：每路别名一个会话，采集、日志、seq 游标互相独立；`uart_send` / `uart_log` 带不同别名即与不同板卡通信。`MAX_SESSIONS` 是唯一并发上限。
- 状态：`opening → ready → (busy) → closing → closed`；读线程异常退出置 `dead`。
- 同一物理端口**只允许一个活动会话**，重复 open 返回 `PORT_BUSY` 并提示先 `uart_close`。
- `MAX_SESSIONS` 与 `SESSION_TTL_S` 由 reaper 周期性回收；进程退出时**自动关闭全部句柄并恢复 RTS / RS485 方向态**（见 §9.3 回滚）。长期 `tail -F` 观察 console 需把 `SESSION_TTL_S` 置 0。

### 5.1 双工模型（v2.0 核心）

UART 物理层全双工；v1.0 的「消费型读 + 发送内等待」把 TX/RX 耦合在共享缓冲上，导致发送必须等、读完数据即消失、人与 agent 不能同时看。v2.0 三条解耦规则：

1. **采集旁路**：每会话一个后台读 goroutine，读到的字节无条件进 `internal/uart/log.go` 的追加日志；写出的字节同样入日志（`dir=tx`）。有界队列 + 单写 goroutine 把 `raw`（纯原始字节流，供 `tail -F`）与 `jsonl`（每行 `seq/t/dir/len/text`）落盘。落盘失败降级为内存日志并告警 + 计 `capture_dropped`，**绝不阻塞串口读、不影响会话**（§9.5 不静默假装成功）。
2. **发送纯写**：`uart_send` 只调 `Session.Write`，不加 `OpLock`、不等响应、不取走任何数据；返回 `tx_seq`（写之前取到的日志末序号）。
3. **查询只读**：`uart_log` 是唯一「看输出」入口，唯一游标是单调 `seq`；`since_seq` 可反复使用，不消费数据。`follow_s` 是服务端长轮询（等新行），stdio 传输下 MCP 无主动推送通道。

行化：按 `\r\n` 切行、剥行尾 `\r`，未终止半行按方向分别保留，静止 0.2s 或超 64KB 强制成行；查询侧只吐「静止」半行（`FlushIdle`），数据仍在分片到达时不切行。跨 32B 分片的关键词在合并后的行上匹配。`no_echo` 用已登记 TX 行与未成行 TX 半行的文本精确排除终端命令行回显，替代 v1.0 的哨兵拆分。

标准交互链：`uart_ports`(看 `aliases[]` 选路) → `uart_open {port: "console"}` → `uart_send {session: "console"}`(返回 `tx_seq`) → `uart_log {session: "console", since_seq: tx_seq+1, pattern, follow_s}` → `uart_close {session: "console"}`；人侧 `tail -F <capture_raw>` 并行读同一份数据。多串口时对每个别名各跑一条链，互不阻塞。

---

## 6. MCP 工具契约（10 个：8 核心 + 2 可选扩展）

> 所有 Output 均含 `ok`（bool，恒出现）、`code` / `message` / `hint`（string，omitempty，失败时非空）。下表「返回」列只列业务字段。
> 所有 Input schema 由 `jsonschema` tag 自动推断，`additionalProperties=false`；标 `*` 者为必填。
> 核心 8 个：`uart_ports` / `uart_open` / `uart_close` / `uart_sessions` / `uart_config` / `uart_control` / `uart_send` / `uart_log`。
> 可选扩展 2 个：`uart_devices`（别名目录，配置驱动）/ `uart_at_run`（AT 模组专用，与 console 场景互斥）。

### 6.1 `uart_ports` — 枚举串口设备（核心）

描述：列出本机可用串口，以及配置声明的别名目录 `aliases[]`（`name` / `description` / `present` / `active`）。agent 按 `description` 决定与哪路串口通信，随后直接用别名当 `session`。

| 入参 | 类型 | 默认 | 说明 |
|---|---|---|---|
| `include_busy` | bool | false | 是否包含已被本进程占用的端口 |

返回：`ports[]`（同上，另含 `alias`：该物理端口在配置里登记的别名）、`aliases[]`（`name` / `port` / `description` / `baudrate` / `note` / `session` / `active` / `present`）、`count`、`environment`、`backend`。`present=false` 表示别名声明的端口当前未接入。

### 6.2 `uart_open` — 打开串口、建立会话并自动开始采集（核心）

| 入参 | 类型 | 默认 | 说明 |
|---|---|---|---|
| `port`* | string | — | 配置别名（推荐）或物理端口名；别名段的声明覆盖内置默认 |
| `baudrate` | int | 115200 | 标准速率表，含 ARM SoC 调试口常用的 1500000 |
| `bytesize` | int | 8 | 数据位 5/6/7/8 |
| `parity` | string | N | N/E/O/M/S |
| `stopbits` | number | 1 | 1 / 1.5 / 2 |
| `flow_control` | string | none | none/xonxoff/rtscts/dsrdtr |
| `mode` | string | rs232 | rs232 / rs485 |
| `timeout_s` | number | 1 | 底层读超时（秒） |

返回：`session`（别名即 id）/ `alias` / `port` / `target` / `source`（`alias` / `direct`）/ `settings` / `rs485` 快照 / `capture_raw` / `capture_jsonl` / `capture_error` / `capture_enabled` / `bytes_rx` / `bytes_tx` / `lines` / `last_seq` / `created` / `open`。

### 6.3 `uart_close` — 关闭会话（核心）

| 入参 | 类型 | 默认 | 说明 |
|---|---|---|---|
| `session`* | string | — | 会话 id（别名或物理端口名） |
| `all` | bool | false | 关闭全部会话 |

返回：`closed[]`、`already_closed[]`、`not_found[]`、`bytes_rx`、`bytes_tx`、`close_error`（仅失败时）。关闭时排空采集队列并 flush 残留半行；**日志文件保留**。

### 6.4 `uart_sessions` — 列出会话（核心）

入参：`include_closed`（bool，默认 false）、`limit`（int，默认 50）。
返回：`sessions[]`（含 `alias`、`lines` / `dropped_lines` / `pending_bytes` / `last_seq` 与 `capture_*` 状态）、`total`、`active`、`max_sessions`、`reaper_interval_s`。

### 6.5 `uart_config` — 查询或修改串口与 RS485 参数（核心）

描述：空参是纯查询（`changed=false`）；带参改波特率/数据位/停止位/校验/流控/读超时，并可设置电气模式与 RS485 方向参数。失败自动回滚到原参数。

| 入参 | 类型 | 默认 | 说明 |
|---|---|---|---|
| `session`* | string | — | 会话 id |
| `baudrate` | int | 0 | 0 表示不改 |
| `bytesize` | int | 0 | 0 表示不改 |
| `parity` | string | 空 | 空表示不改 |
| `stopbits` | number | 0 | 0 表示不改 |
| `flow_control` | string | 空 | 空表示不改 |
| `mode` | string | 空 | 空表示不改；rs232 / rs485 |
| `timeout_s` | number | 0 | 0 / 不传表示不改；有效值 > 0 |
| `rts_active_high` | bool | — | 不传表示不改（指针区分 false） |
| `delay_before_ms` | int | 0 | 0 表示不改 |
| `delay_after_ms` | int | 0 | 0 表示不改 |
| `auto_direction` | bool | — | 不传表示不改 |

返回：`session`、`changed`、`settings`、`rs485` 快照、`rolled_back`、`note`（能力降级说明）。原 `uart_rs485_config` 已合并入本工具。

### 6.6 `uart_send` — 发送数据（核心，纯写不等待）

| 入参 | 类型 | 默认 | 说明 |
|---|---|---|---|
| `session`* | string | — | 会话 id |
| `text` | string | 空 | 文本负载；与 `hex` 二选一 |
| `hex` | string | 空 | 十六进制串，可含空格 / `0x` 前缀 |
| `encoding` | string | utf-8 | 文本编码 |
| `line_ending` | string | 空 | none/nl/cr/lf/crlf 或自定义；不传则**不追加** |

返回：`session`、`sent_bytes`、`sent_hex`、`payload_bytes`、`payload_hex`、`line_ending`、`tx_seq`。

> **边界**：`text`/`hex` 都为空 → `INVALID_ARG`；hex 奇数长度或非法字符 → `INVALID_ARG` 并带 hint。
> `tx_seq` 是**写之前**的最后一行序号（游标在发送前取，避免漏掉与写返回同步到达的响应行）；用 `uart_log {since_seq: tx_seq+1}` 读发送之后的全部行。发送本身不返回响应内容。

### 6.7 `uart_control` — 控制 DTR / RTS（核心）

| 入参 | 类型 | 默认 | 说明 |
|---|---|---|---|
| `session`* | string | — | 会话 id |
| `line` | string | dtr | dtr / rts |
| `action` | string | get | set / reset / pulse / get / toggle |
| `value` | bool | — | `action=set` 时的目标电平 |
| `duration_ms` | int | 100 | `action=pulse` 保持时长 |

返回：`line`、`action`、`value`、`previous_value`（仅 toggle）、`duration_ms` / `elapsed_s`（仅 pulse）、`source`（hardware-readback \| software-tracked）、`backend`。

### 6.8 `uart_log` — 查询追加日志（核心，唯一查询入口）

描述：只读、不消费。RE2 正则过滤、`since_seq` 增量读、tail/context/反选、`no_echo` 排除命令回显、`follow_s` 长轮询等新行。

> **边界**：`follow_s` 每轮只吐出静止超过 0.2s 的半行，连续到达的分片不会被切成多行，从而保证 `pattern` 能命中跨片关键词；会话关闭时才强制吐净全部半行。

| 入参 | 类型 | 默认 | 说明 |
|---|---|---|---|
| `session`* | string | — | 会话 id |
| `since_seq` | int | 0 | 只取序号不小于该值的行 |
| `pattern` | string | 空 | RE2 正则；只保留匹配的行 |
| `invert` | bool | false | 反转匹配结果 |
| `context` | int | 0 | 命中行前后各保留 N 行 |
| `tail` | int | 0 | 先只取最近 N 行再过滤 |
| `limit` | int | 200 | 最多返回行数 |
| `follow_s` | float | 0 | 无匹配行时等待新行的最长秒数（受 `MAX_READ_S` 钳位） |
| `dir` | string | rx | rx / tx |
| `mode` | string | text | text / hex |
| `no_echo` | bool | false | 排除与已发送命令行文本相同的终端回显行 |

返回：`lines[]`（`seq` / `t` / `dir` / `len` / `text`）、`line_count`、`bytes`、`text`、`hex`、`first_seq`、`last_seq`、`next_seq`、`candidates`、`timed_out`、`capture_raw`、`capture_jsonl`、`capture_error`、`capture_dropped`。

> 落盘文件：`capture_raw` 为纯原始字节流，可直接 `tail -F`；`capture_jsonl` 每行一条结构化记录，可直接 `grep -nE`。轮转后用 `tail -F`（跟文件名）而非 `tail -f`。

### 6.9 `uart_devices` — 别名目录（可选扩展）

入参：`action`（仅 `list`，默认 `list`）。**别名只在配置文件 `[port.<别名>]` 段声明，不提供运行时写入**；传 `write` 返回 `INVALID_ARG` 并指向配置段。

返回：`aliases[]`（同 `uart_ports` 的别名目录）、`count`、`open_sessions[]`、`config_file`（实际命中的配置文件路径，空表示全走内置默认）。

### 6.10 `uart_at_run` — 执行 AT 指令（可选扩展）

描述：同步完成「发送 → 按 seq 增量等匹配 → 重试 → 解析」。超时与重试耗尽是正常结果，不是异常。预设来自配置 `[at.preset.*]` 段（v1.0 的 `uart_at_presets` 与运行时 `register` 已删除）。

| 入参 | 类型 | 默认 | 说明 |
|---|---|---|---|
| `session`* | string | — | 会话 id |
| `preset` | string | 空 | 预设名；与 `cmd` 二选一 |
| `cmd` | string | 空 | 直接给出的指令文本 |
| `expect` | string | 空 | 成功匹配正则；空则用内置 `OK` 结果码 |
| `error_re` | string | 空 | 错误匹配正则；空则用内置 `ERROR` / `+CME ERROR: n` / `+CMS ERROR: n` |
| `captures` | object | — | 命名捕获组 → 正则的映射 |
| `timeout_ms` | int | 1000 | 单次超时（覆盖预设） |
| `retries` | int | 0 | 重试次数（覆盖预设） |
| `retry_interval_ms` | int | 200 | 重试间隔 |
| `mode` | string | text | text / hex |
| `line_ending` | string | crlf | 追加行尾 |

返回：`matched`、`ok_result`、`captures`、`error_code`、`error_text`、`raw`、`duration_ms`、`attempts`、`timed_out`、`retry_exhausted`、`code`（`AT_TIMEOUT` / `AT_RETRY_EXHAUSTED` / `AT_ERROR_CODE`，成功为空）、`preset`、`cmd`。

> 长耗时调用：单次最长 `timeout_ms × (retries+1) + 间隔`，受 `UART_MCP_MAX_WAIT_MS` 钳位；MCP 客户端侧需相应放宽默认超时。
> AT 事务在**发送前**取 `since = Log.LastSeq()+1`，随后只做只读增量查询，不清空、不消费，与旁路采集共存。

---

## 7. 错误码（26 个）

沿用 Go 版 ssh-mcp 的 19 码，新增 7 码。`Error` 字段：`Code` / `Message` / `Hint` / `Detail`（底层原文，截断 512 字节）/ `Session`。

**唯一渲染出口**（`Error() string`，五段，以实际代码为准）：

```
<CODE>: <message>
提示：<hint>
原始错误：<detail>
会话：<session>
```

| 分类 | code | 触发条件 | hint |
|---|---|---|---|
| 通用 | `INVALID_ARG` | 缺参、类型错、枚举越界、hex 非法、表外波特率 | 指出具体字段与合法取值 |
| 通用 | `INTERNAL` | 未知异常 / panic | 查看服务端 stderr 日志 |
| 会话 | `SESSION_NOT_FOUND` | session 不存在或已被 GC | 用 `uart_sessions` 列出现有会话 |
| 会话 | `SESSION_CLOSED` | 对 closed/closing 会话操作 | 用 `uart_open` 重新建会话 |
| 会话 | `SESSION_DEAD` | 读线程异常退出 | 用 `uart_open` 重建 |
| 会话 | `SESSION_EXISTS` | 同名会话已存在 | 换 port 或先 `uart_close` |
| 会话 | `SESSION_BUSY` | 同一会话排队等待超过超时 | 等待前一个 AT 结束或另开会话 |
| 会话 | `SESSION_LIMIT` | 达到 `MAX_SESSIONS` | `uart_close {all:true}` 或调大上限 |
| 会话 | `TRANSPORT_LOST` | 底层端口断开 | 重新 `uart_open` |
| 连接 | `CONNECT_TIMEOUT` | 打开端口超时 | 检查端口名与占用 |
| 连接 | `AUTH_FAILED` | 保留（对齐参考实现，串口侧不用） | — |
| 连接 | `HOST_KEY_REJECTED` / `HOST_KEY_UNSUPPORTED` / `CONNECTION_REFUSED` / `DNS_FAILURE` | 保留（对齐参考实现，串口侧不用） | — |
| 执行 | `EXEC_TIMEOUT` | 保留（对齐参考实现） | 增大超时 |
| 执行 | `CWD_UNAVAILABLE` / `KEYGEN_FAILED` / `INSTALL_FAILED` | 保留（对齐参考实现，串口侧不用） | — |
| **新增** | `PORT_BUSY` | 物理端口已被本进程或外部占用 | 先 `uart_close` 或检查其它进程 |
| **新增** | `RS485_UNSUPPORTED` | 平台不支持内核 RS485 ioctl，已降级或拒绝 | Windows 用 RTS 软件翻转；需内核级精度请换 Linux |
| **新增** | `RS485_DIRECTION_FAILED` | 方向切换 ioctl / RTS 操作失败 | 按 §9.3 回滚到 RS232 |
| **新增** | `AT_TIMEOUT` | 单次 AT 等待超时（**正常结果**，非 isError） | 增大 `timeout_ms` |
| **新增** | `AT_RETRY_EXHAUSTED` | 重试耗尽（**正常结果**，非 isError） | 检查设备是否在线 / expect 是否匹配 |
| **新增** | `AT_ERROR_CODE` | 命中 `ERROR` / `+CME ERROR: n` / `+CMS ERROR: n` | 按 `error_code` 查模块手册 |
| **新增** | `PRESET_NOT_FOUND` | 预设名不存在 | 检查配置文件 `[at.preset.*]` 段，或改用 cmd 直接给指令 |

> 协议级错误（JSON-RPC `-32700/-32600/-32601/-32602/-32603`）由 SDK 处理，不在业务码表内。
> 保留未使用的码仅为与参考实现错误体系对齐；spec 明确标注「串口侧不用」，避免误用。

---

## 8. 数据表示

- **hex 输入**：容忍空格、`0x`/`0X` 前缀、大小写；清洗后必须为偶数个十六进制字符，否则 `INVALID_ARG` + hint。
- **hex 输出**：小写连续串（`raw.hex()` 风格），预览截断 512 字节。
- **text 输入**：按 `encoding` 编码（默认 utf-8）；默认**不追加任何行尾**，需显式给 `line_ending`。
- `line_ending` 映射：`none`→`""`、`nl`/`lf`→`\n`、`cr`→`\r`、`crlf`→`\r\n`；其它值按字面字节串使用。
- **text 输出**：按 `encoding` + `errors`（replace/ignore/strict）解码；解码失败时把错误写进 `hex` 字段旁的说明，不伪造文本。
- **不做 base64**（§1.2）。
- **追加日志单位**：行（按 `\n` 切、剥行尾 `\r`），每行带单调 `seq` / 时刻 / 方向 / 原始字节；`text` 已剥行尾，`hex` 为原始字节小写连续串。

---

## 9. RS485 设计与高危操作回滚

### 9.1 双模式

| 模式 | 方向控制 | 平台 |
|---|---|---|
| `rs232` | 无（全双工） | Linux / Windows |
| `rs485` + `auto_direction=true` | Linux：`TIOCSRS485` ioctl，内核在 write 前后自动翻转 RTS；Windows：软件在 write 前置 RTS、写完按 `delay_after_ms` 恢复 | Linux / Windows |
| `rs485` + `auto_direction=false` | 由调用方用 `uart_control {line:"rts"}` 手工控制 | Linux / Windows |

### 9.2 内核结构（Linux，来源：`include/uapi/linux/serial.h`）

```c
#define TIOCGRS485 0x542E
#define TIOCSRS485 0x542F
#define SER_RS485_ENABLED       (1 << 0)
#define SER_RS485_RTS_ON_SEND   (1 << 1)
#define SER_RS485_RTS_AFTER_SEND (1 << 2)

struct serial_rs485 {
    __u32 flags;
    __u32 delay_rts_before_send;   /* 毫秒 */
    __u32 delay_rts_after_send;    /* 毫秒 */
    __u32 delay_rts_during_send;   /* 毫秒 */
    __u32 rx_during_tx;
    __u32 closing_delay;
    __u8  addr_recv;
    __u8  addr_dest;
    __u8  padding[2];
    __u32 padding1[4];
};
```

> ⚠️ **单位是毫秒，不是微秒**。配置键因此命名为 `*_MS`。默认值全部取 0（内核默认），**不填任何未经 TRM / 厂商标定的数值**。

### 9.3 回滚方案（高危操作，必须可复现）

触发条件：ioctl 失败、RTS 操作失败、方向切换后无响应、参数修改失败。

1. `uart_config { mode: "rs232" }` → 关闭 `SER_RS485_ENABLED`（Linux 重新下发 flags=0 的 `serial_rs485`；Windows 直接停止软件翻转）。
2. `uart_control { line: "rts", action: "reset" }` → 恢复 RTS 默认态，避免总线被长期占住。
3. `uart_close { session: ... }` → 释放句柄（关闭时自动执行 1、2）。
4. `uart_open { port: ..., mode: "rs232" }` → 以已验证可用的 RS232 状态重新打开。
5. 记录到 stderr：`event=rs485_rollback session=... code=... detail=...`，保留现场后再调整 `rts_active_high` / 延时。

### 9.4 实测要求（硬件信号）

- 涉及 MIPI / clock tree / RS485 方向时序调整时，必须用示波器抓 **RTS/DE 与 TX** 的实测波形，测量 `delay_rts_before_send` / `delay_rts_after_send` 的实际值与帧间隔，附在验收报告里。
- Windows 软件翻转路径必须标注 `capability="degraded"`：受用户态调度抖动影响，**不能保证微秒级精度**，不用于严格时序的半双工总线。
- 无硬件时的 self-test 只验证状态机与返回结构，**不宣称通过 RS485 电气验收**。

### 9.5 Windows 能力差异（不静默假装成功）

`uart_config` 返回中 `capability` 三态：`full`（内核 ioctl）/ `degraded`（RTS 软件翻转）/ `unsupported`（后端不支持）；`unsupported` 时业务码为 `RS485_UNSUPPORTED`。

---

## 10. AT 引擎

### 10.1 执行模型

单次 `uart_at_run` 同步完成，内部串行化同一会话的 AT 调用：

```
装载预设 → 编码负载(text|hex)+行尾 → 记录 seq 游标 → 发送
  → 循环读取直到 expect / error_re 命中 或 timeout_ms 到期
  → 未命中且 retries 未耗尽：等待 retry_interval_ms 后重发
  → 解析：命名捕获组 + 内置结果码提取
```

### 10.2 内置结果码解析（未配模板也生效）

- 成功：`OK`（独立行）
- 失败：`ERROR`（独立行）；`+CME ERROR: <n>` / `+CMS ERROR: <n>` → 抽出 `error_code`
- `expect` 为空时以「出现独立 OK 行」为成功；`error_re` 为空时以上述内置规则为失败

### 10.3 结果字段

`matched` / `ok_result` / `captures` / `error_code` / `error_text` / `raw` / `duration_ms` / `attempts` / `timed_out` / `retry_exhausted` / `code`。

> `AT_TIMEOUT` 与 `AT_RETRY_EXHAUSTED` **必须可区分**，且都作为 `isError=false` 的正常结果返回（沿用 Go 版 `EXEC_TIMEOUT` 语义），不能都塞进「失败」。

---

## 11. 日志

> 三类日志互不混淆：`UART_MCP_LOG_DIR` 落**服务端运行日志**（stderr 结构化，`tool_call` 交互日志同通道）；`UART_MCP_CAPTURE_DIR` 落**串口数据日志**（`*.raw` / `*.jsonl`，供 `tail -F` 与 `uart_log`）；`UART_MCP_RPC_LOG` 开启后落 **JSON-RPC 2.0 报文原文**（§11.1）。

- 只写 **stderr**；stdio 模式下 **stdout 绝不写日志**（stdout 被 JSON-RPC 独占，任何非协议帧都会破坏握手）。
- 格式：`<RFC3339 UTC> [LEVEL] <event> k1=v1 k2=v2 ...`，级别 `debug/info/warn/error`。
- 默认 `info`：只记元数据（`session` / `port` / 方向 / 长度 / 耗时 / 错误码）。
- `debug` 只追加白名单参数摘要；结构化运行日志绝不记 token / 凭据，也不记协议报文原文。报文原文另走 §11.1 的独立通道（默认关闭、完整不截断）。`UART_MCP_MAX_LOG_FRAME_BYTES` 为历史遗留键，不参与截断任何通道。
- 关键流程必须有日志：`open` 失败、参数校验失败、RS485 方向切换与回滚、AT 超时/重试/错误码、会话回收、HTTP 监听与 token 路径。
- **工具交互日志**：`register` 统一包装，每次 `tools/call` 完成必记一行 `[INFO] tool_call tool=<name> ok=<bool> elapsed_ms=<n>`，失败额外带 `code=<业务错误码>`；10 个工具全覆盖，不新增工具、不写 stdout。
- `UART_MCP_LOG_LEVEL=debug` 时追加 `[DEBUG] tool_call_args`，按**白名单**只记 `session` / `port` / `since_seq` / `dir` / `follow_s` 等非敏感元数据（字典序、单值截断 64 字符）；`text` / `hex` / `cmd` / `until` / token 一律不记，避免口令与串口负载落盘。
- 查询方式：`tail -F <UART_MCP_LOG_DIR>/uart-mcp.log` 或 `grep 'tool_call' <...>/uart-mcp.log`；这是运行日志事件，不进入 `*.jsonl`，故 `uart_log` 查不到也不应查到。
- `--log-level` 覆盖配置文件；**非法级别显式报错**（参考实现 `logx.Init` 静默忽略，此处修复）。
- `--log-file` 可选；落盘与 pid/token 文件分离。替换输出目标时关闭上一个 `SetFile` 打开的文件句柄（否则 Windows 上日志文件无法删除/轮转）。

### 11.1 JSON-RPC 2.0 原文日志（v3.1，自检第 3 项）

- **默认关闭**：`UART_MCP_RPC_LOG=1` / `serve --rpc-log` 才开启。原文含 `tools/call` 的 `text` / `hex`，真机登录时可能含账户口令，故开启瞬间必打 `rpc_log_sensitive` warn；只在本地排障期间开启，用完删除文件。
- **原文定义**：在 stdio 的 `os.Stdin` / `os.Stdout` 字节流上做只读旁路（`internal/mcp/rpclog.go`），按 `\n` 组帧，**逐字节原样**落盘，不重新序列化、不加 `read:` / `write:` 前缀、不截断、不脱敏。每行一帧裸 JSON-RPC 2.0 报文，可直接 `grep` / `jq`；跨任意分片的半行会先合并再落盘（16 MiB 上限保护，`rpc_log_frame_oversize` 告警）。
- **文件**：`<rpc_log_dir>/jsonrpc.rx.jsonl`（客户端→服务端：握手、通知、`tools/call` 请求）与 `jsonrpc.tx.jsonl`（服务端→客户端：响应、通知）。目录 0700、文件 0600，追加打开；落盘失败只告警并计 `rpc_log_dropped`，绝不阻塞 MCP 传输。
- **stdout 纯净**：旁路不写 stdout、不额外起 stdin 读者，`jsonrpc.tx.jsonl` 的行与 stdout 上的 JSON-RPC 帧字节一致。
- **边界**：HTTP（Streamable HTTP）模式不落原文，开启时打 `rpc_log_http_unsupported` warn（不静默假装成功）。原文文件不轮转、不进采集目录，也**不能**被 `uart_log` 查到。
- 查询：`grep '"name":"uart_send"' ~/.uart-mcp/log/jsonrpc.rx.jsonl`、`tail -F ~/.uart-mcp/log/jsonrpc.tx.jsonl`。

---

## 12. 传输层

| 模式 | 启动 | 说明 |
|---|---|---|
| stdio（默认） | `uart_mcp serve` 或直接运行无子命令 | `srv.Run(ctx, &sdk.StdioTransport{})`；开启原文日志时改为 `srv.Run(ctx, NewRPCLogStdioTransport(logger))`（`sdk.IOTransport` + 只读旁路）；**stdin 只能有一个读者**，不得另起 goroutine 读 stdin |
| Streamable HTTP | `uart_mcp serve --http` | `sdk.NewStreamableHTTPHandler(...)` + Bearer token 中间件；默认 `127.0.0.1:8767` |

- token 来源优先级：`--token-file` > `UART_MCP_TOKEN_FILE` > `~/.config/uart-mcp/token`；文件权限 0600、父目录 0700；不存在时 HTTP 模式自动生成并打印路径。
- `--no-auth` 仅限隔离网络，启动时必须打 warn 日志。
- 配置文件中**不写 token 明文**（参考 Python 版 `SERIAL_AUTH_TOKEN` 的做法不复制）。

CLI flag：`--config`、`--log-level`（全局）；`serve`：`--http`、`--addr`、`--token-file`、`--pid-file`、`--log-file`、`--rpc-log`、`--rpc-log-dir`、`--no-auth`、`--session-timeout`。子命令：`version`、`token`、`serve`。

---

## 13. 构建与投放

### 13.1 门禁（§6.1 / §7 Step 1）

```bash
cd "{{SRC_REPO}}"
[ -z "$(gofmt -l .)" ] && go vet ./... && go test ./... && go test -race ./...
```

### 13.2 六份交叉编译（§6.2 / §7 Step 2，唯一参数集）

统一 `CGO_ENABLED=0 -trimpath -buildmode=exe`，产物投放时一律改名纯 `uart_mcp`（不带平台后缀）：

| 资产 | 投放目录 | GOOS | GOARCH | 微调 |
|---|---|---|---|---|
| 宿主 | `bin/win-amd64/` | windows | amd64 | `GOAMD64=v1` |
| 宿主 | `bin/linux-amd64/` | linux | amd64 | `GOAMD64=v1` |
| 宿主 | `bin/linux-aarch64/` | linux | arm64 | `GOARM64=v8.0` |
| 板端 | `target/linux-armv5/` | linux | arm | `GOARM=5` |
| 板端 | `target/linux-armv7/` | linux | arm | `GOARM=7` |
| 板端 | `target/linux-arm64/` | linux | arm64 | `GOARM64=v8.0` |

- `go version -m` 必须出现 `CGO_ENABLED=0` / `-trimpath=true` / `-buildmode=exe`，且 `GOOS/GOARCH/GOARM*` 与目录名一致。
- 三份板端资产 **SHA256 必须互不相同**。
- 版本注入 `-ldflags "-s -w -X .../internal/version.Version=... -X ...Commit -X ...BuildTime"`，CLI 与 serverInfo 共用一份来源。
- **不采用** `{{REF_ROOT}}/ssh-mcp/code/build.sh` 的 4 平台参数集（无 `GOAMD64`/`GOARM64`/`-buildmode`、产物名带后缀），那是上游脚本，与接入规范不同。

### 13.3 投放与软链（§7 Step 4-6）

`install -m 0755` 投放 6 份实体；建立 3 条软链，格式与现有 6 条一致：

```bash
ln -sfn "../../packages/uart-mcp/bin/linux-amd64/uart_mcp"   "$ROOT/tools/mcp/bin/linux-amd64/uart_mcp"
ln -sfn "../../packages/uart-mcp/bin/linux-aarch64/uart_mcp" "$ROOT/tools/mcp/bin/linux-aarch64/uart_mcp"
ln -sfn "../../packages/uart-mcp/bin/win-amd64/uart_mcp.exe" "$ROOT/tools/mcp/bin/win-amd64/uart_mcp.exe"
```

> Windows 开发机创建 symlink 需开发者模式或管理员权限；若 `ln -s` 生成普通文件副本，须删除后用支持 symlink 的 shell 重建。
> `tools/mcp/bin/arm_devtool_mcp` 是 0 字节保留占位，**不得改名/删除/覆盖**。

### 13.4 打包清单同步（§6.5）

仅允许修改 `packaging/targets.json`：

- `win-amd64.include` 追加 `tools/mcp/packages/uart-mcp/bin/win-amd64/**`
- `win-amd64.require` +2、`linux-amd64.require` +2、`linux-aarch64.require` +5（宿主 2 + 板端 3）
- `linux-amd64.exclude_globs` 追加 `tools/mcp/packages/uart-mcp/target` 与 `/**`
- 三个 `note` 如实更新
- 改完执行三次 `python build_allinone.py --target <t> --clean`

### 13.5 包内 `.sh` 字节级约束（§5.1，适用于 `scripts/install.sh`）

UTF-8 无 BOM、纯 LF、首行精确 `#!/usr/bin/env bash`、第二行注释说明用途、含 `set -euo pipefail`、0755、仅 bash+coreutils、不得含 NUL / `@@` / 字符串 `python`、`bash -n` 通过。

---

## 14. 验收清单

### W1 源码门禁

- [ ] `gofmt -l .` 输出为空
- [ ] `go vet ./...` 退出码 0
- [ ] `go test ./...` 全通过（含 mock 传输层端到端）
- [ ] `go test -race ./...` 全通过
- [ ] stdout 纯净断言：stdio 模式下 stdout 只有 JSON-RPC 帧

### W2 二进制

- [ ] 6 份产物齐全，`file` 识别为 PE/ELF 静态可执行
- [ ] `go version -m` 逐份核对 `GOOS/GOARCH/GOARM*` 与 `CGO_ENABLED=0`
- [ ] 三份板端 SHA256 互不相同
- [ ] `uart_mcp version` 与 MCP serverInfo 版本号一致
- [ ] `--config` / `--log-level` 生效；非法级别显式报错

### W3 工具自检（mock 传输层，无需真实硬件）

- [ ] `uart_ports` / `uart_open` / `uart_sessions` / `uart_close` 全流程
- [ ] `uart_config` 改参与失败回滚
- [ ] `uart_send` hex/text 两种模式、非法 hex 返回 `INVALID_ARG` 且带 hint
- [ ] `uart_send` 纯写返回 `tx_seq`；`uart_log` 的 `pattern` / `since_seq` / `no_echo` / `context` / `follow_s`
- [ ] 采集旁路 `raw` + `jsonl` 落盘、轮转与降级计数（`TestCaptureFiles`）
- [ ] `uart_config` 合并后的 RS485 三态 capability 与回滚路径
- [ ] `uart_at_run` 的 OK / ERROR / `+CME ERROR: 3` / 超时 / 重试耗尽 5 种结果（按 seq 增量读，不清缓冲）
- [ ] 26 个错误码渲染为五段文本且 `isError=true`

### W3.1 双工与精简契约（v2.0）

- [ ] `tools/list` 恰好 10 个工具；`uart_send` schema 不含 `wait_ms` / `wait_mode` / `until`
- [ ] `uart_log` schema 含 `since_seq` / `pattern` / `follow_s` / `no_echo` / `context` / `tail` / `dir`
- [ ] 跨 32B 分片关键词合并成行后可命中；只读查询不消费日志；`no_echo` 排除命令行回显
- [ ] `tail -F <capture_raw>` 与 `uart_log` 同时读同一会话互不干扰
- [ ] `TestSelfCheck_RXLogLinesAfterSend`：`uart_send` 后按 `tx_seq+1` 抓到跨 12B 分片的完整 RX 行、`no_echo` 排除命令行回显、`follow_s` 等到无换行提示符、重复查询行数不减

### W3.2 多串口别名（v3.0）

- [ ] `[port.*]` 段解析为别名目录；`description` 与 `present` 出现在 `uart_ports` / `uart_devices` 返回
- [ ] 配置文件中带 `UART_MCP_` 前缀的全局键生效（`TestPortSectionsAreAliasRegistry`）
- [ ] 别名即 `session`：`uart_send {session: <别名>}` 未打开时返回 `SESSION_NOT_FOUND`
- [ ] `uart_devices {action:"write"}` 被明确拒绝并指向配置段
- [ ] 不同别名的会话、seq 游标、采集文件互相独立（无 `ports.json` / `PORTS_FILE`）

### W3.3 工具交互日志（自检第 1 项）

- [ ] `TestSelfCheck_ToolInteractionLog`：每次 `tools/call` 落一行 `tool_call`，成功带 `ok=true`、失败带 `ok=false code=<码>`，均带 `elapsed_ms`
- [ ] `debug` 级 `tool_call_args` 只含白名单元数据；`text` / 口令哨兵串不出现在交互日志
- [ ] 交互日志不混入串口 RX 内容，采集文件不含 `tool_call` 事件；`SetFile` 替换输出后旧文件句柄已关闭

### W3.4 JSON-RPC 2.0 原文日志（自检第 3 项）

- [ ] `TestSelfCheck_JSONRPCOriginalLog`：握手（`server/discover`）、`tools/call` 请求在 `jsonrpc.rx.jsonl`，响应在 `jsonrpc.tx.jsonl`，每行都是带 `jsonrpc=2.0` 的裸原文
- [ ] 7 字节分片写出仍组回完整一帧，`text` 负载逐字保留；`TestFrameTapReassemblesChunks` 覆盖 CRLF 与分片
- [ ] 响应 id 与请求 id 对应；`uart-mcp.log` 不含哨兵串与 `"jsonrpc":"2.0"` 帧，原文日志不含 `[INFO] tool_call` 事件
- [ ] 真实进程冒烟：`serve --rpc-log` 下 stdout 只有 JSON-RPC 帧，且 `jsonrpc.tx.jsonl` 的行与 stdout 帧字节一致

### W4 投放与打包

- [ ] `packages/uart-mcp/` 无 `.go/.py/.log/.tmp` 等黑名单文件
- [ ] 3 条新软链 `test -e` 为真
- [ ] `targets.json` 字段同步正确，三次 `build_allinone.py --clean` 退出码 0
- [ ] `dist/` 三个包内均含对应 `uart_mcp`

### W5 真机验收（可选，需硬件）

> 以下 W5 记录为 **v1.0 契约下的历史真机验收**，`uart_read` / `uart_at_presets` / `uart_rs485_config` 在 v2.0 已删除或合并；参数与硬件事实（{{SERIAL_PORT}}、1500000 8N1、USB-UART、{{BOARD_DISTRO}}）仍然有效；端口、账户、口令一律以变量占位。

#### 已完成：{{SERIAL_PORT}} 只读冒烟（2026-11-16）

硬件 `{{SERIAL_PORT}}` = USB-UART（VID/PID 视适配器而定）；参数 `1500000 / 8 / N / 1 / none / rs232`。
方式：stdio MCP `tools/call` 调用交付二进制，全程**不向串口写任何字节**；跑了默认配置与显式 `--config` 两组场景。

- [x] `uart_ports` 枚举到 {{SERIAL_PORT}}，`busy=false`；`backend=native-windows`，`rs485_capability=degraded`
- [x] `uart_open` 成功，`settings` 回显 `1500000 / 8 / N / 1 / none`；`SetCommState` 后回读 DCB `BaudRate=1500000`，**驱动未静默降级**
- [x] `uart_config` 空参纯查询 `changed=false`，stderr 中 `uart_settings_changed` 次数 0
- [x] 会话生命周期：`uart_sessions` active 1 → `uart_close` → active 0；`bytes_rx=0 / bytes_tx=0`
- [x] `--config` 生效：`uart_at_presets` 由 0 → 3（ati / cpin / csq）
- [x] 只读工具 `uart_control get` / `uart_rs485_config` 查询 / `uart_devices list` / `uart_log` 正常；stdout 非 JSON 噪音 0 条
- [x] 首次 `uart_read` 2 秒 `bytes=0 / timed_out=true`（板卡静默）；后续登录交互已验证**有数据读取路径**在真机生效

W5 发现并修复：

1. `StandardBauds` 未含 1500000，`Normalize()` 直接拒绝 → 补入标准速率表；Linux 映射 `unix.B1500000`（amd64/arm64/arm/386 均存在），Windows DCB 直接写数值，均不需要 `BOTHER`。
2. `ConfigInput.TimeoutS` 的 float64 零值无法区分「未传」与「传 0」，空参查询被判为改参（`changed=true`）、清空接收缓冲并重新下发 DCB → 改为 `> 0` 判空，同步修正 §6.5 契约。
3. 补强：Windows `applyDCB` 在 `SetCommState` 后回读 DCB，速率不符时打 `baudrate_mismatch` 警告（§9.5 不静默假装成功）。
4. `uart_close` 契约声明 `bytes_rx` / `bytes_tx`，但 `CloseHandler` 从未填充，恒为 0 → 关闭前取 `Session.Snapshot()`（单会话）或 `Store.List` 累加（`all:true`）。
5. `SendInput.WaitMS` 的 int 零值使「未传」与「显式 0（不等）」不可区分，`waitMS == 0` 被改成默认值 1000 → 改为 `*int`，契约同步为「留空用默认、显式 0 不等」。
6. `uart_read` 的 `duration_s` 在 §6.7 只写「等待秒数」，易误解为采集窗口；实为等待首字节的最长时间，收到任意字节即返回 → 补充 §6.7 语义与多次 read 拼接指引（行为沿用参考实现 `any` 语义，不改代码）。

#### 已完成：{{SERIAL_PORT}} 登录交互（2026-11-16，用户授权写入）

- [x] `uart_send` hex `0d`（回车，1 B）→ 响应 `\r\n{{BOARD_DISTRO}} login: `（21 B）
- [x] `uart_send` text + `line_ending=cr`（账户 hex，3 B）→ 响应 `{{SERIAL_USER}}\r\nPassword: `（14 B）
- [x] 提交口令后收到 `Login incorrect`，getty 重新打印 login 提示
- [x] 由此确认 **1500000 8N1 双向收发、text/hex 两种负载、行尾编码、帧等待**全部在真机生效
- [x] 会话已 `uart_close`，未留下登录态；stdout 非 JSON 噪音 0 条
- [x] `{{SERIAL_USER}}` 首次提交的账户不符：板卡是 **{{BOARD_DISTRO}}**（OpenWrt 系）。未二次猜测口令（避免触发 PAM 锁定）；用户提供 `{{SERIAL_USER}}` 账户及 `{{SERIAL_PASSWORD}}` 后完整认证通过，见下节。

#### 已完成：{{SERIAL_USER}} 账户完整认证与 shell 交互（2026-11-16，用户提供凭据）

先 `exit` 登出到 getty，回车唤醒 `{{BOARD_DISTRO}} login:`，再走完整认证序列；账户口令不写入文档、日志与结果文件。

- [x] `uart_send` hex `0d` → `\r\n{{BOARD_DISTRO}} login: `（21 B）；text + `line_ending=cr`（账户+\r 的 hex，5 B）→ `{{SERIAL_USER}}\r\nPassword: `（16 B）
- [x] 提交口令 → {{BOARD_DISTRO}} ASCII banner + `{{SERIAL_USER}}@{{BOARD_DISTRO}}:~# `（1231 B），**凭据正确，认证成功**
- [x] 登录后 `uname -a`（9 B）→ `Linux {{BOARD_DISTRO}} 6.1.141 #1 SMP Wed Jun  3 08:28:46 CST 2026 aarch64 GNU/Linux`，验证 shell 命令交互与输出读取
- [x] `uart_read` 语义实证：`uname -a` 首轮只拿到终端回显 19 B，命令输出 132 B 留在缓冲由下一次 read 取走；交互输出需多次 read 拼接（§6.7 已澄清）
- [x] `uart_send` 显式 `wait_ms=0` 全程 `response_bytes=0`，响应完整交给 `uart_read`
- [x] `uart_close` 回显 `bytes_rx=1419 / bytes_tx=29`；`exit` 登出后未留下登录态；stdout 非 JSON 噪音 0 条
- [x] 板卡事实：{{BOARD_DISTRO}}（OpenWrt 系），内核 `6.1.141`，`aarch64`；console 需账户认证，`{{SERIAL_USER}}` 为有效用户

剩余（需硬件条件）：

- [x] 真实 console 收发一致（hex 回车 / text 指令 / 响应解析）、登录认证与 shell 交互
- [ ] RS485 半双工：示波器抓 RTS/DE 与 TX 波形，记录实测延时并附报告
- [ ] AT 指令对真实模组返回 `OK` 且 `+CME ERROR` 错误码可提取
- [ ] 虚拟机：Windows com0com / Linux socat 虚拟串口对端到端
