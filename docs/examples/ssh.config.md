# uart-mcp 工具使用指南

> **定位**：讲 `uart_*` 工具怎么用。主线案例是「只有串口、目标机还没有 SSH 时，开通 SSH 访问」，其交互配方适用于任意串口 shell 运维任务。
> **契约来源**：[`../spec.md`](../spec.md) §6（13 个工具的入参 / 返回 / 错误码）是唯一事实来源，本文不重复契约全文。
> **真机基线**：COM13（USB-SERIAL CH340）/ `1500000 8 N 1 none rs232` / FriendlyWrt（OpenWrt 25.12.4, aarch64）。文中参数与结论均在该板实测通过。
> **本文不自动执行任何操作**，也不含任何凭据。

---

## 1. 接入（一次性）

`~/.workbuddy/mcp.json` 的 `mcpServers` 中加一条，与 `code/.mcp.json.example` 同源：

```json
"uart-mcp": {
  "command": "E:/meanshe/arm-devtool-mcp/arm-devtool/tools/mcp/packages/uart-mcp/bin/win-amd64/uart_mcp.exe",
  "args": ["serve", "--config", "E:/meanshe/arm-devtool-mcp/arm-devtool/tools/mcp/packages/uart-mcp/config/uart-mcp.conf"],
  "env": { "UART_MCP_LOG_LEVEL": "info" }
}
```

| 要点 | 原因 |
|---|---|
| `command` 用实体二进制，不用 `tools/mcp/bin/win-amd64/` 软链 | 避免 Windows 宿主对 symlink 的解析差异；Linux 宿主换 `bin/linux-amd64/uart_mcp` 并去掉 `.exe` |
| `--config` 用绝对路径 | MCP 子进程工作目录不固定；相对 `./config/uart-mcp.conf` 落空会**静默回退内置默认值**（AT 预设从 3 个变 0 个） |
| 日志级别放 `env` / `--log-level` | 日志只走 stderr，stdout 全部留给 JSON-RPC；排障时改 `debug` |

新配置**不会自动激活**：在连接器管理页右上角的自定义连接器入口点「信任」启用，必要时重开会话。启用后工具清单出现 `mcp__uart-mcp__*`，此后所有串口动作由 WorkBuddy 直接 `tools/call` 发起，**不要写脚本驱动 stdio，也不要借 `ssh-mcp` 等别的通道**。

---

## 2. 13 个工具怎么选

| 工具 | 作用 | 用在什么时候 |
|---|---|---|
| `uart_ports` | 枚举端口、VID/PID、`busy` | 每次任务第一步 |
| `uart_open` | 打开串口、建立 `session` | 建会话；返回里 `settings` 要回读核对 |
| `uart_send` | text / hex 发送，可等待响应 | 发命令、唤醒、送凭据 |
| `uart_read` | 取走并清空接收缓冲 | 收输出；**一条命令要多次读** |
| `uart_log` | 查历史接收记录（只读、不清空） | 输出疑似丢失时 `grep` 兜底 |
| `uart_sessions` | 列出会话与统计 | 确认会话存活、排查残留 |
| `uart_close` | 关闭会话（支持 `all`） | 任务收尾；返回 `bytes_rx` / `bytes_tx` |
| `uart_config` | 运行中改串口参数 | **慎用在 console 会话**：改参会 drain 缓冲，可能丢掉未读的输出；空参调用才是纯查询 |
| `uart_control` | DTR / RTS 的 set / reset / pulse / get | console 场景只用 `action=get`，不要动控制线 |
| `uart_devices` | 端口别名登记 | 固定设备名时简化 `port` |
| `uart_rs485_config` | RS232/RS485 模式与方向控制 | 仅 RS485 链路；改前须看 spec §9.3 / §9.4 |
| `uart_at_presets` / `uart_at_run` | AT 指令预设、同步匹配与重试 | **AT 模组专用，不是 shell**；`uart_at_run` 超时/重试耗尽是正常结果而非异常 |

console 类任务只需前 7 个。RS485、控制线、AT 三组不要因为「工具存在」就去调用。

---

## 3. 核心配方：在 console 上跑一条命令并拿全输出

### 3.1 建会话与登录

1. `uart_ports({"include_busy": false})` — 确认端口存在且 `busy=false`。
2. `uart_open` — 参数必须显式给全，别依赖默认 115200：

```json
{
  "port": "COM13",
  "baudrate": 1500000,
  "bytesize": 8,
  "parity": "N",
  "stopbits": 1,
  "flow_control": "none",
  "mode": "rs232",
  "timeout_s": 1
}
```

3. `uart_send({"session":"$SID","hex":"0d","wait_ms":0})` — **唤醒 getty**。`uart_open` 会清空接收缓冲，getty 不会主动重发 `login:`。
4. `uart_read` × 2~4 拼接，按初态分支：见 `login:` → 发账户；见 `Password:` → 发 `{{SERIAL_PASSWORD}}`；见 `# ` / `root@` → 已在 shell，直接进任务。账户与口令都用 `{"text":"...","line_ending":"cr","wait_ms":0}`，实测 `root\r`（`726f6f740d`）才被 getty 接受。

> 认证失败只试一次，不枚举账户口令（PAM 锁定风险）。口令只在本轮对话取用，不写入报告、日志、结果文件，工具返回的 `sent_hex` 同样按敏感值处理。

### 3.2 一条命令 = 排空 → 发送 → 收敛 → 判定

| 步 | 工具调用 | 要点 |
|---|---|---|
| ① 排空 | `uart_read({"session":"$SID","duration_s":0,"clear":true})` × 2 | 清掉上一条命令仍在路上的分片，避免输出错位 |
| ② 发送 | `uart_send`，模板见下 | `wait_ms=0` 必须**显式**传 0；`line_ending="cr"` |
| ③ 收敛 | 循环 `uart_read({"session":"$SID","duration_s":0.3})`，按序拼接 `text` | 命中 `__END__RC=\d+` 后继续读到连续 2 次空读，取走尾部 ANSI 与提示符；`max_reads=80` 仍不收敛就报「输出未收敛」并停 |
| ④ 判定 | 剥离 `\x1b[...` 序列 → 正则取 RC 与正文 | RC≠0 视为「命令模板与该固件不兼容」，停下来按板卡实际能力调整，不要照抄 |

发送模板（`<CMD>` 换成板端单行命令）：

```json
{
  "session": "$SID",
  "text": "<CMD>; echo \"__EN\"\"D__RC=$?\"",
  "line_ending": "cr",
  "wait_ms": 0
}
```

板端实际收到的文本形如 `uname -a; echo "__EN""D__RC=$?"`。**marker 必须拆开写**：终端会回显整条命令行，若写成 `echo "__END__RC=$?"`，回显里的字面串会被误当成结束标记，第一次 read 就骗停，后续每条命令读到的都是上一条输出。同一类问题还包括「从输出判断规则是否已存在」——裸字符串 `in` 判定必然被回显骗过，要拆命令行（`'Allow-SSH''LAN'`）并用配置行正则 `firewall\.@rule\[\d+\]\.name='...'` 判定。

长输出命令（`uci show firewall` 约 4 KB、按 32 B 分 100+ 片）先用 `grep` / `head` 收窄，否则会耗尽 read 次数、尾部残留污染下一条命令。

### 3.3 为什么是这些参数（真机经验，踩过的坑都在这里）

| 经验 | 依据 |
|---|---|
| `uart_read.duration_s` 是「等首字节的最长时间」，**不是采集窗口** | `WaitBytes` 收到任意字节就取走当前缓冲立即返回；实测 `uname -a` 首轮只拿到 19 B 回显，132 B 输出落在下一次 read |
| `uart_send` 一律 `wait_ms=0` | `wait_mode=any` 收到首字节即成帧，会截断交互输出；响应全部交给 `uart_read` |
| 登录后 banner 分片到达（实测 1231 B / 32 B 一块） | 固定次数 read 会截断在 `root@...#` 之前 → 用「命中哨兵 + 连续空读」收敛，别数次数 |
| 输出带 ANSI（`\x1b[?2004h` 括号粘贴模式） | 拼接后先剥离转义再判提示符 |
| `uart_log(grep=...)` 只读不清空 | 输出疑似丢失时查历史记录兜底，不要靠重发命令 |
| 快照要收窄、命令前要排空 | 4 KB 输出 + `max_reads=30` 曾导致 `nft` 命令读到上一条 `firewall.docker` 残留 |
| 存在性判定用正则，别用连续串 | nft 实际规则是 `tcp dport 22 counter packets 0 bytes 0 accept`，`grep -c 'tcp dport 22 accept'` 返回 0 |
| stdout 必须纯净 | stdio 模式 stdout 被 JSON-RPC 独占；发现非协议文本当作传输故障 |

### 3.4 收尾

`exit` 登出 → `uart_close({"session":"$SID"})` → 核对返回里的收发统计。进程退出时服务也会自动关闭会话并恢复 RTS / RS485 状态，但显式关闭便于留痕。

---

## 4. 案例：用这套配方开通 SSH

### 4.1 流程

`建会话 → 检查（系统 / SSH 服务 / 接口 / 防火墙）→ 条件分支 → 最小改动 → 回读 → 跨主机验收 → 回滚预案`。**每一步先给检查结论再决定是否写**，不是照着命令表硬跑。任何写操作前留 before 快照，写后回读 after 并给出差异。

### 4.2 检查命令与判据（只读）

| 阶段 | 命令（均按 §3.2 模板发送） | 判据 |
|---|---|---|
| 系统 | `uname -a`、`cat /etc/openwrt_release`、`cat /etc/os-release`、`command -v uci; command -v apk; command -v opkg` | 多证据判定 OpenWrt 衍生版；证据不足即停。OpenWrt 25.12 起 `opkg` 被 `apk` 取代，两者都要探测 |
| SSH 服务 | `ps w \| grep -E '[d]ropbear\|[s]shd'`、`netstat -tlnp \| grep ':22 ' \|\| ss -ltnp \| grep ':22 '`、`uci show dropbear` | 先探测实现（OpenWrt 默认 **dropbear**，不是 `sshd`），再确认「进程存在 **且** 22 监听」。两项都满足才跳过启用 |
| 接口 | `ip -4 addr show`、`uci show network.lan`、`uci show network \| grep -E 'device\|proto\|ipaddr'` | LAN 实际以 `network.lan.device` 为准，**不能按字面把 `eth0` 当 LAN**；`NO-CARRIER` / DOWN 属停止条件 |
| 防火墙 | `uci show firewall \| grep -E 'zone\|input\|name'`、`nft list chain inet fw4 input_<zone>` | 按**目标接口所属 zone** 的 `input` 判定，不看 `defaults`；`iptables -S` 看不到 fw4 的 nftables 规则。`uci show firewall.@zone` 在实测固件报 `Invalid argument`，用全量 grep |

未运行时才做 `/etc/init.d/dropbear enable` + `start`（两者都要，否则重启失效）；已运行时 `changed[]` 应为空。

### 4.3 真机上验证成功的三条结论

1. dropbear 已在 `0.0.0.0:22` + `:::22` LISTEN 且自启，`PasswordAuth` / `RootPasswordAuth` 均为 `on` → **服务侧零改动**。
2. `defaults.input='ACCEPT'` 是**假阳性**。`firewall4` 按 zone 生成显式 `input_<zone>` 链，zone 的 `input` 覆盖 defaults；本板 `eth0` 挂在 WAN zone（`input='REJECT'`），TCP SYN 走 `input_wan → reject_from_wan → handle_reject` 被 `reject with tcp reset` 打回，主机侧表现为 `Connection refused`。`ping` 能通只因 ICMP 被单独放行——**ping 通推不出 TCP 通**。
3. 板侧「进程 + 监听 + 配置」三项全绿，不等于外部可达；**跨主机实测才是最终判据**。

### 4.4 实际执行（用户显式授权后，仅 9 条命令、1 条规则）

`defaults`、zone 的 `input`、dropbear 配置、接口地址、静态路由均未动；未 reboot、未关防火墙、未开放 `0.0.0.0/0`。规则限定 RFC1918 内网源网段，只需放行单台主机时可改成 `<主机IPv4>/32`。

```sh
uci add firewall rule                                  # -> cfg1092bd
uci set 'firewall.@rule[-1].name=Allow-SSH-LAN172'
uci set 'firewall.@rule[-1].src=wan'
uci set 'firewall.@rule[-1].src_ip=172.16.40.0/24'
uci set 'firewall.@rule[-1].proto=tcp'
uci set 'firewall.@rule[-1].dest_port=22'
uci set 'firewall.@rule[-1].target=ACCEPT'
uci commit firewall
/etc/init.d/firewall reload
```

回读：`nft list chain inet fw4 input_wan` 中，链尾 `jump reject_from_wan` **之前**出现 `ip saddr 172.16.40.0/24 tcp dport 22 ... accept comment "!fw4: Allow-SSH-LAN172"`。

验收（原先失败的那条链路）：`Test-NetConnection -Port 22` 由 False → **True**；TCP banner 为 `SSH-2.0-dropbear`；`ssh -p 22 root@172.16.40.127` 从 `Connection refused` 变为进入认证阶段并可端到端登录，远程 `uname -a` / `id -un` / `DISTRIB_ID='OpenWrt'` 均正常。

回滚（section id 重启后会变，先按名称定位）：

```sh
uci show firewall | grep -E "@rule\[[0-9]+\].name='Allow-SSH-LAN''172'"
uci delete firewall.<实际 section>
uci commit firewall
/etc/init.d/firewall reload
nft list chain inet fw4 input_wan | grep 'Allow-SSH-LAN172'   # 应无输出
```

> 该 WAN 侧放行是本次任务中用户明确授权「必须用 uart-mcp 完成开通」的**例外**，不是通用许可。换环境仍应默认停止并报告，优先走 LAN 口（`br-lan` / `192.168.2.1`，LAN zone 默认 `input=ACCEPT`，零配置改动）。

---

## 5. 铁律

1. 唯一通道是串口；SSH 建起来之前禁止假设 `ssh` / `scp` 或到目标机的网络连接。
2. 凭据不落盘、不回显、不进报告；认证失败只试一次。
3. 检查 → 分支 → 最小改动 → 回读；能不动配置就不动，写前说明「改什么 / 影响什么 / 怎么回滚」。
4. 放行限定 `tcp/22` + 具体源网段；不改 zone `input`、不改全局 `defaults`、不关防火墙、不暴露公网。
5. 改 root 口令、装包、设静态 IP、reboot、firstboot、刷机，以及需要动 WAN / 全局防火墙才能放行的情形，均属**停止并请示**；只有用户显式授权才解除。
6. 禁止交互式命令（`vi` / `passwd` / 多行 `cat >` / `top`）；用 `uci`、单行 `echo`、非交互命令替代。
7. 同一命令连续 2 次超时或输出未收敛、权限错误、只读文件系统 → 立即停止并报告原因。
8. 跨主机验收由另一台同网段主机执行；串口侧不能自证，报告里据实写 `pass` / `fail` / `pending`，不得把已知失败标成通过。

---

## 6. 速查：症状 → 处理

| 症状 | 处理 |
|---|---|
| 打开后乱码 / 无输出 | 核对 `settings` 回显的波特率，1500000 必须显式传；Windows 驱动静默降速会打 `baudrate_mismatch` 警告 |
| 收不到 `login:` | `uart_open` 清空了缓冲 → 发 `hex="0d"` 唤醒 |
| 只拿到半句、输出分两次到 | 多次 `uart_read` 拼接；`duration_s` 是等首字节，不是采集窗口 |
| 命令 A 读到命令 B 的内容 | 命令前 `clear=true` 连续空读排空；长快照用 `grep` + `head` 收窄、`max_reads` 提到 80 |
| 幂等判定误判「规则已存在」 | 命令行拆 marker + 用配置行正则，别用裸 `in`；与哨兵拆分同源 |
| 输出疑似丢失 | `uart_log(grep=...)` 只读兜底，不要重发命令 |
| `Connection refused`（TCP RST） | 按目标接口查 zone → `nft list chain inet fw4 input_<zone>` → 看 `reject ... with tcp reset`；勿用 `iptables -S` 下结论 |
| `Connection timed out` | 方向不同：查 DROP 规则、路由、物理链路 |
| 疑似改参后输出异常 | `uart_config` 改参会 drain 缓冲；空参才是纯查询（`changed=false`） |

---

本文在源码仓 `docs/examples/`，不进发行包（如需随包分发，按 `编译规范.md §6.5` 修改 `packaging/targets.json`）。文件名中的 `ssh.config` 指「SSH 开通配置」这一任务，不是 OpenSSH 的 `~/.ssh/config`。
