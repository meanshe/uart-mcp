# uart-mcp

An [MCP](https://modelcontextprotocol.io/) server that gives an agent full-duplex access to UART/serial ports on ARM Linux boards and embedded devices. Agents send commands and read serial output through **10 tools** over stdio or Streamable HTTP; a human can watch the same byte stream with `tail -F` at the same time.

Go implementation, one self-contained static binary (`CGO_ENABLED=0`), zero runtime dependencies on the target, and **no third-party serial-port library**. Version `0.1.0`.

[中文文档](README.zh-CN.md) · [Technical spec (single source of truth)](docs/spec.md) · [Build & usage](code/README.md) · [Tool guide with real-board case](docs/examples/ssh.config.md)

## How it works

A config file declares ports as `[port.<alias>]` sections; **the alias is the session id**, and its `description` tells the agent which board it is talking to. `uart_open` starts background capture, `uart_send` is a pure write that returns a `tx_seq` cursor, and `uart_log` is a read-only incremental query (`since_seq`, RE2 `pattern`, `follow_s` long-poll, `no_echo`). Nothing is consumed by reading, so the agent and `tail -F <capture_raw>` work in parallel. Several aliases can be open at once, each with its own log, cursor and capture files.

- **Ports**: enumeration with VID/PID and alias catalog (`aliases[]` with `description` / `present` / `active`); explicit `uart_open` / `uart_close`; `uart_sessions`.
- **Parameters**: baud rate (1500000 included), data bits, parity, stop bits, flow control; query or change at runtime with `uart_config`, with automatic rollback on failure.
- **Data**: `text` or `hex`, `line_ending` none/nl/lf/cr/crlf; line assembly across arbitrary byte chunks, monotonic `seq` per line.
- **Electrical modes**: RS232 and RS485 (Linux `TIOCSRS485` kernel direction control; Windows falls back to software RTS toggling, reported as `degraded`, never silently claimed as success). RTS/DTR control and pulses via `uart_control`.
- **AT commands**: presets in config, RE2 response matching, timeout/retry, `OK` / `ERROR` / `+CME ERROR: n` / `+CMS ERROR: n` parsing and named captures. Timeout and retry exhaustion are **normal results** (`ok=true` plus code/hint), not exceptions.
- **Errors**: 26 business error codes rendered as `code / message / hint / detail` plus an `isError` text block; protocol-level JSON-RPC errors are handled by the SDK.

## Requirements and build

Go 1.25 or newer; no C toolchain, no `make`, no serial library.

```bash
git clone https://github.com/meanshe/uart-mcp.git
cd uart-mcp/code
go build -trimpath -ldflags "-s -w" -o bin/uart_mcp ./cmd/uart-mcp
./bin/uart_mcp version
```

On Windows the binary is `uart_mcp.exe`. [`code/build.sh`](code/build.sh) is the integration entry point for the sibling `arm-devtool` repository: it runs the full gate, cross-compiles 6 targets (linux amd64 / aarch64 / arm64 / armv5 / armv7, windows amd64), deploys the artifacts and verifies SHA256; set `REPO=<arm-devtool repo root>` if the sibling checkout is not next to this one.

## Quick start

**1. Declare your ports** in `config/uart-mcp.conf` (see [`code/config/uart-mcp.conf.example`](code/config/uart-mcp.conf.example)):

```ini
[port.console]
port = /dev/ttyUSB0
baudrate = 1500000
description = ARM board debug console (USB-UART), login required

[port.mcu]
port = /dev/ttyS1
baudrate = 115200
description = Sensor MCU AT command port
```

Windows uses `COM<N>`-style names. `port` is required in each section; `baudrate` / `bytesize` / `parity` / `stopbits` / `flow_control` / `mode` / `timeout_s` are optional.

**2. Register the server** with your MCP client (`~/.workbuddy/mcp.json`, Claude Desktop config, or equivalent). Use absolute paths — the subprocess working directory is not guaranteed:

```json
{
  "mcpServers": {
    "uart-mcp": {
      "command": "/absolute/path/to/uart_mcp",
      "args": ["serve", "--config", "/absolute/path/to/uart-mcp.conf"],
      "env": {
        "UART_MCP_LOG_LEVEL": "info",
        "UART_MCP_LOG_DIR": "~/.uart-mcp/log"
      }
    }
  }
}
```

More client snippets: [`code/.mcp.json.example`](code/.mcp.json.example), [`code/.mcp.json.http.example`](code/.mcp.json.http.example). Running the binary with no subcommand also starts `serve`. HTTP mode: `uart_mcp serve --http --addr 127.0.0.1:8767` (Bearer token, `--token-file`, `--no-auth` only on isolated networks).

**3. Drive one interaction chain**:

```text
uart_ports                                  → pick an alias by description, check present
uart_open  {port:"console"}                 → session="console", capture_raw / capture_jsonl paths
uart_send  {session:"console", text:"uname -a", line_ending:"cr"}  → tx_seq
uart_log   {session:"console", since_seq: tx_seq+1, pattern:"Linux", follow_s:3}
uart_close {session:"console"}
```

Repeat the chain per alias for multiple boards. `uart_log` never consumes data, so repeated queries with the same cursor are safe.

## The 10 tools

8 core + 2 optional extensions. Full input types, defaults, enums, return fields and edge cases: [spec §6](docs/spec.md).

| Tool | Purpose | Key arguments |
|---|---|---|
| `uart_ports` | Enumerate ports and the alias catalog | `include_busy`; returns `aliases[]` |
| `uart_open` | Open a port and start capture | `port` (alias or physical port) + optional parameter overrides |
| `uart_close` | Release a session, restore RS485/RTS state | `session`, `all` |
| `uart_sessions` | List sessions with counters and idle time | `include_closed`, `limit` |
| `uart_config` | Query/change parameters incl. RS485 | `session` + optional parameters; empty call is read-only |
| `uart_send` | Pure write, no waiting | `session`, `text`/`hex`, `line_ending`; returns `tx_seq` |
| `uart_control` | DTR/RTS get, set, clear, pulse | `session`, `line`, `action`, `value`, `duration_ms` |
| `uart_log` | The only read entry for serial output | `session`, `since_seq`, `pattern`, `follow_s`, `tail`, `context`, `no_echo`, `dir` |
| `uart_devices` *(optional)* | Read-only alias catalog | `action=list`; aliases are declared in config only |
| `uart_at_run` *(optional)* | Synchronous AT transaction | `session`, `preset`/`cmd`, `expect`, `error_re`, `captures`, `timeout_ms`, `retries` |

## Configuration and precedence

Config file: `KEY=VALUE`, `#` comments, `export ` prefix, `${VAR}` expansion, `[port.<alias>]` and `[at.preset.*]` sections. Advanced knobs are **not** written to the file; override built-in defaults with same-named environment variables. Precedence: **environment > config file > built-in defaults**. An explicit `--config` path that does not exist warns and falls back to built-in defaults instead of failing.

| Variable | Default | Purpose |
|---|---|---|
| `UART_MCP_LOG_LEVEL` | `info` | `debug` / `info` / `warn` / `error`; `--log-level` overrides, invalid values are rejected |
| `UART_MCP_LOG_DIR` | empty | Directory for the runtime log (`uart-mcp.log`, 0700); empty means stderr only |
| `UART_MCP_CAPTURE_DIR` | `~/.uart-mcp/capture` | Serial capture directory (0700), must stay outside the installation tree |
| `UART_MCP_CAPTURE_ENABLED` | `1` | Set `0` to keep only the in-memory log |
| `UART_MCP_SESSION_TTL_S` | `900` | Idle session reaping; `0` for long-running observation |
| `UART_MCP_RPC_LOG` | `0` | Set `1` to record raw JSON-RPC 2.0 frames (see warning below) |
| `UART_MCP_RPC_LOG_DIR` | follows log dir | Directory for `jsonrpc.*.jsonl` (0700 / 0600) |
| `UART_MCP_TOKEN_FILE` | empty | Bearer token file for HTTP; never put token plaintext in config |

The full table (35 keys), alias-section syntax, AT presets and error codes are in [spec §4](docs/spec.md) and [spec §7](docs/spec.md).

## Three log channels, deliberately separated

| Channel | Files | Contents |
|---|---|---|
| Runtime / tool interaction | `uart-mcp.log` (stderr, `--log-file` or `UART_MCP_LOG_DIR`) | Structured events, one `[INFO] tool_call tool=<name> ok=<bool> elapsed_ms=<n>` line per `tools/call`, `code=` on failure. `debug` adds a **whitelisted** argument summary only: `text` / `hex` / credentials never land here. |
| Serial capture | `<alias>-<port>.raw` and `.jsonl` in `UART_MCP_CAPTURE_DIR` | Raw byte stream for `tail -F`, plus per-line `seq/t/dir/len/text` for `grep` / `jq`. Written by a bounded, non-blocking background queue; rotation uses `tail -F`. |
| JSON-RPC 2.0 raw frames | `jsonrpc.rx.jsonl`, `jsonrpc.tx.jsonl` | Byte-for-byte NDJSON frames: requests/notifications in, responses out. One bare frame per line, no reserialization, no truncation, no redaction. |

`uart_log` reads the serial channel only; it cannot and should not see `tool_call` events or JSON-RPC frames. Check the runtime channel for "which tools did the agent call", the capture channel for "what did the board print", and the raw channel for "what did the MCP client actually send".

## Security notes

- stdio **stdout carries JSON-RPC frames only**; every log goes to stderr. The raw-frame tap is a read-only bypass and does not add a second stdin reader.
- `UART_MCP_RPC_LOG=1` / `--rpc-log` is **off by default**. Raw frames contain `text` / `hex` payloads and, on a real console login, may contain account passwords. The server emits a `rpc_log_sensitive` warning when enabled; use it only for local diagnosis, on a 0700 directory / 0600 files, and delete the files afterwards. Streamable HTTP mode does not record raw frames and warns about it instead of silently pretending to.
- Capture files contain the console's original byte stream and must be handled as sensitive data.
- HTTP binds `127.0.0.1` by default with Bearer token auth (token file 0600, directory 0700); config files never contain token plaintext. `--no-auth` logs a warning.
- No credentials, tokens or machine-specific paths are committed to this repository.

## Development

```bash
cd code
gofmt -l . && go vet ./... && go test ./... && go test -race ./...
```

All self-checks run in-process with a scripted backend — no real serial hardware needed:

| Test | Covers |
|---|---|
| `tests/duplex_selfcheck_test.go` | RX lines after `uart_send` via `tx_seq+1`, 12-byte chunk assembly, `no_echo`, `follow_s`, read-only queries |
| `tests/tool_log_selfcheck_test.go` | `tool_call` interaction log, whitelist redaction, isolation from capture |
| `tests/rpc_log_selfcheck_test.go` | Raw JSON-RPC frames, 7-byte chunk reassembly, three-channel isolation |
| `tests/integration_test.go` | 10-tool registration, success/error boundaries, payload validation |

Architecture: `internal/mcp` is the SDK integration layer (generic `register[In,Out]` wrapper, `rpclog.go` raw-frame tap); `internal/tools` holds pure business handlers; `internal/uart` is the self-developed platform layer (Linux termios / Windows DCB), capture and append-only log. Dependencies: `go-sdk v1.8.0`, `cobra v1.10.2`, `golang.org/x/sys v0.47.0`.

## License

[MIT](LICENSE) © 2026 meanshe
