# `devcockpit` Installation & Local System Setup Guide

This guide explains how to build, install, configure, and run `devcockpit` locally on your machine from this repository.

## Local Architecture Overview

A full local setup consists of up to four pieces:

```mermaid
flowchart LR
  IDE["IDE Companion Extension\n(extensions/vscode-companion)"] -->|sets DEVCOCKPIT_IDE_HOOK=1| Hook["Shell Hook (~/.zshrc or $PROFILE)\nexec devcockpit wrap-shell"]
  IDE -->|TCP 127.0.0.1 ext.addr| Daemon["devcockpit Daemon\n(127.0.0.1:7433)"]
  Hook -->|Unix Socket dc-*-pty.sock| Daemon
  Manual["Any Terminal\n(devcockpit wrap-shell)"] -->|Unix Socket dc-*-pty.sock| Daemon
  Daemon -->|Unix Socket devcockpit-sc-*.sock| Sidecar["devcockpit-helper-macos\n(ScreenCaptureKit + CGEvent)"]
  Daemon -->|Embedded Web UI + Noise NK| Browser["Browser Web UI\nhttp://127.0.0.1:7433/#key"]
  Daemon -.->|Optional --relay| Relay["devcockpit-relay\n(:8443)"]
```

- **`devcockpit`** (`cmd/devcockpit`): The main CLI & background daemon. Serves the embedded Web UI, manages PTY terminals, enforces Noise NK end-to-end encryption, redacts secrets, writes `~/.devcockpit/audit.log`, and optionally connects to a relay and Telegram bot.
- **`devcockpit wrap-shell`**: Attaches any interactive terminal (automatically inside IDE terminals via the shell hook, or manually from any terminal window/tab) to the running `devcockpit` daemon over a local Unix socket.
- **`devcockpit-helper-macos`** (`sidecars/macos-swift`): Lazy macOS native sidecar launched only during screen sharing (`ScreenCaptureKit` H.264 capture + `CGEvent` input injection + on-screen indicator).
- **`devcockpit-companion`** (`extensions/vscode-companion`): VS Code / Cursor / Antigravity / Windsurf extension that sets `DEVCOCKPIT_IDE_HOOK=1` in IDE-spawned terminals, reports the IDE window PID/title, and streams AI agent plan markdown updates.

---

## 1. Prerequisites

Verify the required toolchains are installed on your machine:

| Component | Requirement | Check Command |
| :--- | :--- | :--- |
| **Go** | `1.24.0` or newer (see `go.mod`) | `go version` |
| **Node.js & npm** | Node.js `20+` / `22+` (`22+` needed for `web` `--experimental-strip-types` test) | `node -v && npm -v` |
| **macOS Native Sidecar** *(macOS only)* | macOS `13+` & Xcode Command Line Tools (`swift` 6.0 toolchain) | `swift --version` |
| **IDE** *(optional, for companion extension)* | VS Code `^1.85.0`, Cursor, Antigravity, or Windsurf | `code --version` |
| **Relay / TURN** *(optional)* | Docker & Docker Compose (only if self-hosting via Compose) | `docker compose version` |

> **Platform note (Windows):** The Go CLI (`devcockpit`), Web UI, and PowerShell shell hook work on Windows, while the Windows native screen-capture sidecar (`sidecars/windows-native` / `devcockpit-helper-win.exe`) is currently a Phase 6 design specification and not yet implemented.

---

## 2. Build & Install from Source

### Step 0: Clone the Repository

```bash
git clone https://github.com/krishan04/devcockpit.git
cd devcockpit
```

Run all remaining commands below from the `devcockpit` repository root.

### Step 1: Build the Embedded Web UI

The Go daemon embeds `internal/web/dist` at compile time (`//go:embed all:dist` in `internal/web/embed.go`). Build the React + xterm.js frontend **before** building the Go binary:

```bash
cd web
npm install
npm run build
cd ..
```

This compiles `web/src` and writes the bundle to `internal/web/dist/`.

### Step 2: Build and Install the `devcockpit` CLI Binary

Choose an install directory that is on your `PATH`. We recommend `$HOME/.local/bin` so you do not need root/sudo privileges:

**macOS / Linux:**

```bash
# Option A: Install to ~/.local/bin (Recommended; no sudo needed)
mkdir -p "$HOME/.local/bin"
go build -o "$HOME/.local/bin/devcockpit" ./cmd/devcockpit

# Option B: Install system-wide to /usr/local/bin (Requires sudo on macOS)
sudo go build -o /usr/local/bin/devcockpit ./cmd/devcockpit
```

**Windows (PowerShell):**

```powershell
$InstallDir = Join-Path $env:LOCALAPPDATA "devcockpit\bin"
New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
go build -o (Join-Path $InstallDir "devcockpit.exe") ./cmd/devcockpit
```

Ensure `$InstallDir` is in your User `Path`.

Verify the binary is reachable:

```bash
which devcockpit
```

### Step 3: Install the macOS Native Sidecar *(macOS only)*

`devcockpit` resolves `devcockpit-helper-macos` by looking **in the same directory as the `devcockpit` binary** or in `PATH`. If you want **Screen Share** and **Take Control**, copy the prebuilt helper or compile it from source:

**Option 1: Use the prebuilt helper from repository root:**
```bash
cp ./devcockpit-helper-macos "$HOME/.local/bin/devcockpit-helper-macos"
chmod +x "$HOME/.local/bin/devcockpit-helper-macos"
```

**Option 2: Build from source (requires Xcode / Swift 6 toolchain):**
```bash
cd sidecars/macos-swift
swift build -c release
cp .build/release/devcockpit-helper-macos "$HOME/.local/bin/devcockpit-helper-macos"
chmod +x "$HOME/.local/bin/devcockpit-helper-macos"
cd ../..
```

Verify it is reachable:

```bash
which devcockpit-helper-macos
```

### Step 4: Build and Install the IDE Companion Extension *(Recommended)*

`devcockpit init` configures your shell hook and Telegram bot, **not** the IDE extension itself. To compile and install the companion extension locally:

```bash
cd extensions/vscode-companion
npm install
npm run compile
cd ../..
```

Symlink the compiled extension folder into your IDE's local extensions directory (pick the IDE you use):

```bash
# VS Code
ln -sfn "$(pwd)/extensions/vscode-companion" "$HOME/.vscode/extensions/devcockpit.devcockpit-companion-0.1.0"

# Cursor
mkdir -p "$HOME/.cursor/extensions"
ln -sfn "$(pwd)/extensions/vscode-companion" "$HOME/.cursor/extensions/devcockpit.devcockpit-companion-0.1.0"

# Windsurf
mkdir -p "$HOME/.windsurf/extensions"
ln -sfn "$(pwd)/extensions/vscode-companion" "$HOME/.windsurf/extensions/devcockpit.devcockpit-companion-0.1.0"

# Antigravity
mkdir -p "$HOME/.antigravity/extensions"
ln -sfn "$(pwd)/extensions/vscode-companion" "$HOME/.antigravity/extensions/devcockpit.devcockpit-companion-0.1.0"
```

After symlinking, reload or restart your IDE window (**Developer: Reload Window**) so the extension activates.

---

## 3. Initialize Your Local System (`devcockpit init`)

Run the interactive setup wizard:

```bash
devcockpit init
```

`devcockpit init` walks through two prompts and prints platform permission & online tunnel tips:

1. **Guarded Shell Hook (`[y/N]`)**:
   - On macOS/Linux, appends a `# >>> devcockpit >>>` ... `# <<< devcockpit <<<` block to `~/.zshrc` (if you use `bash`, you can copy that block into `~/.bashrc` manually).
   - On Windows, appends the PowerShell equivalent to `~/Documents/PowerShell/Microsoft.PowerShell_profile.ps1`.
   - The hook is a **complete no-op** unless `DEVCOCKPIT_IDE_HOOK=1` is set by the IDE companion extension. When active, it runs `exec devcockpit wrap-shell` so every new IDE terminal automatically connects to your `devcockpit` daemon.
2. **Optional Telegram Bot Token**:
   - Paste a bot token from `@BotFather` or press Enter to skip.
   - **Service Notice:** **Telegram services are currently not working.** Use the E2EE Web UI instead.
   - Note that Telegram messages are plaintext on Telegram's servers; use the E2EE Web UI for sensitive output.

### Grant macOS Privacy Permissions *(macOS only)*

For window screen sharing and **Take Control** mouse/keyboard input to work:

1. Open **System Settings → Privacy & Security**.
2. Grant **Screen Recording** to your Terminal app (Terminal / iTerm2) and/or your IDE (VS Code / Cursor / Antigravity / Windsurf).
3. Grant **Accessibility** to the same app(s) so `CGEvent` input injection is allowed.

> **Important:** Terminals that were already open before running `devcockpit init` and installing the extension will not have `DEVCOCKPIT_IDE_HOOK=1` or the shell hook loaded. Open a **fresh** IDE terminal (or run `devcockpit wrap-shell` manually—see below).

---

## 4. Running `devcockpit` Locally

### Mode A: Local-Only Mode (Recommended First Run)

Start `devcockpit` in your project directory with `--relay ""` to run purely on localhost without connecting to an external relay:

```bash
cd /path/to/your-project
devcockpit --relay "" --listen 127.0.0.1:7433
```

In your terminal, `devcockpit` prints:

- `devcockpit workspace: /path/to/your-project`
- `Local Web UI (Noise NK static pubkey in #fragment): http://127.0.0.1:7433/#<base64url-pubkey>`
- `Pairing code (single-use, 5m, 5 attempts max): <6-digit-code>`
- `Relay disabled (local mode)`

Open the printed `http://127.0.0.1:7433/#...` URL in your browser and enter the 6-digit pairing code to pair your browser via Noise NK (`X25519` + `ChaCha20-Poly1305`).

> **Tip:** To run on your local Wi-Fi / LAN so your phone on the same network can open it directly, pass `--listen 0.0.0.0:7433` and replace `127.0.0.1` with your machine's LAN IP in the URL (keeping the `#<pubkey>` fragment intact).

### Connecting Multiple / Different Terminals (`devcockpit wrap-shell`)

`devcockpit` always creates one initial workspace shell (`t1`) when the daemon starts. To stream **additional or existing terminals** (other IDE terminal tabs, iTerm2/Terminal.app windows, or terminals without the IDE extension):

- **Automatic (via IDE Extension + Shell Hook):** Any **new** terminal opened inside your IDE has `DEVCOCKPIT_IDE_HOOK=1` set by the companion extension, so your `~/.zshrc` / `$PROFILE` hook automatically executes `devcockpit wrap-shell`.
- **Manual (any terminal anywhere):** Run the following inside any open terminal window or tab while the `devcockpit` daemon is running:
  ```bash
  devcockpit wrap-shell
  ```
  This wraps that shell in a local PTY and connects it to the active daemon over the local PTY Unix socket (`dc-<hash>-pty.sock`), making it appear as a new `ide-<pid>` terminal tab in the Web UI while keeping your local terminal completely interactive.

### Mode B: Self-Hosted Local Relay + TURN *(Optional)*

If you want to test relay-tunneled connections locally:

**Option 1 — Run `devcockpit-relay` directly with Go:**

```bash
go run ./cmd/devcockpit-relay -addr :8443
```

**Option 2 — Run `devcockpit-relay` + `coturn` via Docker Compose:**

```bash
docker compose -f deploy/docker-compose.yml up --build
```

Then start `devcockpit` pointing to your local relay:

```bash
devcockpit --relay ws://127.0.0.1:8443
# or via environment variable:
DEVCOCKPIT_RELAY_URL=ws://127.0.0.1:8443 devcockpit
```

### Mode C: Going Online Without Self-Hosting (Cloudflare Tunnel & Alternatives)

Because `devcockpit` defaults to local-only (`127.0.0.1:7433`), you can expose it over HTTPS/WSS to your phone on cellular data using a tunnel in a second terminal:

#### Option 1: One-Command Cloudflare Quick Tunnel (`devcockpit online`) *(Free, no account required)*

If `cloudflared` is not installed yet:

```bash
# macOS
brew install cloudflared

# Windows (PowerShell)
winget install Cloudflare.cloudflared

# Linux (Debian/Ubuntu amd64)
curl -fsSL https://github.com/cloudflare/cloudflared/releases/latest/download/cloudflared-linux-amd64.deb -o /tmp/cloudflared.deb && sudo dpkg -i /tmp/cloudflared.deb
```

Run `devcockpit online` in your project directory:

```bash
devcockpit online
```

This runs first-time `init` if needed, starts the local daemon, opens a Cloudflare Quick Tunnel, and prints the ready-to-open `https://<random>.trycloudflare.com/pair/<sid>#<pubkey>` URL and 6-digit pairing code. Press `Ctrl+C` to stop both `devcockpit` and `cloudflared`.

*(Alternatively, run `devcockpit --relay "" --listen 127.0.0.1:7433` in Terminal 1 and `cloudflared tunnel --url http://127.0.0.1:7433` in Terminal 2.)* All terminal traffic remains end-to-end encrypted via Noise NK (`#pubkey` stays in your browser fragment and is never sent to Cloudflare).

#### Option 2: Alternatives Without Cloudflare

- **Tailscale (Private Mesh or Public Funnel):**
  - Private (most secure): Connect both your machine and phone to Tailscale and open `http://<machine-tailscale-ip>:7433/pair/<sid>#<pubkey>`.
  - Public URL: Run `tailscale funnel 7433`.
- **Self-Hosted `devcockpit-relay`:** Deploy `deploy/docker-compose.yml` (`devcockpit-relay` + Caddy + `coturn`) to any VPS and run `devcockpit --relay wss://relay.yourdomain.com`.
- **ngrok:** Run `ngrok http 7433` (requires a free ngrok account).
- **SSH Reverse Tunnel (`ssh -R`):** Forward port `7433` to your own VPS via `ssh -R 80:localhost:7433 user@your-vps`.

### Background Daemon & Session Management

Run in the background:

```bash
devcockpit --daemon --relay ""
```

Manage the active session and paired devices:

```bash
devcockpit pair                # Generate a fresh 6-digit pairing code (alias: devcockpit code)
devcockpit status              # Show active terminals, clients, screen share, and wake lock state
devcockpit devices             # List paired devices with status and expiration
devcockpit revoke <device-id>  # Immediately disconnect and revoke a single device
devcockpit lock                # Kill switch: stop screen share, lock input, revoke all devices
devcockpit stop                # Gracefully stop the background daemon
devcockpit help                # Show CLI commands and flags (alias: -h, --help)
```

For full explanations and how each command works, see **[commands.md](commands.md)**.

---

## 5. Local Configuration & Data Files (`~/.devcockpit/`)

`devcockpit` stores all local state under `~/.devcockpit/` with `0700` directory / `0600` file permissions:

| File | Purpose |
| :--- | :--- |
| `~/.devcockpit/config.json` | Persisted settings (`relay_url`, `telegram_token`, `telegram_user_id`, `keep_awake`, `low_battery_pct`, `device_ttl_days`, `shell_hook_added`) |
| `~/.devcockpit/identity.key` | Persistent long-term static X25519 keypair used for Noise NK handshakes |
| `~/.devcockpit/devices.json` | Paired browser device IDs, keys, expirations, and revocation flags |
| `~/.devcockpit/audit.log` | Local-only audit log of remote commands (secrets redacted) |
| `~/.devcockpit/danger.json` | Optional custom dangerous-command rules overriding built-in defaults |
| `~/.devcockpit/ext.addr` | Ephemeral loopback `host:port` written while daemon is running for the IDE extension |

Control and PTY sockets live in your OS temp directory (`dc-<hash>-ctrl.sock` and `dc-<hash>-pty.sock`).

---

## 6. Verify Your Local Setup

Run the automated test suites to confirm every component works on your system:

```bash
# 1. Web UI typecheck & crypto vector verification
cd web && npm run test && cd ..

# 2. Extension TypeScript compile check
cd extensions/vscode-companion && npm run compile && cd ..

# 3. Go unit & package tests
go test ./...

# 4. Headless live end-to-end test (PTY, Noise NK, scrollback resume, wrap-shell, shell hook)
go test -tags=livee2e ./cmd/devcockpit
```

---

## 7. Troubleshooting

- **`Terminals not showing up in Web UI`**:
  - Make sure you opened a **fresh** IDE terminal after running `devcockpit init` and reloading the IDE extension.
  - Alternatively, run `devcockpit wrap-shell` directly inside any existing terminal tab to attach it to the running daemon.
  - Check that `DEVCOCKPIT_IDE_HOOK=1` is set inside IDE terminals (`echo $DEVCOCKPIT_IDE_HOOK`) and that `which devcockpit` resolves cleanly.
- **`Screen Share fails with "native capture helper devcockpit-helper-macos not found"`**:
  - Build `sidecars/macos-swift` (`swift build -c release`) and place `devcockpit-helper-macos` in the same directory as `devcockpit` or in `PATH`.
- **macOS Screen Recording or Accessibility prompts repeat / input doesn't click**:
  - macOS binds permissions to the parent app launching `devcockpit` (Terminal, iTerm2, VS Code, Cursor, etc.). Re-enable both **Screen Recording** and **Accessibility** in **System Settings → Privacy & Security** for that app and restart it.
- **`listen 127.0.0.1:7433: address already in use`**:
  - Another `devcockpit` daemon is already running (`devcockpit status` / `devcockpit stop`), or choose another port with `--listen 127.0.0.1:7434`.

---

## 8. Uninstall

1. **Stop the running Go daemon** and revoke paired devices:
   ```bash
   devcockpit lock
   devcockpit stop
   ```

2. **Remove the shell hook, `config.json`, `devices.json`, and `ext.addr`:**
   ```bash
   devcockpit uninstall
   ```
   *(Your `identity.key`, `audit.log`, and `danger.json` in `~/.devcockpit/` are preserved unless you remove `~/.devcockpit` in Step 4.)*

3. **Remove the installed Go & native sidecar binaries:**
   - **macOS / Linux:**
     ```bash
     rm -f "$HOME/.local/bin/devcockpit" "$HOME/.local/bin/devcockpit-helper-macos"
     # Or if installed to /usr/local/bin:
     # sudo rm -f /usr/local/bin/devcockpit /usr/local/bin/devcockpit-helper-macos
     ```
   - **Windows (PowerShell):**
     ```powershell
     Remove-Item -Recurse -Force "$env:LOCALAPPDATA\devcockpit" -ErrorAction SilentlyContinue
     ```

4. **Remove IDE companion extension symlinks and remaining `~/.devcockpit/` data:**
   - **macOS / Linux:**
     ```bash
     rm -f "$HOME/.vscode/extensions/devcockpit.devcockpit-companion-0.1.0" \
           "$HOME/.cursor/extensions/devcockpit.devcockpit-companion-0.1.0" \
           "$HOME/.windsurf/extensions/devcockpit.devcockpit-companion-0.1.0" \
           "$HOME/.antigravity/extensions/devcockpit.devcockpit-companion-0.1.0"
     rm -rf "$HOME/.devcockpit"
     ```
   - **Windows (PowerShell):**
     ```powershell
     Remove-Item -Recurse -Force "$env:USERPROFILE\.devcockpit" -ErrorAction SilentlyContinue
     ```

5. **Optional components** (only if you set them up):
   - **Self-hosted Relay & TURN (Docker Compose):**
     ```bash
     docker compose -f deploy/docker-compose.yml down -v
     ```
   - **Cloudflare Tunnel (`cloudflared`):**
     ```bash
     # macOS
     brew uninstall cloudflared
     # Linux (Debian/Ubuntu)
     sudo dpkg -r cloudflared
     ```
     ```powershell
     # Windows (PowerShell)
     winget uninstall Cloudflare.cloudflared
     ```
