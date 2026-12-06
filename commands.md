# `devcockpit` Command Reference

Complete reference for every `devcockpit` CLI command, flag, environment variable, self-hosted relay flag, and Telegram bot command, along with how each works under the hood.

> **Service Notice:** **Telegram services are currently not working.** Use the end-to-end encrypted Web UI (locally or via `devcockpit online`) for terminal control, plan reading, and screen sharing.

---

## 1. Daemon & Online Access

### `devcockpit`
Start the `devcockpit` daemon in the foreground for the current working directory.
- **How it works:** Loads `~/.devcockpit/config.json`, loads or generates the persistent X25519 identity key (`~/.devcockpit/identity.key`), creates a single-use 5-minute 6-digit pairing code and session ID, spawns the initial workspace PTY (`t1`), opens the local control/PTY Unix sockets (`dc-<hash>-ctrl.sock`, `dc-<hash>-pty.sock`), writes `~/.devcockpit/ext.addr` for the IDE extension, and serves the embedded React + xterm.js Web UI over HTTP/WebSocket on `127.0.0.1:7433` (or `--listen`).

### `devcockpit --daemon`
Start the `devcockpit` daemon in the background and immediately return control to your shell.
- **How it works:** Re-executes the `devcockpit` binary with `DEVCOCKPIT_DAEMONIZED=1` in the environment (stripping `--daemon`), detaches it as a background process, and prints its PID. Stop it later with `devcockpit stop`.

### `devcockpit online [flags]`
Initialize `devcockpit` (if not yet initialized), start the local daemon, and automatically open a Cloudflare Quick Tunnel for instant mobile/remote access.
- **Flags:**
  - `--listen <addr>`: Local Web UI bind address (default `127.0.0.1:7433`).
  - `--init`: Force running the `devcockpit init` setup wizard even if `~/.devcockpit/config.json` already exists.
  - `--no-init`: Skip `devcockpit init` even on first run.
  - `--verbose`: Stream raw `cloudflared` tunnel logs to stderr.
- **How it works:** Checks if `~/.devcockpit/config.json` exists (running `init` if missing), verifies `cloudflared` is in `PATH`, starts the local daemon in local-only mode (`--relay ""`), and spawns `cloudflared tunnel --url http://<addr>` as a context-bound child process. It parses the generated `https://<random>.trycloudflare.com` URL and prints the full E2EE pairing link (`https://<tunnel>/pair/<sid>#<pubkey>`) and 6-digit code. Pressing `Ctrl+C` cleanly stops both `cloudflared` and the daemon.

### `devcockpit wrap-shell`
Wrap your current interactive shell in a local PTY and attach it to the running `devcockpit` daemon.
- **How it works:** Connects to the daemon's `dc-<hash>-pty.sock` Unix socket, streams your terminal's stdin/stdout/resize events bidirectionally so it stays 100% interactive locally while appearing as a live `ide-<pid>` tab in the Web UI. Invoked automatically inside IDE terminals when `DEVCOCKPIT_IDE_HOOK=1` is set, or run manually from any terminal window (iTerm2, Terminal.app, Alacritty, etc.).

---

## 2. Session, Pairing & Security

### `devcockpit pair` *(alias: `devcockpit code`)*
Generate a fresh single-use 6-digit pairing code to add another browser or mobile device without restarting the daemon.
- **How it works:** Connects to the running daemon via the local control Unix socket (`dc-<hash>-ctrl.sock`) and sends `pair`. The daemon generates a new 5-minute pairing code while preserving the active `SessionID` so existing relay/tunnel URLs keep routing.

### `devcockpit status`
Display the active daemon's workspace path, active terminals, connected Web UI clients, screen share state, and wake lock status.
- **How it works:** Queries the running daemon over the local control socket (`dc-<hash>-ctrl.sock`) and prints a live snapshot.

### `devcockpit devices`
List all paired browser devices stored in `~/.devcockpit/devices.json`, showing each device ID, name, state (`active`, `revoked`, or `expired`), and expiration timestamp.
- **How it works:** Reads `~/.devcockpit/devices.json` directly from disk (works whether the daemon is running or stopped).

### `devcockpit revoke <device-id>`
Immediately disconnect and revoke a single paired device.
- **How it works:** If the daemon is running, sends `revoke <device-id>` over `dc-<hash>-ctrl.sock` so the daemon drops active WebSocket/WebRTC sessions for that device and marks it revoked in `devices.json`. If the daemon is stopped, updates `devices.json` directly on disk.

### `devcockpit lock`
Emergency kill switch: stop screen sharing, disable remote input, and revoke all paired devices.
- **How it works:** Revokes all devices in `~/.devcockpit/devices.json` on disk, and if the daemon is live, sends `lock` over `dc-<hash>-ctrl.sock` to immediately tear down active screen shares, WebRTC peers, and client connections.

### `devcockpit stop`
Gracefully stop the active background `devcockpit` daemon.
- **How it works:** Sends `stop` over `dc-<hash>-ctrl.sock`, triggering clean shutdown of PTYs, the macOS capture sidecar, relay/HTTP servers, and socket cleanup.

---

## 3. Setup, Help & Uninstall

### `devcockpit init`
Interactive first-time setup wizard.
- **How it works:** Prompts to append a guarded `# >>> devcockpit >>>` shell hook to `~/.zshrc` (macOS/Linux) or `$PROFILE` (Windows PowerShell), optionally saves a Telegram bot token to `~/.devcockpit/config.json`, and prints macOS privacy permission and `cloudflared` tunnel instructions.

### `devcockpit uninstall`
Remove the `devcockpit` shell hook and local runtime config/device state.
- **How it works:** Strips the `# >>> devcockpit >>> ... # <<< devcockpit <<<` block from `~/.zshrc`, `~/.bashrc`, and PowerShell `$PROFILE`, and deletes `config.json`, `devices.json`, and `ext.addr` from `~/.devcockpit/`. Preserves `identity.key` and `audit.log` unless you delete `~/.devcockpit/` manually. *(See [INSTALL.md](INSTALL.md#8-uninstall) for full binary, daemon, extension, and tunnel removal.)*

### `devcockpit help` *(aliases: `-h`, `--help`)*
Print the CLI command list, usage summary, and flags.
- **How it works:** Outputs `printUsage()` and `flag.PrintDefaults()` to stderr.

---

## 4. Flags & Environment Variables

| Flag / Env Var | Default | Description & How It Works |
| :--- | :--- | :--- |
| `--listen <addr>` | `127.0.0.1:7433` | TCP address for the local Web UI HTTP & WebSocket server. Pass `0.0.0.0:7433` for LAN access or `127.0.0.1:0` for an ephemeral port. |
| `--relay <url>` | `config.DefaultRelayURL` | WebSocket URL of a `devcockpit-relay` server. Pass `""` to disable the relay and run in strict local-only mode. |
| `DEVCOCKPIT_RELAY_URL` | *(unset)* | Environment variable overriding the default relay URL when `--relay` is not explicitly passed. |
| `DEVCOCKPIT_IDE_HOOK` | *(unset)* | Internal env var (`1`) injected into IDE-spawned terminals by the companion extension so the shell hook auto-runs `devcockpit wrap-shell`. |
| `DEVCOCKPIT_DAEMONIZED` | *(unset)* | Internal env var (`1`) used by `--daemon` to prevent recursive background spawning. |

---

## 5. Self-Hosted Relay (`devcockpit-relay`)

Run via `go run ./cmd/devcockpit-relay` or the built `devcockpit-relay` binary.
- `-addr <addr>` *(default `:8443`)*: HTTP/WebSocket listen address for forwarding opaque E2EE Noise NK frames between the daemon and browser clients by `sessionID`.
- `-wa-verify-token <token>` *(default `""`)*: WhatsApp Cloud API webhook verification token (Phase 6 placeholder).

---

## 6. Planned CLI Commands *(Not Yet Implemented)*

- `devcockpit screen start` / `stop`: Start or stop window screen sharing from the CLI.
- `devcockpit keepawake`: Manage session wake lock behavior from the CLI.

---

## 7. Telegram Bot Commands

> **Service Notice:** **Telegram services are currently not working.** The commands below are documented for reference only; please use the E2EE Web UI instead.

| Command | Description & How It Works |
| :--- | :--- |
| `/pair <code>` | Pairs your Telegram chat/user ID with the daemon using the active 6-digit pairing code. |
| `/status` | Returns active workspace, terminal list, and screen share status. |
| `/stop` | Stops the active screen share or session. |
| `/lock` | Kill switch: stops screen share, locks remote input, and revokes all paired devices. |
| `/revoke` | Revokes all paired devices in `devices.json`. |
| `/keepawake on\|off` | *(Planned)* Toggle session wake lock behavior. |
| `/screen start` / `stop` | *(Planned)* Start or stop IDE window screen sharing. |
