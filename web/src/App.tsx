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

interface TermTab {
  id: string;
  title: string;
  cwd: string;
  offset: number;
}

interface PlanUpdate {
  path: string;
  title: string;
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
  const [displayLimit, setDisplayLimit] = useState(25);
  const [planViewMode, setPlanViewMode] = useState<"compiled" | "raw">("compiled");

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
      theme: { background: "#0d1117", foreground: "#e6edf3" },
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

  const filteredPlans = plans.filter((p) => {
    if (!searchQuery.trim()) return true;
    const q = searchQuery.toLowerCase();
    return (
      (p.title && p.title.toLowerCase().includes(q)) ||
      (p.path && p.path.toLowerCase().includes(q)) ||
      (p.content && p.content.toLowerCase().includes(q))
    );
  });
  const visiblePlans = filteredPlans.slice(0, displayLimit);

  return (
    <div style={{ display: "flex", flexDirection: "column", height: "100%" }}>
      <header style={{ display: "flex", gap: 8, padding: "8px 12px", borderBottom: "1px solid #30363d", alignItems: "center", flexWrap: "wrap" }}>
        <strong>devcockpit</strong>
        <span style={{ fontSize: 12, color: "#8b949e" }}>{status}</span>
        {needsPair && (
          <form
            onSubmit={(e) => {
              e.preventDefault();
              connectWithAuth(pairingCode.trim());
            }}
            style={{ display: "flex", gap: 6 }}
          >
            <input
              value={pairingCode}
              onChange={(e) => setPairingCode(e.target.value)}
              placeholder="6-digit code"
              maxLength={6}
              style={{ width: 100 }}
            />
            <button type="submit">Pair</button>
          </form>
        )}
        <div style={{ display: "flex", gap: 6, marginLeft: "auto", flexWrap: "wrap" }}>
          {!needsPair && status.startsWith("Connected") && (
            <button
              onClick={() => sendEncrypted({ type: "request_pair_code" })}
              style={{ background: "#21262d", color: "#58a6ff", border: "1px solid #30363d", padding: "4px 8px", borderRadius: 4, cursor: "pointer" }}
            >
              + Pair Device
            </button>
          )}
          <button onClick={() => setView("terminal")}>Terminals ({tabs.length})</button>
          <button onClick={() => setView("plans")}>Plans ({plans.length})</button>
          <button onClick={() => setView("screen")}>Screen</button>
          <button style={{ background: "#b62324", color: "#fff", border: "none", padding: "4px 8px", borderRadius: 4, cursor: "pointer" }} onClick={() => sendEncrypted({ type: "lock" })}>Lock</button>
        </div>
      </header>

      {newPairCode && (
        <div style={{ background: "#161b22", borderBottom: "1px solid #30363d", padding: "8px 12px", display: "flex", alignItems: "center", gap: 12, flexWrap: "wrap", fontSize: 13 }}>
          <span>
            New Pairing Code (single-use, {Math.round(newPairCode.expiresIn / 60)}m):{" "}
            <strong style={{ fontSize: 16, letterSpacing: 2, color: "#58a6ff", background: "#0d1117", padding: "2px 8px", borderRadius: 4, border: "1px solid #30363d" }}>
              {newPairCode.code}
            </strong>
          </span>
          <span style={{ color: "#8b949e" }}>
            Open <code>{window.location.origin}</code> on your second device and enter this code.
          </span>
          <button
            onClick={() => setNewPairCode(null)}
            style={{ marginLeft: "auto", background: "#21262d", color: "#8b949e", border: "1px solid #30363d", borderRadius: 4, padding: "2px 8px", cursor: "pointer" }}
          >
            Dismiss
          </button>
        </div>
      )}

      {view === "terminal" && (
        <div style={{ flex: 1, display: "flex", flexDirection: "column", minHeight: 0 }}>
          <div style={{ display: "flex", gap: 6, padding: "6px 12px", borderBottom: "1px solid #21262d", overflowX: "auto", alignItems: "center" }}>
            {tabs.map((t) => (
              <div
                key={t.id}
                onClick={() => {
                  setActiveTerm(t.id);
                  if (!(t.id in offsetsRef.current)) {
                    sendEncrypted({ type: "resume", offsets: { [t.id]: 0 } });
                  }
                }}
                style={{
                  display: "inline-flex",
                  alignItems: "center",
                  gap: 6,
                  fontWeight: t.id === activeTerm ? 700 : 400,
                  background: t.id === activeTerm ? "#1f6feb" : "#21262d",
                  color: "#e6edf3",
                  border: "1px solid #30363d",
                  borderRadius: 4,
                  padding: "4px 10px",
                  cursor: "pointer",
                  fontSize: 13,
                  whiteSpace: "nowrap",
                }}
              >
                <span>{t.title}</span>
                {tabs.length > 1 && (
                  <span
                    title="Close terminal"
                    onClick={(e) => {
                      e.stopPropagation();
                      sendEncrypted({ type: "term_close", term_id: t.id });
                    }}
                    style={{
                      marginLeft: 2,
                      color: t.id === activeTerm ? "#dbeafe" : "#8b949e",
                      fontWeight: 700,
                      padding: "0 3px",
                      borderRadius: 3,
                    }}
                  >
                    ×
                  </span>
                )}
              </div>
            ))}
            <button
              title="Open a new terminal"
              onClick={() => sendEncrypted({ type: "term_create" })}
              style={{
                background: "#21262d",
                color: "#58a6ff",
                border: "1px dashed #30363d",
                borderRadius: 4,
                padding: "4px 10px",
                cursor: "pointer",
                fontSize: 13,
                fontWeight: 600,
                whiteSpace: "nowrap",
              }}
            >
              + New Terminal
            </button>
          </div>
          <div ref={termElRef} style={{ flex: 1, padding: 6, minHeight: 0 }} />
        </div>
      )}

      {view === "plans" && (
        <div style={{ flex: 1, display: "flex", flexDirection: "column", minHeight: 0 }}>
          <div style={{ display: "flex", gap: 8, padding: "8px 12px", borderBottom: "1px solid #21262d", alignItems: "center", flexWrap: "wrap" }}>
            <button
              onClick={() => setView("terminal")}
              style={{
                background: "#21262d",
                color: "#c9d1d9",
                border: "1px solid #30363d",
                borderRadius: 4,
                padding: "4px 10px",
                cursor: "pointer",
                fontSize: 13,
              }}
            >
              ← Back to Terminal
            </button>
            {selectedPlan && (
              <button
                onClick={() => setSelectedPlanPath(null)}
                style={{
                  background: "#21262d",
                  color: "#c9d1d9",
                  border: "1px solid #30363d",
                  borderRadius: 4,
                  padding: "4px 10px",
                  cursor: "pointer",
                  fontSize: 13,
                }}
              >
                ← Back to Plans List
              </button>
            )}
            <strong style={{ fontSize: 14, marginLeft: 4 }}>
              {selectedPlan ? (selectedPlan.title || "Plan Details") : `Plans (${plans.length})`}
            </strong>
          </div>

          {!selectedPlan && (
            <div style={{ padding: "8px 12px", borderBottom: "1px solid #21262d", display: "flex", gap: 8, alignItems: "center" }}>
              <input
                type="text"
                value={searchQuery}
                onChange={(e) => setSearchQuery(e.target.value)}
                placeholder="🔍 Search plans by title, path, or content..."
                style={{
                  flex: 1,
                  background: "#0d1117",
                  color: "#e6edf3",
                  border: "1px solid #30363d",
                  borderRadius: 6,
                  padding: "6px 12px",
                  fontSize: 13,
                }}
              />
              {searchQuery && (
                <button
                  onClick={() => setSearchQuery("")}
                  style={{
                    background: "#21262d",
                    color: "#8b949e",
                    border: "1px solid #30363d",
                    borderRadius: 4,
                    padding: "4px 8px",
                    cursor: "pointer",
                    fontSize: 12,
                  }}
                >
                  Clear
                </button>
              )}
            </div>
          )}

          <div style={{ flex: 1, overflowY: "auto", padding: 12 }}>
            {selectedPlan ? (() => {
              const validation = validateMarkdown(selectedPlan.content, selectedPlan.path);
              const showCompiled = planViewMode === "compiled" && validation.valid;
              const compiled = showCompiled ? compileMarkdown(selectedPlan.content, selectedPlan.path) : null;

              return (
                <div style={{ border: "1px solid #30363d", borderRadius: 8, padding: 16, background: "#0d1117" }}>
                  <div style={{ display: "flex", justifyContent: "space-between", alignItems: "center", marginBottom: 8, flexWrap: "wrap", gap: 8 }}>
                    <h2 style={{ margin: 0, fontSize: 18, color: "#58a6ff" }}>{selectedPlan.title || selectedPlan.path.split("/").pop()}</h2>
                    <div style={{ display: "flex", alignItems: "center", gap: 8, flexWrap: "wrap" }}>
                      <span
                        style={{
                          fontSize: 11,
                          padding: "2px 8px",
                          borderRadius: 12,
                          fontWeight: 600,
                          background: !validation.valid
                            ? "rgba(248, 81, 73, 0.15)"
                            : validation.warnings.length > 0
                              ? "rgba(210, 153, 34, 0.15)"
                              : "rgba(46, 160, 67, 0.15)",
                          color: !validation.valid
                            ? "#ff7b72"
                            : validation.warnings.length > 0
                              ? "#e3b341"
                              : "#3fb950",
                          border: `1px solid ${!validation.valid ? "#f85149" : validation.warnings.length > 0 ? "#d29922" : "#2ea043"}`,
                        }}
                      >
                        {!validation.valid
                          ? "✕ Invalid .md"
                          : validation.warnings.length > 0
                            ? `⚠ Valid .md (${validation.warnings.length} warning${validation.warnings.length > 1 ? "s" : ""})`
                            : "✓ Valid .md"}
                      </span>
                      <div style={{ display: "flex", border: "1px solid #30363d", borderRadius: 6, overflow: "hidden" }}>
                        <button
                          onClick={() => setPlanViewMode("compiled")}
                          disabled={!validation.valid}
                          style={{
                            background: showCompiled ? "#1f6feb" : "#21262d",
                            color: !validation.valid ? "#484f58" : showCompiled ? "#ffffff" : "#c9d1d9",
                            border: "none",
                            padding: "4px 10px",
                            cursor: validation.valid ? "pointer" : "not-allowed",
                            fontSize: 12,
                            fontWeight: 600,
                          }}
                        >
                          Compiled
                        </button>
                        <button
                          onClick={() => setPlanViewMode("raw")}
                          style={{
                            background: !showCompiled ? "#1f6feb" : "#21262d",
                            color: !showCompiled ? "#ffffff" : "#c9d1d9",
                            border: "none",
                            borderLeft: "1px solid #30363d",
                            padding: "4px 10px",
                            cursor: "pointer",
                            fontSize: 12,
                            fontWeight: 600,
                          }}
                        >
                          Raw .md
                        </button>
                      </div>
                      <span style={{ fontSize: 12, color: "#8b949e" }}>
                        {selectedPlan.updated_at ? new Date(selectedPlan.updated_at).toLocaleString() : "Recently updated"}
                      </span>
                    </div>
                  </div>
                  <div style={{ fontSize: 12, color: "#8b949e", marginBottom: 12, fontFamily: "monospace", wordBreak: "break-all" }}>
                    {selectedPlan.path}
                  </div>

                  {!validation.valid && (
                    <div style={{ background: "rgba(248, 81, 73, 0.1)", border: "1px solid #f85149", color: "#ff7b72", padding: "8px 12px", borderRadius: 6, fontSize: 12, marginBottom: 12 }}>
                      <strong>Markdown validation failed (showing raw fallback):</strong>
                      <ul style={{ margin: "4px 0 0", paddingLeft: 18 }}>
                        {validation.errors.map((err, idx) => (
                          <li key={idx}>{err}</li>
                        ))}
                      </ul>
                    </div>
                  )}

                  {validation.valid && validation.warnings.length > 0 && (
                    <div style={{ background: "rgba(210, 153, 34, 0.1)", border: "1px solid #d29922", color: "#e3b341", padding: "8px 12px", borderRadius: 6, fontSize: 12, marginBottom: 12 }}>
                      <strong>Markdown validation warnings:</strong>
                      <ul style={{ margin: "4px 0 0", paddingLeft: 18 }}>
                        {validation.warnings.map((w, idx) => (
                          <li key={idx}>{w}</li>
                        ))}
                      </ul>
                    </div>
                  )}

                  {compiled ? (
                    <div style={{ background: "#0d1117", padding: "4px 2px", fontSize: 14, color: "#e6edf3" }}>
                      {compiled}
                    </div>
                  ) : (
                    <pre style={{ whiteSpace: "pre-wrap", fontSize: 13, background: "#161b22", padding: 14, borderRadius: 6, border: "1px solid #30363d", lineHeight: 1.5 }}>
                      {selectedPlan.content}
                    </pre>
                  )}
                </div>
              );
            })() : (
              <>
                {filteredPlans.length === 0 ? (
                  <p style={{ color: "#8b949e", textAlign: "center", marginTop: 40 }}>
                    {searchQuery ? `No plans matching "${searchQuery}"` : "No plans found in workspace or ~/.gemini/antigravity/brain."}
                  </p>
                ) : (
                  <div style={{ display: "flex", flexDirection: "column", gap: 10 }}>
                    <div style={{ fontSize: 12, color: "#8b949e", marginBottom: 2 }}>
                      Showing {Math.min(visiblePlans.length, filteredPlans.length)} of {filteredPlans.length} plans
                      {searchQuery ? ` (filtered from ${plans.length})` : ""}
                    </div>
                    {visiblePlans.map((p) => (
                      <div
                        key={p.path}
                        onClick={() => setSelectedPlanPath(p.path)}
                        style={{
                          border: "1px solid #30363d",
                          borderRadius: 8,
                          padding: "12px 16px",
                          background: "#161b22",
                          cursor: "pointer",
                          transition: "border-color 0.15s",
                        }}
                        onMouseEnter={(e) => (e.currentTarget.style.borderColor = "#58a6ff")}
                        onMouseLeave={(e) => (e.currentTarget.style.borderColor = "#30363d")}
                      >
                        <div style={{ display: "flex", justifyContent: "space-between", alignItems: "center", marginBottom: 6 }}>
                          <strong style={{ fontSize: 15, color: "#58a6ff" }}>{p.title || p.path.split("/").pop()}</strong>
                          <span style={{ fontSize: 12, color: "#8b949e" }}>
                            {p.updated_at ? new Date(p.updated_at).toLocaleString() : "Recently updated"}
                          </span>
                        </div>
                        <div style={{ fontSize: 12, color: "#8b949e", marginBottom: 8, fontFamily: "monospace", overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>
                          {p.path}
                        </div>
                        <div style={{ fontSize: 13, color: "#c9d1d9", maxHeight: 42, overflow: "hidden", textOverflow: "ellipsis", display: "-webkit-box", WebkitLineClamp: 2, WebkitBoxOrient: "vertical" }}>
                          {p.content.slice(0, 240)}
                        </div>
                      </div>
                    ))}
                    {filteredPlans.length > displayLimit && (
                      <div style={{ display: "flex", gap: 8, justifyContent: "center", marginTop: 12, marginBottom: 24 }}>
                        <button
                          onClick={() => setDisplayLimit((prev) => prev + 25)}
                          style={{
                            background: "#21262d",
                            color: "#58a6ff",
                            border: "1px solid #30363d",
                            borderRadius: 6,
                            padding: "8px 16px",
                            cursor: "pointer",
                            fontSize: 13,
                            fontWeight: 600,
                          }}
                        >
                          Load More (+25)
                        </button>
                        <button
                          onClick={() => setDisplayLimit(filteredPlans.length)}
                          style={{
                            background: "#21262d",
                            color: "#8b949e",
                            border: "1px solid #30363d",
                            borderRadius: 6,
                            padding: "8px 16px",
                            cursor: "pointer",
                            fontSize: 13,
                          }}
                        >
                          Show All ({filteredPlans.length})
                        </button>
                      </div>
                    )}
                  </div>
                )}
              </>
            )}
          </div>
        </div>
      )}

      {view === "screen" && (
        <div style={{ flex: 1, display: "flex", flexDirection: "column", padding: 8, gap: 8, minHeight: 0 }}>
          {screenError && (
            <div style={{ background: "#3e1b1b", border: "1px solid #f85149", color: "#ff7b72", padding: "8px 12px", borderRadius: 6, fontSize: 13 }}>
              ⚠️ {screenError}
            </div>
          )}
          <div style={{ display: "flex", gap: 8, alignItems: "center", flexWrap: "wrap" }}>
            <button onClick={() => {
              const next = !takeControl;
              setTakeControl(next);
              sendEncrypted({ type: "take_control", enabled: next });
            }}>
              {takeControl ? "Release Control (View-Only)" : "Take Control"}
            </button>
            <button onClick={() => { stopWebRTC(); setView("terminal"); }}>Stop Share</button>
            <button
              onClick={() => setShowKeyboard((prev) => !prev)}
              style={{
                background: showKeyboard ? "#1f6feb" : "#21262d",
                color: "#e6edf3",
                border: "1px solid #30363d",
                borderRadius: 4,
                padding: "4px 8px",
                cursor: "pointer",
                fontSize: 13,
              }}
            >
              ⌨️ Keyboard
            </button>
            <button
              onClick={() => setShowCursor((prev) => !prev)}
              style={{
                background: showCursor ? "#238636" : "#21262d",
                color: "#e6edf3",
                border: "1px solid #30363d",
                borderRadius: 4,
                padding: "4px 8px",
                cursor: "pointer",
                fontSize: 13,
              }}
            >
              🖱️ Cursor: {showCursor ? "ON" : "OFF"}
            </button>
            <span style={{ fontSize: 12, color: takeControl ? "#f85149" : "#d29922" }}>
              {takeControl ? "Remote Control Active" : "View-Only"}
            </span>
          </div>

          {/* Floating / Virtual Mobile Keyboard Drawer */}
          {showKeyboard && (
            <div
              style={{
                background: "#161b22",
                border: "1px solid #30363d",
                borderRadius: 8,
                padding: 8,
                display: "flex",
                flexDirection: "column",
                gap: 6,
              }}
            >
              <div style={{ display: "flex", gap: 6 }}>
                <input
                  type="text"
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
                  placeholder="Tap here to type on mobile keyboard..."
                  style={{
                    flex: 1,
                    background: "#0d1117",
                    color: "#e6edf3",
                    border: "1px solid #30363d",
                    borderRadius: 4,
                    padding: "6px 10px",
                    fontSize: 14,
                  }}
                />
                <button
                  type="button"
                  onClick={() => {
                    if (mobileInputText) {
                      for (const char of mobileInputText) {
                        sendKeyStroke(0, char);
                      }
                      setMobileInputText("");
                    }
                  }}
                  style={{
                    background: "#1f6feb",
                    color: "#fff",
                    border: "none",
                    borderRadius: 4,
                    padding: "6px 12px",
                    cursor: "pointer",
                    fontSize: 13,
                  }}
                >
                  Send
                </button>
              </div>

              <div style={{ display: "flex", gap: 4, flexWrap: "wrap", alignItems: "center" }}>
                <button
                  type="button"
                  onClick={() => setShiftActive((prev) => !prev)}
                  style={{
                    background: shiftActive ? "#1f6feb" : "#21262d",
                    color: shiftActive ? "#ffffff" : "#c9d1d9",
                    fontWeight: shiftActive ? 700 : 400,
                    border: "1px solid #30363d",
                    borderRadius: 4,
                    padding: "4px 8px",
                    fontSize: 12,
                    cursor: "pointer",
                  }}
                >
                  ⇧ Shift
                </button>
                {[
                  { label: "Esc", code: 53, str: "", mods: 0 },
                  { label: "Tab", code: 48, str: "\t", mods: 0 },
                  { label: "Enter ⏎", code: 36, str: "\n", mods: 0 },
                  { label: "⌫ Del", code: 51, str: "", mods: 0 },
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
                  <button
                    key={b.label}
                    onClick={() => sendKeyStroke(b.code, b.str, b.mods)}
                    style={{
                      background: "#21262d",
                      color: "#c9d1d9",
                      border: "1px solid #30363d",
                      borderRadius: 4,
                      padding: "4px 8px",
                      fontSize: 12,
                      cursor: "pointer",
                    }}
                  >
                    {b.label}
                  </button>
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
              background: "#000",
              borderRadius: 6,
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
                  transform: "translate(-50%, -50%)",
                  width: 18,
                  height: 18,
                  pointerEvents: "none",
                  display: "flex",
                  alignItems: "center",
                  justifyContent: "center",
                  transition: "left 0.05s ease-out, top 0.05s ease-out",
                }}
              >
                <div
                  style={{
                    width: 12,
                    height: 12,
                    borderRadius: "50%",
                    background: "rgba(255, 69, 58, 0.9)",
                    border: "2px solid #ffffff",
                    boxShadow: "0 0 6px rgba(0,0,0,0.8)",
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
