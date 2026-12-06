# devcockpit

Monitor and control your IDE terminals, read AI agent plans, and view or control your IDE window from a Web UI or Telegram on macOS and Windows.

## Features

- Live terminals from your phone or browser, with automatic reconnect and scrollback resume
- Run commands from the Web UI or Telegram (WhatsApp Cloud API coming later)
- AI agent plans streamed as text, plus push notifications when an agent waits for approval
- Live window-only screen share (view-only by default, with an explicit **Take Control** toggle)
- End-to-end encrypted Web UI, automatic secret redaction, and a local-only audit log
- Low footprint (~15–45 MB RAM for terminals; native capture sidecar runs only while screen sharing)
- Live streaming only. No recording feature.

## Requirements

- **OS:** macOS or Windows
- **IDE (for companion extension):** VS Code, Cursor, Antigravity, or Windsurf (or generic OS window fallback)
- **Optional:** A Telegram account and bot token from `@BotFather` *(Note: Telegram services are currently not working; use the E2EE Web UI instead.)*

## Install

### From Source (Local System Setup)

If you are installing and running `devcockpit` directly from this repository, follow the full **[Installation & Local Setup Guide](INSTALL.md)**, which covers building the embedded Web UI, Go CLI, macOS screen-share sidecar, IDE companion extension, local relay, and `devcockpit wrap-shell`.

Quick summary:

```bash
# 1. Clone the repository
git clone https://github.com/krishan04/devcockpit.git
cd devcockpit

# 2. Build embedded frontend
cd web && npm install && npm run build && cd ..

# 3. Build and install CLI to ~/.local/bin (no sudo needed, ensure ~/.local/bin is in PATH)
mkdir -p "$HOME/.local/bin"
go build -o "$HOME/.local/bin/devcockpit" ./cmd/devcockpit

# 4. (macOS Screen Share) Copy the prebuilt or compiled native helper into PATH
cp ./devcockpit-helper-macos "$HOME/.local/bin/devcockpit-helper-macos"
chmod +x "$HOME/.local/bin/devcockpit-helper-macos"

# 5. Run setup wizard
devcockpit init
```

*(Note: If you prefer installing to `/usr/local/bin`, use `sudo go build -o /usr/local/bin/devcockpit ./cmd/devcockpit`.)*

### Packaged Releases *(coming soon)*

**macOS:**

```bash
brew install <org>/tap/devcockpit
# or
curl -fsSL https://devcockpit.dev/install.sh | sh
```

**Windows (PowerShell):**

```powershell
winget install <Org>.DevCockpit
# or
irm https://devcockpit.dev/install.ps1 | iex
```

Next, run initial setup:

```bash
devcockpit init
```

`devcockpit init` installs the IDE companion extension, asks for your consent before adding a guarded shell hook to `~/.zshrc` / `~/.bashrc` / `$PROFILE`, optionally sets up your Telegram bot, and guides you through macOS permissions.

> **Important:** Terminals that were already open before install are not auto-wrapped. Open a fresh IDE terminal after `devcockpit init`, or run `devcockpit wrap-shell` inside any existing or external terminal to attach it to the active `devcockpit` daemon.

## Quick Start

1. Open your project folder in a terminal and start `devcockpit`:
   ```bash
   cd your-project
   devcockpit --relay ""
   ```
2. Scan the QR code or open the single-use pairing link shown in your terminal (it expires in a few minutes).
3. View and control your workspace terminals in the browser Web UI.
4. *(Optional)* Telegram bot integration *(currently not working — use the E2EE Web UI instead)*.

## Terminal Sharing Guide (`devcockpit wrap-shell`)

You can share and stream your terminals to your phone or web browser in two ways:

### 1. Manual Sharing: Any Terminal Anywhere
Inside **any** open terminal window or tab (iTerm2, macOS Terminal, VS Code tab, Alacritty, etc.):
```bash
devcockpit wrap-shell
```
- It wraps that shell in a local PTY socket and attaches it to the active daemon.
- It stays completely interactive on your local machine.
- It instantly streams as an interactive tab in your browser/phone Web UI.
- When finished, type `exit` to detach and return.

### 2. Automatic Sharing: IDE Terminals
Run `devcockpit init` once to install the consented shell hook and install the companion extension (`extensions/vscode-companion`). Every newly opened terminal tab inside VS Code, Cursor, Windsurf, or Antigravity automatically connects to `devcockpit`.

### 3. Adding Terminals from the Web UI
Click **`+ New Terminal`** in the terminal tab bar in the browser/phone Web UI to spawn a fresh workspace shell remotely. Click **`×`** on a tab (or type `exit`) to close it.

## Pairing Multiple Devices

Pairing codes are **single-use** and expire after **5 minutes**. Multiple phones, tablets, and laptops can be connected simultaneously using the same daemon and relay/tunnel:

1. From another terminal on your host machine while the daemon is running, run:
   ```bash
   devcockpit pair
   ```
   *(Or from any already-connected browser/phone, click **`+ Pair Device`** in the top header.)*
2. Open the Web UI URL on your second device and enter the newly generated 6-digit code.
3. Each paired device stores its own 30-day cryptographic credential and reconnects automatically without needing a code again.

## Going Online (Access from Anywhere / Cellular)

By default, `devcockpit` runs in local-only mode (`127.0.0.1:7433`) for maximum privacy. To access your workspace from your phone over the internet:

### Option 1: One-Command Online Mode (`devcockpit online`) *(Recommended)*

1. **Install `cloudflared`** *(skip if already installed)*:
   ```bash
   # macOS
   brew install cloudflared

   # Windows (PowerShell)
   winget install Cloudflare.cloudflared

   # Linux (Debian/Ubuntu)
   curl -fsSL https://github.com/cloudflare/cloudflared/releases/latest/download/cloudflared-linux-amd64.deb -o /tmp/cloudflared.deb && sudo dpkg -i /tmp/cloudflared.deb
   ```
2. **Start `devcockpit` + Cloudflare Quick Tunnel in one command:**
   ```bash
   devcockpit online
   ```
   `devcockpit online` runs first-time initialization if needed, starts the local daemon, opens a Cloudflare Quick Tunnel, and prints the ready-to-open `https://<random>.trycloudflare.com/pair/<sid>#<pubkey>` URL and 6-digit pairing code. Traffic remains end-to-end encrypted with Noise NK (Cloudflare never sees the `#pubkey` fragment or decrypted terminal output).

*(Manual two-terminal method: run `devcockpit --relay ""` in Terminal 1 and `cloudflared tunnel --url http://127.0.0.1:7433` in Terminal 2.)*

### Option 2: Alternatives (No Cloudflare Required)

- **Self-hosted `devcockpit-relay`** *(built into this repo)*: Deploy `cmd/devcockpit-relay` + Caddy (+ optional `coturn` for WebRTC screen share) using `deploy/docker-compose.yml` on any VPS, then run:
  ```bash
  devcockpit --relay wss://your-relay.example.com
  ```
- **Tailscale / Tailscale Funnel**: Access privately on your Tailnet via `http://<tailscale-ip>:7433/pair/<sid>#<pubkey>`, or expose publicly with:
  ```bash
  tailscale funnel 7433
  ```
- **ngrok**: `ngrok http 7433`
- **SSH Reverse Tunnel** *(no extra tools)*: `ssh -R 80:localhost:7433 <your-vps>` (or an SSH tunnel provider)

## Commands

All CLI commands, flags, environment variables, `devcockpit-relay` options, and Telegram commands—along with how each works—are documented in **[commands.md](commands.md)**.

> **Service Notice:** Telegram services are currently not working. Use the E2EE Web UI instead.

## Screen Sharing and Control

- **View-only by default:** Starting a screen share opens a live view of your IDE window without enabling remote clicks or typing.
- **Take Control:** Toggle **Take Control** in the Web UI to send mouse clicks and keystrokes. A persistent on-screen indicator stays visible while sharing or control is active.
- **Auto-pause:** Moving your physical mouse or typing locally immediately pauses remote control.
- **macOS permissions:** Grant **Screen Recording** and **Accessibility** when prompted. macOS labels live window capture as "Screen Recording" even though `devcockpit` never records or saves video.

## Security

- **Single owner:** Bound to your pairing session and allowlisted Telegram account.
- **Single-use pairing codes:** Expire within a few minutes.
- **End-to-end encryption (Web UI):** The pairing key lives in the URL fragment (`#key`), is never sent to the relay, encrypts daemon-to-browser traffic, and verifies the WebRTC DTLS fingerprint.
- **Secret redaction:** Common API keys, tokens, and `.env` secrets are masked before leaving your machine.
- **Dangerous command confirmation:** High-risk chat commands require explicit confirmation before running.
- **Local audit log:** Every remote command is logged only on your machine at `~/.devcockpit/audit.log`.
- **Instant kill switch:** Run `devcockpit lock` (or `/lock` in Telegram) to cut off all remote access immediately.

## Limitations

- **Lid-close sleep:** Wake locks do not stop sleep when a laptop lid closes. Keep the lid open, or use AC power with an external display.
- **Windows admin windows:** Remote input cannot control elevated (Administrator) windows from a standard `devcockpit` process.
- **Locked screens:** Locking your OS screen blocks both screen capture and remote input.
- **Fresh terminals only:** Terminals opened before install/setup must be restarted to be captured.
- **Best-effort redaction:** Regex redaction cannot catch every custom secret or secrets shown in screen-share pixels.
- **IDE agent approvals:** One-tap Approve/Reject buttons vary by IDE; use Web UI screen control if unavailable.
- **Single machine:** Multi-machine dashboards are coming later.

## Uninstall

1. **Stop any running Go daemon** (and optionally revoke all paired devices):
   ```bash
   devcockpit lock
   devcockpit stop
   ```
2. **Remove shell hooks and runtime config/device state:**
   ```bash
   devcockpit uninstall
   ```
   *(Removes `# >>> devcockpit >>>` hooks from `~/.zshrc`, `~/.bashrc`, and PowerShell `$PROFILE`, plus `config.json`, `devices.json`, and `ext.addr`.)*
3. **Remove binaries, IDE extensions, and remaining `~/.devcockpit/` data (`identity.key`, `audit.log`, `danger.json`):**
   ```bash
   # macOS / Linux (source build)
   rm -f "$HOME/.local/bin/devcockpit" "$HOME/.local/bin/devcockpit-helper-macos"
   # Or if installed to /usr/local/bin:
   # sudo rm -f /usr/local/bin/devcockpit /usr/local/bin/devcockpit-helper-macos
   rm -f "$HOME/.vscode/extensions/devcockpit.devcockpit-companion-0.1.0" \
         "$HOME/.cursor/extensions/devcockpit.devcockpit-companion-0.1.0" \
         "$HOME/.windsurf/extensions/devcockpit.devcockpit-companion-0.1.0" \
         "$HOME/.antigravity/extensions/devcockpit.devcockpit-companion-0.1.0"
   rm -rf "$HOME/.devcockpit"
   ```
   ```powershell
   # Windows (PowerShell)
   Remove-Item -Recurse -Force "$env:LOCALAPPDATA\devcockpit" -ErrorAction SilentlyContinue
   Remove-Item -Recurse -Force "$env:USERPROFILE\.devcockpit" -ErrorAction SilentlyContinue
   ```
   *(If installed via a package manager: `brew uninstall devcockpit` on macOS or `winget uninstall <Org>.DevCockpit` on Windows.)*
4. **Optional extras** (only if you installed them):
   - **Self-hosted relay (Docker Compose):** `docker compose -f deploy/docker-compose.yml down -v`
   - **Cloudflare Tunnel:** `brew uninstall cloudflared` (macOS), `winget uninstall Cloudflare.cloudflared` (Windows), or `sudo dpkg -r cloudflared` (Debian/Ubuntu).
   - See [INSTALL.md](INSTALL.md#8-uninstall) for the complete step-by-step uninstall checklist.

## Troubleshooting

- **Terminals not showing up:** Make sure you opened a **new** terminal after running `devcockpit init`, and check that the IDE companion extension is enabled.
- **macOS keeps re-prompting for Screen Recording:** Recent macOS versions periodically re-prompt, and permission often attaches to your parent app (Terminal, iTerm2, or your IDE). Re-approve it in **System Settings → Privacy & Security**.
- **Screen control clicks do nothing on Windows:** Your IDE or terminal is likely running as Administrator. Restart the IDE normally (non-elevated) to allow remote input.
- **Phone cannot connect:** Check that `devcockpit` is still running, your laptop did not go to sleep (lid open), and if behind a strict firewall, confirm WebRTC/relay traffic is not blocked.

## License

TBD (MIT or Apache-2.0 — see `LICENSE` when published).
