# uart-mcp 工具使用指南（多串口别名 + 双工模型 v3.0）

> **定位**：讲 `uart_*` 工具怎么用。主线案例是「只有串口、目标机还没有 SSH 时，开通 SSH 访问」，其交互配方适用于任意串口 shell 运维任务。
> **契约来源**：[`../spec.md`](../spec.md) §4 / §5 / §6（配置别名、10 个工具的入参 / 返回 / 错误码）是唯一事实来源，本文不重复契约全文。
> **选路规则**：`uart_ports` 的 `aliases[].description` 是判断与哪路串口通信的依据；别名就是 `session`，全程不再有 `s1` 之类不透明 id。
> **示例基线**：`{{SERIAL_PORT}}`（USB-UART）/ `{{BAUDRATE}} 8 N 1 none rs232` / `{{BOARD_DISTRO}}`（OpenWrt 衍生版, aarch64）。参数与结论来自一次真机验收，现场值按 §0 替换。
> **本文不自动执行任何操作**，也不含任何凭据。

---

## 0. 变量约定

本文所有现场相关值一律用 `{{VAR}}` 占位，公开仓库不含任何真实路径、网段、账户或凭据；照做前按现场替换为实际值。shell 示例中同一变量写成 `$VAR`（如 `$LOG_DIR` 对应 `{{LOG_DIR}}`），命令块里的 `{{...}}` 是待替换文本、不是 shell 语法。

| 变量 | 含义 | 取值口径 |
|---|---|---|
| `{{MCP_BIN}}` | MCP 服务端二进制绝对路径 | Windows 带 `.exe`，Linux 不带 |
| `{{MCP_CONF}}` | 端口声明配置文件绝对路径 | 与 `--config` 一致 |
| `{{LOG_DIR}}` | 运行 / 交互 / 协议原文日志目录 | 对应 `UART_MCP_LOG_DIR` |
| `{{CAPTURE_DIR}}` | 串口采集目录 | 对应 `UART_MCP_CAPTURE_DIR`，必须避开安装态 |
| `{{SERIAL_PORT}}` | 调试串口设备名 | Linux `/dev/ttyUSB<N>`，Windows `COM<N>` |
| `{{PORT_SANITIZED}}` | 端口名中非 `[A-Za-z0-9_-]` 替换为 `_` 后的文件名片段 | 由采集层 `sanitize()` 生成 |
| `{{BAUDRATE}}` | 串口波特率 | 以板卡资料为准 |
| `{{BOARD_DISTRO}}` | 板卡发行版 / 登录 banner 标识 | 以 `uname -a` / `/etc/os-release` 回读为准 |
| `{{SERIAL_USER}}` / `{{SERIAL_PASSWORD}}` | console 登录账户 / 口令 | 现场提供，绝不落盘 |
| `{{BOARD_IP}}` | 板卡对端 IPv4 | RFC1918 内网地址 |
| `{{CLIENT_IP}}` | 发起跨主机验收的主机 IPv4 | RFC1918 内网地址 |
| `{{LAN_SUBNET}}` | 放行 `tcp/22` 的源网段 | RFC1918 网段 + CIDR |
| `{{LAN_BRIDGE_IP}}` | 板卡 LAN 桥地址 | RFC1918 内网地址 |
| `{{WAN_IFACE}}` | 目标接口名 | 以 `uci show network` 回读为准，不能按字面猜 |
| `{{RULE_NAME}}` | 防火墙规则名 | 自定义可辨识名称 |
| `{{SECTION_ID}}` | `uci add` 返回的 section id | 每次生成不同，先按名称定位 |

---

## 1. 接入（一次性）

`~/.workbuddy/mcp.json` 的 `mcpServers` 中加一条，与 `code/.mcp.json.example` 同源：

```json
"uart-mcp": {
  "command": "{{MCP_BIN}}",
  "args": ["serve", "--config", "{{MCP_CONF}}"],
  "env": { "UART_MCP_LOG_LEVEL": "info", "UART_MCP_LOG_DIR": "{{LOG_DIR}}" }
}
```

| 要点 | 原因 |
|---|---|
| `command` 用实体二进制，不用 `tools/mcp/bin/win-amd64/` 软链 | 避免 Windows 宿主对 symlink 的解析差异；Linux 宿主换 `bin/linux-amd64/uart_mcp` 并去掉 `.exe` |
| `--config` 用绝对路径 | MCP 子进程工作目录不固定；相对路径落空会**静默回退内置默认值**（别名目录变空，agent 无法选路） |
| 日志级别放 `env` / `--log-level` | 服务端运行日志只走 stderr，stdout 全部留给 JSON-RPC |
| `UART_MCP_LOG_DIR` 让交互日志可查 | 不设则只写 stderr，MCP 客户端可能丢弃；详见 §1.3 |
| `UART_MCP_RPC_LOG=1` 按需临时开启 | 排查「WorkBuddy 到底发了什么报文」时才开，原文含负载；详见 §1.4 |

把 `{{MCP_BIN}}` / `{{MCP_CONF}}` / `{{LOG_DIR}}` 换成现场绝对路径（Windows 二进制带 `.exe`，Linux 去掉）；`~` 前缀由服务端 `ExpandHome` 展开。

新配置**不会自动激活**：在连接器管理页右上角的自定义连接器入口点「信任」启用，必要时重开会话。启用后工具清单出现 `mcp__uart-mcp__*`，此后所有串口动作由 WorkBuddy 直接 `tools/call` 发起，**不要写脚本驱动 stdio，也不要借 `ssh-mcp` 等别的通道**。

### 1.1 配置文件：声明串口与别名

配置文件只做一件事——声明要用的串口，其余全部走内置默认（高级项按需用环境变量覆盖）：

```ini
[port.console]
port = /dev/ttyUSB0
baudrate = 1500000
description = ARM 板卡调试串口，登录 console

[port.mcu]
port = /dev/ttyS1
baudrate = 115200
description = 示例串口，改成实际端口后启用
```

| 规则 | 说明 |
|---|---|
| 一个 `[port.<别名>]` 段 = 一路串口 | 段内 `port` 必填；`baudrate` / `bytesize` / `parity` / `stopbits` / `flow_control` / `mode` / `timeout_s` 可选，未写用内置默认 |
| `description` 给 agent 看 | 写清板卡型号、用途、是否登录 console；agent 靠它判断该跟哪路通信，而非猜 `COM` 编号 |
| 别名即会话 id | `uart_open {port:"console"}` 返回 `session="console"`；此后 `uart_send` / `uart_log` / `uart_config` / `uart_close` 全用这个别名 |
| 多串口并行 | 多个别名可同时打开，各自有独立的追加日志、seq 游标、采集文件，互不干扰 |
| 别名只在配置里声明 | `uart_devices` 只读列目录，不提供运行时写入；改配置后需重启 MCP 服务 |

`uart_ports` 返回的 `aliases[]` 带 `present`（端口当前是否接入）、`active`（是否已建会话）、`session`（等于别名）；`uart_devices` 返回同一份目录加 `config_file`。`present=false` 的别名不要选。

### 1.2 采集落盘（自动，无需额外工具）

`uart_open` 即开始实时采集，返回 `capture_raw` / `capture_jsonl`：

| 文件 | 内容 | 用途 |
|---|---|---|
| `{{CAPTURE_DIR}}/console-{{PORT_SANITIZED}}.raw` | 纯原始字节流 | `tail -F` 实时看 console，所见即终端 |
| `{{CAPTURE_DIR}}/console-{{PORT_SANITIZED}}.jsonl` | 每行 `seq/t/dir/len/text` | `grep -nE` / `jq`，与 `uart_log` 同一份数据 |

文件名的前缀是会话 id（别名），多路串口天然分开。目录由 `UART_MCP_CAPTURE_DIR` 配置（默认家目录，**必须避开安装态**），权限 0700/0600；`CAPTURE_MAX_BYTES` 触发轮转后用 `tail -F`（跟文件名）而非 `tail -f`。长期观察请设 `UART_MCP_SESSION_TTL_S=0`，否则空闲回收会关掉会话、停止采集。

### 1.3 工具交互日志（与串口数据日志分开）

每次 `tools/call` 完成，服务端在**运行日志通道**写一行 `tool_call`，可用 `tail -F` / `grep` 查：

```sh
tail -F "$LOG_DIR/uart-mcp.log"
grep 'tool_call' "$LOG_DIR/uart-mcp.log" | tail -20
```

```text
2026-12-18T16:48:59Z [INFO] tool_call tool=uart_send ok=true elapsed_ms=0
2026-12-18T16:48:59Z [INFO] tool_call tool=uart_log ok=false code=INVALID_ARG elapsed_ms=0
```

落盘由 `UART_MCP_LOG_DIR`（或 `--log-file`）决定；留空只写 stderr，MCP 客户端可能丢弃，需要可查的交互日志就设该目录。设 `UART_MCP_LOG_LEVEL=debug` 会追加 `tool_call_args`，**只按白名单记** `session` / `port` / `since_seq` / `dir` 等元数据，`text` / `hex` / 口令一律不落盘。

交互日志与服务端事件共用 `uart-mcp.log`，**不进 `*.jsonl`**，所以 `uart_log` 查不到、也不该查到。排查「agent 调了哪些工具、哪次报错」用它；排查「板子输出了什么」用 §1.2 的采集文件。

### 1.4 JSON-RPC 2.0 原文日志（排查协议层问题）

`tool_call` 只有元数据。要确认 WorkBuddy 到底发了什么报文，按需**临时**开启原文日志（默认关闭）：在 `mcp.json` 的 `env` 加 `"UART_MCP_RPC_LOG": "1"`，或给 `serve` 加 `--rpc-log`，然后重开会话。

```sh
grep '"name":"uart_send"' "$LOG_DIR/jsonrpc.rx.jsonl"
tail -F "$LOG_DIR/jsonrpc.tx.jsonl"
```

| 文件 | 内容 |
|---|---|
| `$LOG_DIR/jsonrpc.rx.jsonl` | 客户端→服务端：握手、通知、`tools/call` 请求原文 |
| `$LOG_DIR/jsonrpc.tx.jsonl` | 服务端→客户端：响应原文；每行与 stdout 上的 JSON-RPC 帧字节一致 |

每行一条裸 JSON-RPC 2.0 报文（`grep` / `jq` 直接可用）；分片会先组回完整帧，不截断、不脱敏。**原文含 `text` / `hex`，登录时可能含账户口令**：开启时打 `rpc_log_sensitive` warn，目录 0700 / 文件 0600，排障结束即删文件。目录默认跟随 `UART_MCP_LOG_DIR`，可用 `UART_MCP_RPC_LOG_DIR` / `--rpc-log-dir` 改；`--http` 模式不落原文并告警。

---

## 2. 10 个工具怎么选（8 核心 + 2 可选）

| 工具 | 作用 | 用在什么时候 |
|---|---|---|
| `uart_ports` | 枚举端口、VID/PID、`busy`，并给出 `aliases[]` 目录 | 每次任务第一步：先按 `description` 选别名 |
| `uart_open` | `port` 传别名，建立同名 `session` 并自动开始采集 | 建会话；回读 `settings` 与 `capture_raw` |
| `uart_send` | **纯写** text / hex，返回 `tx_seq` | 发命令、唤醒、送凭据；不等响应 |
| `uart_log` | 查追加日志（唯一读入口） | 所有「看输出」场景；正则 / seq 增量 / 长轮询 |
| `uart_sessions` | 列出会话、统计与 `capture_*` 状态 | 确认采集正常、排查残留会话 |
| `uart_close` | 关闭会话（支持 `all`） | 任务收尾；**日志文件保留** |
| `uart_config` | 查/改串口与 RS485 参数 | 空参纯查询；带参改参会重下发 DCB，慎用在 console |
| `uart_control` | DTR / RTS set / reset / pulse / get | console 场景只用 `action=get` |
| `uart_devices`（可选） | 列出配置别名目录与活动会话 | 想确认有哪些路串口、哪路在位时 |
| `uart_at_run`（可选） | AT 指令同步匹配与重试 | **AT 模组专用，不是 shell**；超时/重试耗尽是正常结果 |

`uart_read` / `uart_at_presets` / `uart_rs485_config` 已删除或合并；不要因为旧配方里出现过就去调用。

---

## 3. 双工配方：发命令与读日志互不阻塞

**模型**：`uart_send` 只写不读，返回 `tx_seq`；`uart_log` 只读不消费，用 `since_seq` 反复增量读。人侧 `tail -F` 与 agent 侧 `uart_log` 读同一份落盘数据，互不干扰。多路串口按别名各跑一条链：`uart_send {session:"console"}` 与 `uart_send {session:"mcu"}` 互不阻塞。

### 3.1 建会话与登录

1. `uart_ports({"include_busy": false})` — 读 `aliases[]`：按 `description` 选路，确认 `present=true` 且 `busy=false`。
2. `uart_open {port:"console"}` — 参数已在 `[port.console]` 段声明，无需每次重复传 8N1 与 `{{BAUDRATE}}`：

```json
{"port": "console"}
```

返回 `session="console"`、`alias="console"`、`port="{{SERIAL_PORT}}"`、`settings.baudrate={{BAUDRATE}}`。若要临时覆盖，显式入参优先于段内声明。

3. `uart_send({"session":"console","hex":"0d"})` — **唤醒 getty**（getty 不会主动重发 `login:`）。
4. `uart_log({"session":"console","since_seq":1,"pattern":"login:|Password:|# ","follow_s":3})` — 等到提示符；按初态分支：见 `login:` → 发账户；见 `Password:` → 发 `{{SERIAL_PASSWORD}}`；见 `# ` / `{{SERIAL_USER}}@` → 已在 shell。账户与口令用 `{"text":"...","line_ending":"cr"}`；getty 要求账户后带 `\r`，由 `line_ending=cr` 生成，不要手写 hex。

> 认证失败只试一次，不枚举账户口令（PAM 锁定风险）。口令只在本轮对话取用，不写入报告、日志、结果文件；`sent_hex` 与落盘日志同样按敏感值处理。

### 3.2 一条命令 = 发送 → 等完成 → 取全量

```json
{"session":"console","text":"<CMD>; echo \"__EN\"\"D__RC=$?\"","line_ending":"cr"}
```

`uart_send` 返回 `tx_seq=N`。随后两步：

```json
{"session":"console","since_seq":N+1,"pattern":"__END__RC=\\d+","follow_s":3,"no_echo":true}
{"session":"console","since_seq":N+1,"limit":200,"no_echo":true}
```

第一步 `follow_s` 长轮询**等到哨兵行出现或超时**（`timed_out=true` 不是错误）；第二步取这之后的全部新行，按序拼接 `lines[].text`，剥 ANSI 后正则取 RC 与正文。RC≠0 视为「命令模板与该固件不兼容」，停下来按板卡实际能力调整。

**为什么还要拆 marker**：终端会回显整条命令行，写成 `echo "__END__RC=$?"` 时回显里的字面串会被误当结束标记。`no_echo` 用已登记的 TX 行文本排除回显，配合配置行正则（如 `firewall\.@rule\[\d+\]\.name='...'`）做存在性判定，别用裸字符串 `in`。

长输出命令（`uci show firewall` 约 4 KB、按 32 B 分 100+ 片）先用 `grep` / `head` 收窄，或提高 `limit`；服务侧已按行合并分片，不会再出现跨片漏命中。

### 3.3 参数经验（真机踩过的坑）

| 经验 | 依据 |
|---|---|
| `since_seq = tx_seq + 1` 是唯一游标 | 追加日志只读不消费，可重复查、可分段读；不需要 `clear` / 排空 |
| `tx_seq` 在写之前取 | 响应可能与写返回同步到达，发送后再取游标会漏掉第一行 |
| `follow_s` 是等匹配行的长轮询，不是固定 sleep | 无匹配行时服务端等到新行或超时；只吐静止半行、不切碎连续分片，上限受 `MAX_READ_S` 钳位 |
| `no_echo` 排除命令行回显 | 终端回显整条命令行，裸字符串包含判定必被欺骗 |
| 输出带 ANSI（`\x1b[?2004h` 括号粘贴模式） | 拼接后先剥离转义再判提示符 |
| `capture_dropped` / `capture_error` 要回读 | 队列满或落盘失败会降级为内存日志并告警，不静默假装成功 |
| `tail -F` 与 `uart_log` 可并行 | 采集旁路不阻塞读线程，发送与查询共享同一单调 seq |
| stdout 必须纯净 | stdio 模式 stdout 被 JSON-RPC 独占；发现非协议文本当作传输故障 |

### 3.4 收尾

`exit` 登出 → `uart_close({"session":"console"})` → 核对返回里的收发统计。会话关闭只排空采集队列并 flush 残留半行，**日志文件保留**供事后 grep。

---

## 4. 案例：用这套配方开通 SSH

### 4.1 流程

`建会话 → 检查（系统 / SSH 服务 / 接口 / 防火墙）→ 条件分支 → 最小改动 → 回读 → 跨主机验收 → 回滚预案`。每一步先给检查结论再决定是否写；任何写操作前留 before 快照，写后回读 after 并给出差异。

### 4.2 检查命令与判据（只读）

| 阶段 | 命令（均按 §3.2 模板发送） | 判据 |
|---|---|---|
| 系统 | `uname -a`、`cat /etc/openwrt_release`、`cat /etc/os-release`、`command -v uci; command -v apk; command -v opkg` | 多证据判定 OpenWrt 衍生版；证据不足即停。OpenWrt 25.12 起 `opkg` 被 `apk` 取代，两者都要探测 |
| SSH 服务 | `ps w \| grep -E '[d]ropbear\|[s]shd'`、`netstat -tlnp \| grep ':22 ' \|\| ss -ltnp \| grep ':22 '`、`uci show dropbear` | 先探测实现（OpenWrt 默认 **dropbear**，不是 `sshd`），再确认「进程存在 **且** 22 监听」 |
| 接口 | `ip -4 addr show`、`uci show network.lan`、`uci show network \| grep -E 'device\|proto\|ipaddr'` | LAN 实际以 `network.lan.device` 为准，**不能按字面把 `eth0` 当 LAN** |
| 防火墙 | `uci show firewall \| grep -E 'zone\|input\|name'`、`nft list chain inet fw4 input_<zone>` | 按**目标接口所属 zone** 的 `input` 判定，不看 `defaults`；`iptables -S` 看不到 fw4 的 nftables 规则 |

未运行时才做 `/etc/init.d/dropbear enable` + `start`（两者都要，否则重启失效）；已运行时 `changed[]` 应为空。

### 4.3 真机上验证成功的三条结论

1. dropbear 已在 `0.0.0.0:22` + `:::22` LISTEN 且自启，`PasswordAuth` / `RootPasswordAuth` 均为 `on` → **服务侧零改动**。
2. `defaults.input='ACCEPT'` 是**假阳性**。`firewall4` 按 zone 生成显式 `input_<zone>` 链，zone 的 `input` 覆盖 defaults；目标接口 `{{WAN_IFACE}}` 挂在 WAN zone（`input='REJECT'`），TCP SYN 走 `input_wan → reject_from_wan → handle_reject` 被 `reject with tcp reset` 打回，主机侧表现为 `Connection refused`。`ping` 能通只因 ICMP 被单独放行——**ping 通推不出 TCP 通**。
3. 板侧「进程 + 监听 + 配置」三项全绿，不等于外部可达；**跨主机实测才是最终判据**。

### 4.4 实际执行（用户显式授权后，仅 9 条命令、1 条规则）

`defaults`、zone 的 `input`、dropbear 配置、接口地址、静态路由均未动；未 reboot、未关防火墙、未开放 `0.0.0.0/0`。规则限定 RFC1918 内网源网段，只需放行单台主机时可改成 `{{CLIENT_IP}}/32`。下方命令块先按 §0 替换 `{{...}}` 再执行。

```sh
uci add firewall rule                       # 输出即 {{SECTION_ID}}，回滚时按名称重新定位
uci set 'firewall.@rule[-1].name={{RULE_NAME}}'
uci set 'firewall.@rule[-1].src=wan'
uci set 'firewall.@rule[-1].src_ip={{LAN_SUBNET}}'
uci set 'firewall.@rule[-1].proto=tcp'
uci set 'firewall.@rule[-1].dest_port=22'
uci set 'firewall.@rule[-1].target=ACCEPT'
uci commit firewall
/etc/init.d/firewall reload
```

回读：`nft list chain inet fw4 input_wan` 中，链尾 `jump reject_from_wan` **之前**出现 `ip saddr {{LAN_SUBNET}} tcp dport 22 ... accept comment "!fw4: {{RULE_NAME}}"`。

验收（原先失败的那条链路）：`Test-NetConnection -Port 22` 由 False → **True**；TCP banner 为 `SSH-2.0-dropbear`；`ssh -p 22 {{SERIAL_USER}}@{{BOARD_IP}}` 从 `Connection refused` 变为进入认证阶段并可端到端登录，远程 `uname -a` / `id -un` / `DISTRIB_ID='OpenWrt'` 均正常。

回滚（section id 重启后会变，先按名称定位）：

```sh
uci show firewall | grep -E "@rule\[[0-9]+\].name='{{RULE_NAME}}'"   # 按 §3.2 拆 marker
uci delete firewall.{{SECTION_ID}}
uci commit firewall
/etc/init.d/firewall reload
nft list chain inet fw4 input_wan | grep '{{RULE_NAME}}'   # 应无输出
```

> 该 WAN 侧放行是本次任务中用户明确授权「必须用 uart-mcp 完成开通」的**例外**，不是通用许可。换环境仍应默认停止并报告，优先走 LAN 口（`br-lan` / `{{LAN_BRIDGE_IP}}`，LAN zone 默认 `input=ACCEPT`，零配置改动）。

---

## 5. 铁律

1. 唯一通道是串口；SSH 建起来之前禁止假设 `ssh` / `scp` 或到目标机的网络连接。
2. 凭据不落盘、不回显、不进报告；认证失败只试一次。落盘日志含 console 原始流，按敏感数据处理。
3. 检查 → 分支 → 最小改动 → 回读；能不动配置就不动，写前说明「改什么 / 影响什么 / 怎么回滚」。
4. 放行限定 `tcp/22` + 具体源网段；不改 zone `input`、不改全局 `defaults`、不关防火墙、不暴露公网。
5. 改 root 口令、装包、设静态 IP、reboot、firstboot、刷机，以及需要动 WAN / 全局防火墙才能放行的情形，均属**停止并请示**；只有用户显式授权才解除。
6. 禁止交互式命令（`vi` / `passwd` / 多行 `cat >` / `top`）；用 `uci`、单行 `echo`、非交互命令替代。
7. 同一命令连续 2 次 `timed_out` 或输出未收敛、权限错误、只读文件系统 → 立即停止并报告原因。
8. 跨主机验收由另一台同网段主机执行；串口侧不能自证，报告里据实写 `pass` / `fail` / `pending`。
9. 多串口时按 `aliases[].description` 选路，别名即 `session`；不得向用途不明或 `present=false` 的别名发写命令。

---

## 6. 速查：症状 → 处理

| 症状 | 处理 |
|---|---|
| 打开后乱码 / 无输出 | 回读 `settings` 的波特率，确认别名段里 `{{BAUDRATE}}` 已声明或显式传；驱动静默降速会打 `baudrate_mismatch` 警告 |
| `aliases[]` 为空 | `--config` 路径不对或配置未加载；查 `uart_devices` 的 `config_file`，重启 MCP 服务 |
| `present=false` | 别名声明的端口当前未接入；`uart_ports` 的 `ports[]` 才是实际在位设备，改配置后再开 |
| 收不到 `login:` | 发 `hex="0d"` 唤醒；再用 `uart_log(pattern="login:", follow_s=3)` 等 |
| 只拿到半句 | 提高 `limit`，或用 `since_seq = last_seq+1` 再取一次；服务侧已行化，不需手动拼接分片 |
| 命令 A 读到命令 B 的内容 | 每条命令用独立的 `since_seq` 起点；长快照用 `grep` + `head` 收窄 |
| 幂等判定误判「规则已存在」 | `no_echo=true` + 配置行正则，别用裸字符串包含 |
| 输出疑似丢失 | `uart_log(pattern=..., tail=..., context=...)` 只读兜底，或 `grep` 落盘 jsonl；不要重发命令 |
| `capture_error` 非空 | 查目录权限 / 磁盘；`capture_dropped` 增长说明队列满，调大 `CAPTURE_QUEUE_SIZE` |
| `follow_s` 总超时 | 检查 `pattern` 是否与提示符/哨兵一致，或板卡确实静默 |
| `Connection refused`（TCP RST） | 按目标接口查 zone → `nft list chain inet fw4 input_<zone>` → 看 `reject ... with tcp reset`；勿用 `iptables -S` 下结论 |
| 疑似改参后输出异常 | `uart_config` 带参会重下发 DCB；空参才是纯查询（`changed=false`） |

---

本文在源码仓 `docs/examples/`，不进发行包（如需随包分发，按 `编译规范.md §6.5` 修改 `packaging/targets.json`）。文件名中的 `ssh.config` 指「SSH 开通配置」这一任务，不是 OpenSSH 的 `~/.ssh/config`。
