import React, { useEffect, useRef, useState } from "react";
import { Terminal } from "@xterm/xterm";
import { FitAddon } from "@xterm/addon-fit";
import "@xterm/xterm/css/xterm.css";
import {
  base64UrlToBytes,
  bytesToBase64Url,
  extractIdentityPubFromFragment,
  loadDeviceCreds,
  NoiseSession,
  noiseNKFinalize,
  noiseNKInitiate,
  saveDeviceCreds,
} from "./crypto";
import { compileMarkdown, validateMarkdown } from "./markdown";
import { Button, IconButton, Keycap, SegmentedControl } from "./components/Button";
import {
  IconAlertTriangle,
  IconArrowLeft,
  IconCheck,
  IconCopy,
  IconFileText,
  IconKeyboard,
  IconLock,
  IconMonitor,
  IconMousePointer,
  IconPlus,
  IconSearch,
  IconShield,
  IconTerminal,
  IconX,
} from "./components/Icons";

interface TermTab {
  id: string;
  title: string;
  cwd: string;
  offset: number;
}

interface PlanUpdate {
  path: string;
  title: string;
  project?: string;
  source?: string;
  content: string;
  updated_at?: number;
}

function mapKeyToCodeAndMods(e: KeyboardEvent): { keyCode: number; modifiers: number; utf8: string } | null {
  let modifiers = 0;
  if (e.shiftKey) modifiers |= 0x01;
  if (e.ctrlKey) modifiers |= 0x02;
  if (e.altKey) modifiers |= 0x04;
  if (e.metaKey) modifiers |= 0x08;

  switch (e.key) {
    case "Enter":
      return { keyCode: 36, modifiers, utf8: "\n" };
    case "Backspace":
      return { keyCode: 51, modifiers, utf8: "" };
    case "Tab":
      return { keyCode: 48, modifiers, utf8: "\t" };
    case "Escape":
      return { keyCode: 53, modifiers, utf8: "" };
    case " ":
    case "Space":
      return { keyCode: 49, modifiers, utf8: " " };
    case "ArrowLeft":
      return { keyCode: 123, modifiers, utf8: "" };
    case "ArrowRight":
      return { keyCode: 124, modifiers, utf8: "" };
    case "ArrowDown":
      return { keyCode: 125, modifiers, utf8: "" };
    case "ArrowUp":
      return { keyCode: 126, modifiers, utf8: "" };
    case "Delete":
      return { keyCode: 117, modifiers, utf8: "" };
    default:
      if (e.key.length === 1) {
        return { keyCode: 0, modifiers, utf8: e.key };
      }
      return null;
  }
}

export function App() {
  const [view, setView] = useState<"terminal" | "screen" | "plans">("terminal");
  const [tabs, setTabs] = useState<TermTab[]>([]);
  const [activeTerm, setActiveTerm] = useState<string>("");
  const [plans, setPlans] = useState<PlanUpdate[]>([]);
  const [selectedPlanPath, setSelectedPlanPath] = useState<string | null>(null);
  const [takeControl, setTakeControl] = useState(false);
  const [status, setStatus] = useState("Connecting...");
  const [pairingCode, setPairingCode] = useState("");
  const [needsPair, setNeedsPair] = useState(false);
  const [newPairCode, setNewPairCode] = useState<{ code: string; expiresIn: number } | null>(null);
  const [screenError, setScreenError] = useState("");

  const [showKeyboard, setShowKeyboard] = useState(false);
  const [shiftActive, setShiftActive] = useState(false);
  const [showCursor, setShowCursor] = useState(true);
  const [cursorPos, setCursorPos] = useState<{ x: number; y: number } | null>(null);
  const [mobileInputText, setMobileInputText] = useState("");
  const [searchQuery, setSearchQuery] = useState("");
  const [selectedProject, setSelectedProject] = useState<string>("all");
  const [displayLimit, setDisplayLimit] = useState(25);
  const [planViewMode, setPlanViewMode] = useState<"compiled" | "raw">("compiled");
  const [copiedPairCode, setCopiedPairCode] = useState(false);

  const termElRef = useRef<HTMLDivElement | null>(null);
  const xtermRef = useRef<Terminal | null>(null);
  const fitRef = useRef<FitAddon | null>(null);
  const wsRef = useRef<WebSocket | null>(null);
  const noiseRef = useRef<NoiseSession | null>(null);
  const pcRef = useRef<RTCPeerConnection | null>(null);
  const videoRef = useRef<HTMLVideoElement | null>(null);
  const offsetsRef = useRef<Record<string, number>>({});
  const termBuffersRef = useRef<Record<string, Uint8Array[]>>({});
  const activeTermRef = useRef<string>("");
  const sessionIdRef = useRef<string>("local");
  const idPubRef = useRef<Uint8Array | null>(null);
  const touchStartRef = useRef<{ x: number; y: number; time: number } | null>(null);
  const reconnectTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  useEffect(() => {
    activeTermRef.current = activeTerm;
    const term = xtermRef.current;
    if (!term) return;
    term.reset();
    const chunks = termBuffersRef.current[activeTerm] || [];
    for (const chunk of chunks) {
      term.write(chunk);
    }
  }, [activeTerm]);

  const ensureIdentityPub = async (): Promise<Uint8Array | null> => {
    if (idPubRef.current) return idPubRef.current;
    const parts = window.location.pathname.split("/").filter(Boolean);
    const sid = parts[1] || sessionIdRef.current;
    const fromFrag = extractIdentityPubFromFragment(sid);
    if (fromFrag) {
      idPubRef.current = fromFrag;
      return fromFrag;
    }
    try {
      const resp = await fetch("/api/idpub");
      if (resp.ok) {
        const data = await resp.json();
        if (data.id_pub) {
          const pub = base64UrlToBytes(data.id_pub);
          idPubRef.current = pub;
          if (data.session_id) {
            sessionIdRef.current = data.session_id;
            try {
              localStorage.setItem(`devcockpit_idpub_${data.session_id}`, data.id_pub);
            } catch { }
          }
          return pub;
        }
      }
    } catch {
      // ignore network errors
    }
    return null;
  };

  useEffect(() => {
    const parts = window.location.pathname.split("/").filter(Boolean);
    const sid = parts[1] || "local";
    sessionIdRef.current = sid;
    idPubRef.current = extractIdentityPubFromFragment(sid);
    if (!loadDeviceCreds(sid)) {
      setNeedsPair(true);
    }
    ensureIdentityPub().then((pub) => {
      if (pub) {
        connectWithAuth();
      }
    });
    const onOnline = () => {
      if (!noiseRef.current) {
        connectWithAuth();
      }
    };
    const onVis = () => {
      if (document.visibilityState === "visible" && !noiseRef.current) {
        connectWithAuth();
      }
    };
    window.addEventListener("online", onOnline);
    document.addEventListener("visibilitychange", onVis);
    return () => {
      window.removeEventListener("online", onOnline);
      document.removeEventListener("visibilitychange", onVis);
      if (reconnectTimerRef.current) clearTimeout(reconnectTimerRef.current);
      wsRef.current?.close();
    };
  }, []);

  const sendEncrypted = (payload: Record<string, unknown>) => {
    const ws = wsRef.current;
    const noise = noiseRef.current;
    if (!ws || ws.readyState !== WebSocket.OPEN || !noise) return;
    const pt = new TextEncoder().encode(JSON.stringify(payload));
    const pkt = noise.seal(pt);
    ws.send(JSON.stringify({ type: "nk_data", pkt_b64: bytesToBase64Url(pkt) }));
  };

  useEffect(() => {
    if (!termElRef.current || xtermRef.current) return;
    const term = new Terminal({
      cursorBlink: true,
      fontSize: 13,
      fontFamily: "var(--font-mono)",
      theme: { background: "#141415", foreground: "#ededed", cursor: "#38bdf8" },
    });
    const fit = new FitAddon();
    term.loadAddon(fit);
    term.open(termElRef.current);
    fit.fit();
    xtermRef.current = term;
    fitRef.current = fit;

    const chunks = termBuffersRef.current[activeTermRef.current] || [];
    for (const chunk of chunks) {
      term.write(chunk);
    }

    const onResize = () => {
      fit.fit();
      if (activeTermRef.current) {
        sendEncrypted({
          type: "term_resize",
          term_id: activeTermRef.current,
          cols: term.cols,
          rows: term.rows,
        });
      }
    };
    window.addEventListener("resize", onResize);
    return () => {
      window.removeEventListener("resize", onResize);
      term.dispose();
      xtermRef.current = null;
      fitRef.current = null;
    };
  }, [view]);

  const connectWithAuth = async (codeOverride?: string) => {
    const idPub = await ensureIdentityPub();
    if (!idPub) {
      setStatus("Missing identity key in URL #fragment");
      return;
    }
    const sid = sessionIdRef.current;
    const saved = loadDeviceCreds(sid);
    if (!saved && !codeOverride) {
      setNeedsPair(true);
      setStatus("Enter 6-digit pairing code");
      return;
    }

    const proto = window.location.protocol === "https:" ? "wss:" : "ws:";
    const sidQuery = sid ? `?sid=${encodeURIComponent(sid)}` : "";
    const ws = new WebSocket(`${proto}//${window.location.host}/ws/client${sidQuery}`);
    wsRef.current = ws;

    const authPayload = saved
      ? { device_id: saved.deviceId, device_key: saved.deviceKey }
      : { code: codeOverride, name: navigator.platform || "browser" };

    const { msg1, state } = noiseNKInitiate(
      idPub,
      new TextEncoder().encode(JSON.stringify(authPayload))
    );

    ws.onopen = () => {
      if (reconnectTimerRef.current) {
        clearTimeout(reconnectTimerRef.current);
        reconnectTimerRef.current = null;
      }
      setStatus("Handshaking...");
      ws.send(JSON.stringify({ type: "nk_hello", msg1_b64: bytesToBase64Url(msg1) }));
    };

    ws.onmessage = async (ev) => {
      try {
        const envelope = JSON.parse(ev.data);
        if (envelope.type === "nk_error") {
          setStatus(`Pairing error: ${envelope.error || "Authentication failed"}`);
          setNeedsPair(true);
          return;
        }
        if (envelope.type === "nk_welcome") {
          const { payload2, session } = noiseNKFinalize(state, base64UrlToBytes(envelope.msg2_b64));
          const welcome = JSON.parse(new TextDecoder().decode(payload2));
          if (welcome.device_id && welcome.device_key) {
            saveDeviceCreds(sid, { deviceId: welcome.device_id, deviceKey: welcome.device_key });
          }
          noiseRef.current = session;
          setNeedsPair(false);
          setStatus("Connected (Noise NK E2EE)");
          sendEncrypted({ type: "resume", offsets: offsetsRef.current });
          return;
        }
        if (envelope.type === "nk_data" && noiseRef.current) {
          const pt = noiseRef.current.open(base64UrlToBytes(envelope.pkt_b64));
          const msg = JSON.parse(new TextDecoder().decode(pt));
          if (msg.type === "terminals") {
            const nextTabs: TermTab[] = msg.terminals || [];
            setTabs(nextTabs);
            const cur = activeTermRef.current;
            const stillExists = nextTabs.some((t) => t.id === cur);
            if ((!cur || !stillExists) && nextTabs.length > 0) {
              const chosen = nextTabs[0].id;
              activeTermRef.current = chosen;
              setActiveTerm(chosen);
              sendEncrypted({ type: "resume", offsets: { [chosen]: offsetsRef.current[chosen] || 0 } });
            } else if (nextTabs.length === 0) {
              activeTermRef.current = "";
              setActiveTerm("");
            }
          } else if (msg.type === "term_data") {
            offsetsRef.current[msg.term_id] = msg.offset;
            const bytes = Uint8Array.from(atob(msg.data_b64), (c) => c.charCodeAt(0));
            const list = termBuffersRef.current[msg.term_id] || [];
            list.push(bytes);
            if (list.length > 500) {
              list.shift();
            }
            termBuffersRef.current[msg.term_id] = list;
            if (msg.term_id === activeTermRef.current) {
              xtermRef.current?.write(bytes);
            }
          } else if (msg.type === "plan_update") {
            setPlans((prev) => {
              const updated = [msg.plan, ...prev.filter((p) => p.path !== msg.plan.path)];
              updated.sort((a, b) => (b.updated_at || 0) - (a.updated_at || 0));
              return updated;
            });
          } else if (msg.type === "take_control") {
            setTakeControl(Boolean(msg.enabled));
          } else if (msg.type === "rtc_answer") {
            if (pcRef.current && msg.sdp) {
              const sdp = msg.sdp;
              const fpExpected = msg.fingerprint;
              const match = sdp?.sdp?.match(/a=fingerprint:sha-256\s+([0-9A-Fa-f:]+)/i);
              const actualFP = match ? match[1].toUpperCase() : "";
              if (fpExpected && actualFP !== fpExpected.toUpperCase()) {
                setScreenError("Remote DTLS fingerprint verification failed.");
                return;
              }
              await pcRef.current.setRemoteDescription(new RTCSessionDescription(sdp));
            }
          } else if (msg.type === "term_created" && msg.term_id) {
            activeTermRef.current = msg.term_id;
            setActiveTerm(msg.term_id);
            setView("terminal");
            sendEncrypted({ type: "resume", offsets: { [msg.term_id]: 0 } });
            setTimeout(() => xtermRef.current?.focus(), 50);
          } else if (msg.type === "new_pair_code" && msg.code) {
            setNewPairCode({ code: msg.code, expiresIn: msg.expires_in || 300 });
          } else if (msg.type === "screen_error") {
            setScreenError(msg.error || "Screen share error.");
          }
        }
      } catch {
        setStatus("Auth or decryption error");
      }
    };

    ws.onclose = () => {
      noiseRef.current = null;
      setStatus("Disconnected. Reconnecting...");
      if (reconnectTimerRef.current) clearTimeout(reconnectTimerRef.current);
      reconnectTimerRef.current = setTimeout(() => {
        connectWithAuth();
      }, 2500);
    };
  };

  const startWebRTC = async () => {
    setScreenError("");
    try {
      if (pcRef.current) {
        pcRef.current.close();
        pcRef.current = null;
      }
      const pc = new RTCPeerConnection({
        iceServers: [{ urls: "stun:stun.l.google.com:19302" }],
      });
      pcRef.current = pc;

      pc.addTransceiver("video", { direction: "recvonly" });

      pc.ontrack = (ev) => {
        if (videoRef.current) {
          videoRef.current.srcObject = ev.streams[0] || new MediaStream([ev.track]);
          videoRef.current.play().catch(() => { });
        }
      };

      const offer = await pc.createOffer();
      await pc.setLocalDescription(offer);

      await new Promise<void>((resolve) => {
        if (pc.iceGatheringState === "complete") {
          resolve();
        } else {
          const check = () => {
            if (pc.iceGatheringState === "complete") {
              pc.removeEventListener("icegatheringstatechange", check);
              resolve();
            }
          };
          pc.addEventListener("icegatheringstatechange", check);
          setTimeout(resolve, 1500);
        }
      });

      const sdpStr = pc.localDescription?.sdp || "";
      const match = sdpStr.match(/a=fingerprint:sha-256\s+([0-9A-Fa-f:]+)/i);
      const fp = match ? match[1].toUpperCase() : "";

      sendEncrypted({
        type: "rtc_offer",
        sdp: pc.localDescription,
        fingerprint: fp,
      });
    } catch (err: any) {
      setScreenError("Failed to initiate screen share: " + (err.message || String(err)));
    }
  };

  const stopWebRTC = () => {
    if (pcRef.current) {
      pcRef.current.close();
      pcRef.current = null;
    }
    if (videoRef.current) {
      videoRef.current.srcObject = null;
    }
    sendEncrypted({ type: "screen_stop" });
  };

  useEffect(() => {
    if (view === "screen") {
      startWebRTC();
    } else {
      if (pcRef.current) {
        stopWebRTC();
      }
    }
  }, [view]);


  useEffect(() => {
    const term = xtermRef.current;
    if (!term) return;
    const disp = term.onData((data) => {
      const tid = activeTermRef.current;
      if (tid) {
        sendEncrypted({ type: "term_input", term_id: tid, data });
      }
    });
    return () => disp.dispose();
  }, [activeTerm, view]);

  useEffect(() => {
    if (view !== "screen" || !takeControl) return;

    const handleKeyDown = (e: KeyboardEvent) => {
      const target = e.target as HTMLElement | null;
      if (target && (target.tagName === "INPUT" || target.tagName === "TEXTAREA")) {
        return;
      }
      const mapped = mapKeyToCodeAndMods(e);
      if (mapped) {
        e.preventDefault();
        sendEncrypted({
          type: "key",
          key_code: mapped.keyCode,
          mods: mapped.modifiers,
          action: 2,
          utf8: mapped.utf8,
        });
      }
    };

    window.addEventListener("keydown", handleKeyDown);
    return () => {
      window.removeEventListener("keydown", handleKeyDown);
    };
  }, [view, takeControl]);

  const sendKeyStroke = (keyCode: number, utf8: string = "", mods: number = 0) => {
    if (!takeControl) return;
    const finalMods = mods | (shiftActive ? 0x01 : 0);
    sendEncrypted({
      type: "key",
      key_code: keyCode,
      mods: finalMods,
      action: 2,
      utf8: shiftActive && utf8.length === 1 ? utf8.toUpperCase() : utf8,
    });
  };

  const sendMouseEvent = (clientX: number, clientY: number, button: number, action: number) => {
    if (!videoRef.current) return;
    const v = videoRef.current;
    const rect = v.getBoundingClientRect();
    if (rect.width <= 0 || rect.height <= 0) return;

    const vw = v.videoWidth || rect.width;
    const vh = v.videoHeight || rect.height;
    const videoRatio = vw / vh;
    const elemRatio = rect.width / rect.height;

    let renderW = rect.width;
    let renderH = rect.height;
    let offX = 0;
    let offY = 0;

    if (elemRatio > videoRatio) {
      renderH = rect.height;
      renderW = rect.height * videoRatio;
      offX = (rect.width - renderW) / 2;
    } else {
      renderW = rect.width;
      renderH = rect.width / videoRatio;
      offY = (rect.height - renderH) / 2;
    }

    const clickX = clientX - rect.left - offX;
    const clickY = clientY - rect.top - offY;

    const x = Math.max(0, Math.min(1, clickX / renderW));
    const y = Math.max(0, Math.min(1, clickY / renderH));

    setCursorPos({
      x: ((offX + x * renderW) / rect.width) * 100,
      y: ((offY + y * renderH) / rect.height) * 100,
    });

    if (takeControl) {
      sendEncrypted({ type: "mouse", x, y, button, action });
    }
  };

  const selectedPlan = selectedPlanPath ? plans.find((p) => p.path === selectedPlanPath) : null;

  const projectCounts = plans.reduce<Record<string, number>>((acc, p) => {
    const proj = p.project || "Workspace";
    acc[proj] = (acc[proj] || 0) + 1;
    return acc;
  }, {});
  const projectNames = Object.keys(projectCounts).sort((a, b) => projectCounts[b] - projectCounts[a] || a.localeCompare(b));

  const filteredPlans = plans.filter((p) => {
    const proj = p.project || "Workspace";
    if (selectedProject !== "all" && proj !== selectedProject) return false;
    if (!searchQuery.trim()) return true;
    const q = searchQuery.toLowerCase();
    return (
      (p.title && p.title.toLowerCase().includes(q)) ||
      (p.project && p.project.toLowerCase().includes(q)) ||
      (p.path && p.path.toLowerCase().includes(q)) ||
      (p.content && p.content.toLowerCase().includes(q))
    );
  });
  const visiblePlans = filteredPlans.slice(0, displayLimit);

  const isConnected = status.startsWith("Connected");
  const statusDotColor = isConnected
    ? "var(--positive)"
    : status.includes("error") || status.includes("Disconnected") || status.includes("Missing")
      ? "var(--danger)"
      : "var(--warning)";

  return (
    <div style={{ display: "flex", flexDirection: "column", height: "100%", background: "var(--bg-page)", color: "var(--text-primary)" }}>
      {/* Top Instrument Header */}
      <header
        style={{
          display: "flex",
          alignItems: "center",
          justifyContent: "space-between",
          gap: 12,
          padding: "8px 16px",
          minHeight: 52,
          background: "var(--bg-deepest)",
          borderBottom: "1px solid var(--border-hairline)",
          flexWrap: "wrap",
        }}
      >
        <div style={{ display: "flex", alignItems: "center", gap: 12 }}>
          <span style={{ fontSize: 15, fontWeight: 600, letterSpacing: "-0.01em", color: "var(--text-primary)" }}>
            devcockpit
          </span>
          <div
            style={{
              display: "inline-flex",
              alignItems: "center",
              gap: 6,
              padding: "4px 8px",
              borderRadius: 6,
              background: "var(--bg-card)",
              border: "1px solid var(--border-hairline)",
              fontSize: 12,
              color: "var(--text-secondary)",
            }}
          >
            <span className="dc-status-dot" style={{ background: statusDotColor }} />
            <span className="tabular-nums">{status}</span>
          </div>
        </div>

        <SegmentedControl
          aria-label="Primary view"
          value={view}
          onChange={(v) => setView(v)}
          options={[
            { value: "terminal", label: "Terminals", count: tabs.length, icon: <IconTerminal size={14} /> },
            { value: "plans", label: "Plans", count: plans.length, icon: <IconFileText size={14} /> },
            { value: "screen", label: "Screen", icon: <IconMonitor size={14} /> },
          ]}
        />

        <div style={{ display: "flex", alignItems: "center", gap: 8 }}>
          {!needsPair && isConnected && (
            <Button
              variant="secondary"
              size="md"
              icon={<IconPlus size={15} />}
              onClick={() => sendEncrypted({ type: "request_pair_code" })}
            >
              Pair device
            </Button>
          )}
          <Button
            variant="danger"
            size="md"
            icon={<IconLock size={15} />}
            onClick={() => sendEncrypted({ type: "lock" })}
          >
            Lock
          </Button>
        </div>
      </header>

      {/* New Pairing Code Banner */}
      {newPairCode && (
        <div
          style={{
            background: "var(--bg-card)",
            borderBottom: "1px solid var(--border-hairline)",
            padding: "8px 16px",
            display: "flex",
            alignItems: "center",
            gap: 12,
            flexWrap: "wrap",
            fontSize: 13,
          }}
        >
          <span style={{ color: "var(--text-secondary)" }}>
            Pairing code (single-use, <span className="tabular-nums">{Math.round(newPairCode.expiresIn / 60)}m</span>):
          </span>
          <code
            className="tabular-nums"
            style={{
              fontFamily: "var(--font-mono)",
              fontSize: 15,
              fontWeight: 600,
              letterSpacing: "0.14em",
              color: "var(--accent-text)",
              background: "var(--bg-deepest)",
              padding: "4px 10px",
              borderRadius: 6,
              border: "1px solid var(--border-hairline-strong)",
            }}
          >
            {newPairCode.code}
          </code>
          <Button
            variant="secondary"
            size="sm"
            icon={copiedPairCode ? <IconCheck size={14} /> : <IconCopy size={14} />}
            onClick={() => {
              navigator.clipboard?.writeText(newPairCode.code).then(() => {
                setCopiedPairCode(true);
                setTimeout(() => setCopiedPairCode(false), 1500);
              }).catch(() => {});
            }}
          >
            {copiedPairCode ? "Copied" : "Copy"}
          </Button>
          <span style={{ color: "var(--text-muted)", fontSize: 12 }}>
            Open <code style={{ fontFamily: "var(--font-mono)", color: "var(--text-secondary)" }}>{window.location.origin}</code> on your second device
          </span>
          <Button
            variant="ghost"
            size="sm"
            onClick={() => setNewPairCode(null)}
            style={{ marginLeft: "auto" }}
          >
            Dismiss
          </Button>
        </div>
      )}

      {/* Centered Pairing Card when device is unpaired */}
      {needsPair && (
        <div
          style={{
            flex: 1,
            display: "flex",
            alignItems: "center",
            justifyContent: "center",
            padding: 24,
            background: "var(--bg-page)",
          }}
        >
          <form
            onSubmit={(e) => {
              e.preventDefault();
              connectWithAuth(pairingCode.trim());
            }}
            style={{
              width: "100%",
              maxWidth: 380,
              background: "var(--bg-card)",
              border: "1px solid var(--border-hairline-strong)",
              borderRadius: 16,
              padding: 24,
              display: "flex",
              flexDirection: "column",
              gap: 16,
              boxShadow: "inset 0 1px 0 rgba(255, 255, 255, 0.05)",
            }}
          >
            <div style={{ display: "flex", alignItems: "center", gap: 10 }}>
              <div
                style={{
                  width: 36,
                  height: 36,
                  borderRadius: 8,
                  background: "var(--bg-raised)",
                  border: "1px solid var(--border-hairline-strong)",
                  display: "flex",
                  alignItems: "center",
                  justifyContent: "center",
                  color: "var(--accent)",
                }}
              >
                <IconShield size={18} />
              </div>
              <div>
                <h1 style={{ margin: 0, fontSize: 16, fontWeight: 500, color: "var(--text-primary)" }}>
                  Pair this device
                </h1>
                <p style={{ margin: "2px 0 0", fontSize: 13, color: "var(--text-secondary)" }}>
                  Enter the 6-digit code shown in your host CLI
                </p>
              </div>
            </div>

            <input
              className="dc-input tabular-nums"
              value={pairingCode}
              onChange={(e) => setPairingCode(e.target.value)}
              placeholder="000000"
              maxLength={6}
              autoFocus
              style={{
                height: 44,
                fontSize: 20,
                fontFamily: "var(--font-mono)",
                letterSpacing: "0.24em",
                textAlign: "center",
              }}
            />

            <Button type="submit" variant="primary" size="lg" disabled={pairingCode.trim().length === 0}>
              Pair device
            </Button>
          </form>
        </div>
      )}

      {/* Terminal View */}
      {!needsPair && view === "terminal" && (
        <div style={{ flex: 1, display: "flex", flexDirection: "column", minHeight: 0 }}>
          <div
            style={{
              display: "flex",
              gap: 4,
              padding: "6px 16px",
              background: "var(--bg-deepest)",
              borderBottom: "1px solid var(--border-hairline)",
              overflowX: "auto",
              alignItems: "center",
            }}
          >
            {tabs.map((t) => {
              const isActive = t.id === activeTerm;
              return (
                <div
                  key={t.id}
                  role="tab"
                  aria-selected={isActive}
                  tabIndex={0}
                  className="dc-term-tab"
                  onClick={() => {
                    setActiveTerm(t.id);
                    if (!(t.id in offsetsRef.current)) {
                      sendEncrypted({ type: "resume", offsets: { [t.id]: 0 } });
                    }
                  }}
                  onKeyDown={(e) => {
                    if (e.key === "Enter" || e.key === " ") {
                      e.preventDefault();
                      setActiveTerm(t.id);
                    }
                  }}
                >
                  <span>{t.title}</span>
                  {tabs.length > 1 && (
                    <button
                      type="button"
                      className="dc-term-tab-close"
                      aria-label={`Close ${t.title}`}
                      title="Close terminal"
                      onClick={(e) => {
                        e.stopPropagation();
                        sendEncrypted({ type: "term_close", term_id: t.id });
                      }}
                    >
                      <IconX size={12} />
                    </button>
                  )}
                </div>
              );
            })}
            <Button
              variant="ghost"
              size="sm"
              icon={<IconPlus size={14} />}
              title="Open a new terminal"
              onClick={() => sendEncrypted({ type: "term_create" })}
            >
              New terminal
            </Button>
          </div>
          <div ref={termElRef} style={{ flex: 1, padding: 8, minHeight: 0, background: "var(--bg-page)" }} />
        </div>
      )}

      {/* Plans View */}
      {!needsPair && view === "plans" && (
        <div style={{ flex: 1, display: "flex", flexDirection: "column", minHeight: 0 }}>
          <div
            style={{
              display: "flex",
              gap: 8,
              padding: "8px 16px",
              background: "var(--bg-deepest)",
              borderBottom: "1px solid var(--border-hairline)",
              alignItems: "center",
              flexWrap: "wrap",
            }}
          >
            {selectedPlan ? (
              <Button
                variant="ghost"
                size="sm"
                icon={<IconArrowLeft size={14} />}
                onClick={() => setSelectedPlanPath(null)}
              >
                Back to plans
              </Button>
            ) : (
              <Button
                variant="ghost"
                size="sm"
                icon={<IconArrowLeft size={14} />}
                onClick={() => setView("terminal")}
              >
                Back to terminal
              </Button>
            )}
            <span style={{ color: "var(--border-hairline-strong)" }}>/</span>
            <span style={{ fontSize: 13, fontWeight: 500, color: "var(--text-primary)" }}>
              {selectedPlan ? (selectedPlan.title || "Plan details") : `Plans (${plans.length})`}
            </span>
          </div>

          {!selectedPlan && (
            <div style={{ padding: "12px 16px", borderBottom: "1px solid var(--border-hairline)", display: "flex", flexDirection: "column", alignItems: "center", gap: 8 }}>
              <div style={{ width: "100%", maxWidth: 760, position: "relative", display: "flex", alignItems: "center", gap: 8 }}>
                <div style={{ position: "relative", flex: 1 }}>
                  <IconSearch
                    size={15}
                    style={{
                      position: "absolute",
                      left: 12,
                      top: "50%",
                      transform: "translateY(-50%)",
                      color: "var(--text-muted)",
                      pointerEvents: "none",
                    }}
                  />
                  <input
                    type="text"
                    className="dc-input"
                    value={searchQuery}
                    onChange={(e) => setSearchQuery(e.target.value)}
                    placeholder="Search plans by title, project, or content"
                    style={{ width: "100%", paddingLeft: 36, paddingRight: searchQuery ? 36 : 12 }}
                  />
                  {searchQuery && (
                    <IconButton
                      variant="ghost"
                      size="sm"
                      aria-label="Clear search"
                      onClick={() => setSearchQuery("")}
                      style={{ position: "absolute", right: 4, top: "50%", transform: "translateY(-50%)" }}
                    >
                      <IconX size={14} />
                    </IconButton>
                  )}
                </div>
              </div>
              {projectNames.length > 1 && (
                <div style={{ width: "100%", maxWidth: 760, display: "flex", alignItems: "center", gap: 6, flexWrap: "wrap" }}>
                  <Button
                    variant="toggle"
                    size="sm"
                    pressed={selectedProject === "all"}
                    onClick={() => setSelectedProject("all")}
                  >
                    All <span className="tabular-nums" style={{ opacity: 0.75 }}>{plans.length}</span>
                  </Button>
                  {projectNames.map((proj) => (
                    <Button
                      key={proj}
                      variant="toggle"
                      size="sm"
                      pressed={selectedProject === proj}
                      onClick={() => setSelectedProject(proj)}
                    >
                      {proj} <span className="tabular-nums" style={{ opacity: 0.75 }}>{projectCounts[proj]}</span>
                    </Button>
                  ))}
                </div>
              )}
            </div>
          )}

          <div style={{ flex: 1, overflowY: "auto", padding: "20px 16px" }}>
            <div style={{ maxWidth: 760, margin: "0 auto" }}>
              {selectedPlan ? (() => {
                const validation = validateMarkdown(selectedPlan.content, selectedPlan.path);
                const showCompiled = planViewMode === "compiled" && validation.valid;
                const compiled = showCompiled ? compileMarkdown(selectedPlan.content, selectedPlan.path) : null;

                return (
                  <div
                    style={{
                      border: "1px solid var(--border-hairline)",
                      borderRadius: 12,
                      padding: 24,
                      background: "var(--bg-card)",
                    }}
                  >
                    <div style={{ display: "flex", justifyContent: "space-between", alignItems: "flex-start", marginBottom: 8, flexWrap: "wrap", gap: 12 }}>
                      <div style={{ display: "flex", alignItems: "center", gap: 10, flexWrap: "wrap" }}>
                        <h2 style={{ margin: 0, fontSize: 20, fontWeight: 500, color: "var(--text-primary)", letterSpacing: "-0.01em" }}>
                          {selectedPlan.title || selectedPlan.path.split("/").pop()}
                        </h2>
                        {selectedPlan.project && (
                          <span className="dc-project-badge">{selectedPlan.project}</span>
                        )}
                      </div>
                      <div style={{ display: "flex", alignItems: "center", gap: 8, flexWrap: "wrap" }}>
                        <span
                          className="tabular-nums"
                          style={{
                            display: "inline-flex",
                            alignItems: "center",
                            gap: 5,
                            fontSize: 12,
                            padding: "4px 8px",
                            borderRadius: 6,
                            fontWeight: 500,
                            background: !validation.valid
                              ? "var(--danger-tint)"
                              : validation.warnings.length > 0
                                ? "var(--warning-tint)"
                                : "var(--positive-tint)",
                            color: !validation.valid
                              ? "var(--danger-text)"
                              : validation.warnings.length > 0
                                ? "#e3b341"
                                : "var(--positive)",
                            border: `1px solid ${!validation.valid ? "var(--danger-border)" : validation.warnings.length > 0 ? "var(--warning-border)" : "var(--positive-border)"}`,
                          }}
                        >
                          {!validation.valid ? (
                            <>
                              <IconX size={13} />
                              Invalid .md
                            </>
                          ) : validation.warnings.length > 0 ? (
                            <>
                              <IconAlertTriangle size={13} />
                              Valid .md ({validation.warnings.length})
                            </>
                          ) : (
                            <>
                              <IconCheck size={13} />
                              Valid .md
                            </>
                          )}
                        </span>

                        <SegmentedControl
                          aria-label="Plan display mode"
                          value={showCompiled ? "compiled" : "raw"}
                          onChange={(m) => setPlanViewMode(m)}
                          options={[
                            { value: "compiled", label: "Compiled", disabled: !validation.valid },
                            { value: "raw", label: "Raw .md" },
                          ]}
                        />
                      </div>
                    </div>

                    <div
                      className="tabular-nums"
                      style={{
                        display: "flex",
                        alignItems: "center",
                        justifyContent: "space-between",
                        gap: 12,
                        flexWrap: "wrap",
                        fontSize: 12,
                        color: "var(--text-muted)",
                        marginBottom: 16,
                        paddingBottom: 16,
                        borderBottom: "1px solid var(--border-hairline)",
                      }}
                    >
                      <span style={{ fontFamily: "var(--font-mono)", wordBreak: "break-all" }}>{selectedPlan.path}</span>
                      <span>{selectedPlan.updated_at ? new Date(selectedPlan.updated_at).toLocaleString() : "Recently updated"}</span>
                    </div>

                    {!validation.valid && (
                      <div
                        style={{
                          background: "var(--danger-tint)",
                          border: "1px solid var(--danger-border)",
                          color: "var(--danger-text)",
                          padding: "12px 16px",
                          borderRadius: 8,
                          fontSize: 13,
                          marginBottom: 16,
                        }}
                      >
                        <strong style={{ fontWeight: 500 }}>Markdown validation failed (showing raw fallback):</strong>
                        <ul style={{ margin: "6px 0 0", paddingLeft: 18 }}>
                          {validation.errors.map((err, idx) => (
                            <li key={idx}>{err}</li>
                          ))}
                        </ul>
                      </div>
                    )}

                    {validation.valid && validation.warnings.length > 0 && (
                      <div
                        style={{
                          background: "var(--warning-tint)",
                          border: "1px solid var(--warning-border)",
                          color: "#e3b341",
                          padding: "12px 16px",
                          borderRadius: 8,
                          fontSize: 13,
                          marginBottom: 16,
                        }}
                      >
                        <strong style={{ fontWeight: 500 }}>Markdown validation warnings:</strong>
                        <ul style={{ margin: "6px 0 0", paddingLeft: 18 }}>
                          {validation.warnings.map((w, idx) => (
                            <li key={idx}>{w}</li>
                          ))}
                        </ul>
                      </div>
                    )}

                    {compiled ? (
                      <div style={{ fontSize: 14, color: "var(--text-primary)" }}>
                        {compiled}
                      </div>
                    ) : (
                      <pre
                        style={{
                          whiteSpace: "pre-wrap",
                          fontSize: 13,
                          fontFamily: "var(--font-mono)",
                          background: "var(--bg-deepest)",
                          padding: 16,
                          borderRadius: 8,
                          border: "1px solid var(--border-hairline)",
                          lineHeight: 1.55,
                          margin: 0,
                        }}
                      >
                        {selectedPlan.content}
                      </pre>
                    )}
                  </div>
                );
              })() : (
                <>
                  {filteredPlans.length === 0 ? (
                    <p style={{ color: "var(--text-muted)", textAlign: "center", marginTop: 48, fontSize: 14 }}>
                      {searchQuery ? `No plans matching "${searchQuery}"` : "No plans found in workspace or ~/.gemini/antigravity/brain"}
                    </p>
                  ) : (
                    <div style={{ display: "flex", flexDirection: "column", gap: 12 }}>
                      <div className="tabular-nums" style={{ fontSize: 12, color: "var(--text-muted)" }}>
                        Showing {Math.min(visiblePlans.length, filteredPlans.length)} of {filteredPlans.length} plans
                        {searchQuery ? ` (filtered from ${plans.length})` : ""}
                      </div>
                      {visiblePlans.map((p) => (
                        <button
                          key={p.path}
                          type="button"
                          className="dc-plan-card"
                          onClick={() => setSelectedPlanPath(p.path)}
                        >
                          <div style={{ display: "flex", justifyContent: "space-between", alignItems: "center", gap: 12, marginBottom: 6 }}>
                            <div style={{ display: "flex", alignItems: "center", gap: 8, minWidth: 0 }}>
                              <span className="dc-project-badge">{p.project || "Workspace"}</span>
                              <span style={{ fontSize: 15, fontWeight: 500, color: "var(--text-primary)", overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>
                                {p.title || p.path.split("/").pop()}
                              </span>
                            </div>
                            <span className="tabular-nums" style={{ fontSize: 12, color: "var(--text-muted)", flexShrink: 0 }}>
                              {p.updated_at ? new Date(p.updated_at).toLocaleString() : "Recently updated"}
                            </span>
                          </div>
                          <div
                            style={{
                              fontSize: 12,
                              color: "var(--text-muted)",
                              marginBottom: 8,
                              fontFamily: "var(--font-mono)",
                              overflow: "hidden",
                              textOverflow: "ellipsis",
                              whiteSpace: "nowrap",
                            }}
                          >
                            {p.path}
                          </div>
                          <div
                            style={{
                              fontSize: 13,
                              color: "var(--text-secondary)",
                              lineHeight: 1.5,
                              maxHeight: 40,
                              overflow: "hidden",
                              textOverflow: "ellipsis",
                              display: "-webkit-box",
                              WebkitLineClamp: 2,
                              WebkitBoxOrient: "vertical",
                            }}
                          >
                            {p.content.slice(0, 240)}
                          </div>
                        </button>
                      ))}
                      {filteredPlans.length > displayLimit && (
                        <div style={{ display: "flex", gap: 8, justifyContent: "center", marginTop: 12, marginBottom: 24 }}>
                          <Button
                            variant="secondary"
                            size="md"
                            onClick={() => setDisplayLimit((prev) => prev + 25)}
                          >
                            Load more (+25)
                          </Button>
                          <Button
                            variant="ghost"
                            size="md"
                            onClick={() => setDisplayLimit(filteredPlans.length)}
                          >
                            Show all ({filteredPlans.length})
                          </Button>
                        </div>
                      )}
                    </div>
                  )}
                </>
              )}
            </div>
          </div>
        </div>
      )}

      {/* Screen Share View */}
      {!needsPair && view === "screen" && (
        <div style={{ flex: 1, display: "flex", flexDirection: "column", padding: 12, gap: 12, minHeight: 0 }}>
          {screenError && (
            <div
              style={{
                display: "flex",
                alignItems: "center",
                gap: 8,
                background: "var(--danger-tint)",
                border: "1px solid var(--danger-border)",
                color: "var(--danger-text)",
                padding: "8px 12px",
                borderRadius: 8,
                fontSize: 13,
              }}
            >
              <IconAlertTriangle size={15} />
              <span>{screenError}</span>
            </div>
          )}

          <div style={{ display: "flex", gap: 8, alignItems: "center", flexWrap: "wrap" }}>
            <Button
              variant={takeControl ? "danger" : "primary"}
              size="md"
              onClick={() => {
                const next = !takeControl;
                setTakeControl(next);
                sendEncrypted({ type: "take_control", enabled: next });
              }}
            >
              {takeControl ? "Release control" : "Take control"}
            </Button>

            <Button
              variant="toggle"
              size="md"
              pressed={showKeyboard}
              icon={<IconKeyboard size={15} />}
              onClick={() => setShowKeyboard((prev) => !prev)}
            >
              Keyboard
            </Button>

            <Button
              variant="toggle"
              size="md"
              pressed={showCursor}
              icon={<IconMousePointer size={15} />}
              onClick={() => setShowCursor((prev) => !prev)}
            >
              Cursor: {showCursor ? "On" : "Off"}
            </Button>

            <div
              style={{
                display: "inline-flex",
                alignItems: "center",
                gap: 6,
                fontSize: 12,
                color: takeControl ? "var(--danger-text)" : "var(--text-secondary)",
                padding: "0 4px",
              }}
            >
              <span
                className="dc-status-dot"
                style={{ background: takeControl ? "var(--danger)" : "var(--warning)" }}
              />
              <span>{takeControl ? "Remote control active" : "View-only"}</span>
            </div>

            <Button
              variant="danger"
              size="md"
              onClick={() => {
                stopWebRTC();
                setView("terminal");
              }}
              style={{ marginLeft: "auto" }}
            >
              Stop share
            </Button>
          </div>

          {/* Mobile Virtual Keyboard Drawer */}
          {showKeyboard && (
            <div
              style={{
                background: "var(--bg-card)",
                border: "1px solid var(--border-hairline)",
                borderRadius: 12,
                padding: 12,
                display: "flex",
                flexDirection: "column",
                gap: 8,
              }}
            >
              <div style={{ display: "flex", gap: 8 }}>
                <input
                  type="text"
                  className="dc-input"
                  value={mobileInputText}
                  onChange={(e) => setMobileInputText(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === "Enter") {
                      e.preventDefault();
                      if (mobileInputText) {
                        for (const char of mobileInputText) {
                          sendKeyStroke(0, char);
                        }
                        setMobileInputText("");
                      }
                      sendKeyStroke(36, "\n");
                    } else if (e.key === "Backspace" && !mobileInputText) {
                      sendKeyStroke(51);
                    }
                  }}
                  placeholder="Type to send text"
                  style={{ flex: 1 }}
                />
                <Button
                  variant="primary"
                  size="md"
                  onClick={() => {
                    if (mobileInputText) {
                      for (const char of mobileInputText) {
                        sendKeyStroke(0, char);
                      }
                      setMobileInputText("");
                    }
                  }}
                >
                  Send
                </Button>
              </div>

              <div style={{ display: "flex", gap: 6, flexWrap: "wrap", alignItems: "center" }}>
                <Keycap
                  pressed={shiftActive}
                  onClick={() => setShiftActive((prev) => !prev)}
                >
                  Shift
                </Keycap>
                {[
                  { label: "Esc", code: 53, str: "", mods: 0 },
                  { label: "Tab", code: 48, str: "\t", mods: 0 },
                  { label: "Enter", code: 36, str: "\n", mods: 0 },
                  { label: "Del", code: 51, str: "", mods: 0 },
                  { label: "Space", code: 49, str: " ", mods: 0 },
                  { label: "↑", code: 126, str: "", mods: 0 },
                  { label: "↓", code: 125, str: "", mods: 0 },
                  { label: "←", code: 123, str: "", mods: 0 },
                  { label: "→", code: 124, str: "", mods: 0 },
                  { label: "⌘C", code: 8, str: "c", mods: 0x08 },
                  { label: "⌘V", code: 9, str: "v", mods: 0x08 },
                  { label: "⌘Z", code: 6, str: "z", mods: 0x08 },
                  { label: "⌘S", code: 1, str: "s", mods: 0x08 },
                ].map((b) => (
                  <Keycap
                    key={b.label}
                    onClick={() => sendKeyStroke(b.code, b.str, b.mods)}
                  >
                    {b.label}
                  </Keycap>
                ))}
              </div>
            </div>
          )}

          <div
            style={{
              flex: 1,
              position: "relative",
              width: "100%",
              minHeight: 0,
              background: "var(--bg-deepest)",
              border: "1px solid var(--border-hairline)",
              borderRadius: 12,
              overflow: "hidden",
              touchAction: "none",
            }}
          >
            <video
              ref={videoRef}
              autoPlay
              playsInline
              muted
              onClick={(e) => {
                sendMouseEvent(e.clientX, e.clientY, 0, 3);
              }}
              onContextMenu={(e) => {
                e.preventDefault();
                sendMouseEvent(e.clientX, e.clientY, 1, 3);
              }}
              onTouchStart={(e) => {
                if (e.touches.length > 0) {
                  const t = e.touches[0];
                  touchStartRef.current = { x: t.clientX, y: t.clientY, time: Date.now() };
                  sendMouseEvent(t.clientX, t.clientY, 0, 1);
                }
              }}
              onTouchMove={(e) => {
                if (e.touches.length > 0) {
                  const t = e.touches[0];
                  sendMouseEvent(t.clientX, t.clientY, 0, 0);
                }
              }}
              onTouchEnd={(e) => {
                if (e.changedTouches.length > 0) {
                  const t = e.changedTouches[0];
                  const start = touchStartRef.current;
                  touchStartRef.current = null;
                  if (start) {
                    const dx = t.clientX - start.x;
                    const dy = t.clientY - start.y;
                    const dist = Math.sqrt(dx * dx + dy * dy);
                    const elapsed = Date.now() - start.time;
                    if (dist < 20 && elapsed < 500) {
                      // Tap gesture: deliver a full click
                      sendMouseEvent(t.clientX, t.clientY, 0, 3);
                      return;
                    }
                  }
                  sendMouseEvent(t.clientX, t.clientY, 0, 2);
                }
              }}
              style={{
                width: "100%",
                height: "100%",
                objectFit: "contain",
                cursor: takeControl ? "crosshair" : "default",
              }}
            />

            {/* Virtual mouse cursor indicator */}
            {showCursor && cursorPos && (
              <div
                style={{
                  position: "absolute",
                  left: `${cursorPos.x}%`,
                  top: `${cursorPos.y}%`,
                  transform: "translate3d(-50%, -50%, 0)",
                  width: 18,
                  height: 18,
                  pointerEvents: "none",
                  display: "flex",
                  alignItems: "center",
                  justifyContent: "center",
                }}
              >
                <div
                  style={{
                    width: 12,
                    height: 12,
                    borderRadius: "50%",
                    background: "rgba(229, 72, 77, 0.92)",
                    border: "2px solid #ededed",
                    boxShadow: "0 2px 6px rgba(0, 0, 0, 0.55)",
                  }}
                />
              </div>
            )}
          </div>
        </div>
      )}
    </div>
  );
}
