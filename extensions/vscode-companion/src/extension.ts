import * as fs from "fs";
import * as net from "net";
import * as os from "os";
import * as path from "path";
import * as vscode from "vscode";

interface ExtPayload {
  type: "ide_window" | "plan_update" | "approval_needed" | "terminal_meta";
  workspace?: string;
  pid?: number;
  window_title?: string;
  plan_path?: string;
  plan_title?: string;
  plan_content?: string;
  agent_name?: string;
  summary?: string;
  can_approve_via_cmd?: boolean;
  term_pid?: number;
  term_name?: string;
}

function readDaemonAddr(): string | null {
  try {
    const addrFile = path.join(os.homedir(), ".devcockpit", "ext.addr");
    if (fs.existsSync(addrFile)) {
      return fs.readFileSync(addrFile, "utf8").trim();
    }
  } catch {
    // daemon not running
  }
  return null;
}

function sendEvent(payload: ExtPayload): void {
  const addr = readDaemonAddr();
  if (!addr) return;
  const [host, portStr] = addr.split(":");
  const port = Number(portStr);
  if (!host || !port) return;

  const sock = net.createConnection({ host, port }, () => {
    sock.write(JSON.stringify(payload) + "\n");
    sock.end();
  });
  sock.on("error", () => {
    // daemon offline; ignore
  });
}

export function activate(context: vscode.ExtensionContext): void {
  // Enable the guarded shell hook only inside IDE-spawned terminals
  context.environmentVariableCollection.replace("DEVCOCKPIT_IDE_HOOK", "1");

  const workspaceDir = vscode.workspace.workspaceFolders?.[0]?.uri.fsPath ?? "";
  const reportWindow = () => {
    sendEvent({
      type: "ide_window",
      workspace: workspaceDir,
      pid: process.ppid || process.pid,
      window_title: vscode.workspace.name || path.basename(workspaceDir),
    });
  };

  reportWindow();

  context.subscriptions.push(
    vscode.window.onDidOpenTerminal(async (term) => {
      const pid = await term.processId;
      sendEvent({
        type: "terminal_meta",
        workspace: workspaceDir,
        term_pid: pid,
        term_name: term.name,
      });
    }),
    vscode.commands.registerCommand("devcockpit.reportStatus", reportWindow)
  );

  // Watch workspace AI agent plan markdown files
  const watcher = vscode.workspace.createFileSystemWatcher("**/*{plan,PLAN,implementation_plan,walkthrough}*.md");
  const emitPlan = async (uri: vscode.Uri) => {
    try {
      const raw = await vscode.workspace.fs.readFile(uri);
      const content = Buffer.from(raw).toString("utf8");
      sendEvent({
        type: "plan_update",
        workspace: workspaceDir,
        plan_path: uri.fsPath,
        plan_title: path.basename(uri.fsPath),
        plan_content: content.slice(0, 64 * 1024),
      });
    } catch {
      // ignore unreadable files
    }
  };
  watcher.onDidCreate(emitPlan);
  watcher.onDidChange(emitPlan);
  context.subscriptions.push(watcher);
}

export function deactivate(): void {}
