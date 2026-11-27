import { x25519 } from "@noble/curves/ed25519.js";
import { chacha20poly1305 } from "@noble/ciphers/chacha.js";
import { sha256 } from "@noble/hashes/sha2.js";
import { hmac } from "@noble/hashes/hmac.js";

const PROTOCOL_NAME = new TextEncoder().encode("Noise_NK_25519_ChaChaPoly_SHA256");
const PROLOGUE = new TextEncoder().encode("devcockpit-v1.1");
const ZERO_NONCE = new Uint8Array(12);

export function base64UrlToBytes(b64u: string): Uint8Array {
  const pad = "=".repeat((4 - (b64u.length % 4)) % 4);
  const b64 = (b64u + pad).replace(/-/g, "+").replace(/_/g, "/");
  const bin = atob(b64);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

export function bytesToBase64Url(bytes: Uint8Array): string {
  let bin = "";
  for (let i = 0; i < bytes.length; i++) bin += String.fromCharCode(bytes[i]);
  return btoa(bin).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

export function hexToBytes(hex: string): Uint8Array {
  const out = new Uint8Array(hex.length / 2);
  for (let i = 0; i < out.length; i++) {
    out[i] = parseInt(hex.slice(i * 2, i * 2 + 2), 16);
  }
  return out;
}

export function bytesToHex(bytes: Uint8Array): string {
  return Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("");
}

export function extractIdentityPubFromFragment(sessionId: string): Uint8Array | null {
  const hash = window.location.hash.replace(/^#/, "").trim();
  if (hash.length > 0) {
    try {
      localStorage.setItem(`devcockpit_idpub_${sessionId}`, hash);
      history.replaceState(null, "", window.location.pathname + window.location.search);
    } catch {
      // ignore storage errors
    }
    return base64UrlToBytes(hash);
  }
  try {
    const saved = localStorage.getItem(`devcockpit_idpub_${sessionId}`);
    return saved ? base64UrlToBytes(saved) : null;
  } catch {
    return null;
  }
}

export interface DeviceCreds {
  deviceId: string;
  deviceKey: string;
}

export function loadDeviceCreds(sessionId: string): DeviceCreds | null {
  try {
    const raw = localStorage.getItem(`devcockpit_dev_${sessionId}`);
    return raw ? (JSON.parse(raw) as DeviceCreds) : null;
  } catch {
    return null;
  }
}

export function saveDeviceCreds(sessionId: string, creds: DeviceCreds): void {
  try {
    localStorage.setItem(`devcockpit_dev_${sessionId}`, JSON.stringify(creds));
  } catch {
    // ignore storage errors
  }
}

function concatBytes(...parts: Uint8Array[]): Uint8Array {
  let total = 0;
  for (const p of parts) total += p.length;
  const out = new Uint8Array(total);
  let off = 0;
  for (const p of parts) {
    out.set(p, off);
    off += p.length;
  }
  return out;
}

function noiseMixHash(h: Uint8Array, data: Uint8Array): Uint8Array {
  return sha256(concatBytes(h, data));
}

function noiseHKDF2(ck: Uint8Array, input: Uint8Array): [Uint8Array, Uint8Array] {
  const tempKey = hmac(sha256, ck, input);
  const out1 = hmac(sha256, tempKey, new Uint8Array([0x01]));
  const out2 = hmac(sha256, tempKey, concatBytes(out1, new Uint8Array([0x02])));
  return [out1, out2];
}

function noiseInitState(rs: Uint8Array): { h: Uint8Array; ck: Uint8Array } {
  let h: Uint8Array = new Uint8Array(PROTOCOL_NAME);
  const ck: Uint8Array = new Uint8Array(h);
  h = noiseMixHash(h, PROLOGUE);
  h = noiseMixHash(h, rs);
  return { h, ck };
}

export class NoiseSession {
  private txKey: Uint8Array;
  private rxKey: Uint8Array;
  private txSeq = 0n;
  private rxSeq = 0n;

  constructor(txKey: Uint8Array, rxKey: Uint8Array) {
    this.txKey = txKey;
    this.rxKey = rxKey;
  }

  seal(plaintext: Uint8Array): Uint8Array {
    const seq = this.txSeq;
    this.txSeq += 1n;

    const seqBuf = new Uint8Array(8);
    new DataView(seqBuf.buffer).setBigUint64(0, seq, false);

    const nonce = new Uint8Array(12);
    nonce.set(seqBuf, 4);

    const ct = chacha20poly1305(this.txKey, nonce).encrypt(plaintext);
    return concatBytes(seqBuf, ct);
  }

  open(packet: Uint8Array): Uint8Array {
    if (packet.length < 24) throw new Error("packet too short");
    const seq = new DataView(packet.buffer, packet.byteOffset, 8).getBigUint64(0, false);
    if (seq < this.rxSeq) throw new Error("replayed sequence");

    const nonce = new Uint8Array(12);
    nonce.set(packet.subarray(0, 8), 4);

    const pt = chacha20poly1305(this.rxKey, nonce).decrypt(packet.subarray(8));
    if (seq >= this.rxSeq) this.rxSeq = seq + 1n;
    return pt;
  }
}

export interface NoiseInitiatorState {
  ePriv: Uint8Array;
  h: Uint8Array;
  ck: Uint8Array;
}

export function noiseNKInitiate(
  rs: Uint8Array,
  payload: Uint8Array,
  ePrivOverride?: Uint8Array
): { msg1: Uint8Array; state: NoiseInitiatorState } {
  const ePriv = ePrivOverride ?? x25519.utils.randomSecretKey();
  const ePub = x25519.getPublicKey(ePriv);

  let { h, ck } = noiseInitState(rs);
  h = noiseMixHash(h, ePub);

  const es = x25519.getSharedSecret(ePriv, rs);
  const [nextCk, k1] = noiseHKDF2(ck, es);
  ck = nextCk;

  const ct1 = chacha20poly1305(k1, ZERO_NONCE, h).encrypt(payload);
  h = noiseMixHash(h, ct1);

  return {
    msg1: concatBytes(ePub, ct1),
    state: { ePriv, h, ck },
  };
}

export function noiseNKFinalize(
  state: NoiseInitiatorState,
  msg2: Uint8Array
): { payload2: Uint8Array; session: NoiseSession } {
  if (msg2.length < 48) throw new Error("msg2 too short");
  const rePub = msg2.subarray(0, 32);
  const ct2 = msg2.subarray(32);

  const h = noiseMixHash(state.h, rePub);
  const ee = x25519.getSharedSecret(state.ePriv, rePub);
  const [ck, k2] = noiseHKDF2(state.ck, ee);

  const payload2 = chacha20poly1305(k2, ZERO_NONCE, h).decrypt(ct2);
  const [c1, c2] = noiseHKDF2(ck, new Uint8Array(0));
  return { payload2, session: new NoiseSession(c1, c2) };
}

export function extractAndVerifySDPFingerprint(sdp: string, expectedFingerprint?: string): string {
  const match = sdp.match(/^a=fingerprint:sha-256\s+([0-9A-Fa-f:]+)\s*$/im);
  if (!match) throw new Error("missing DTLS fingerprint in authenticated SDP");
  const fp = match[1].toUpperCase();
  if (expectedFingerprint && expectedFingerprint.toUpperCase() !== fp) {
    throw new Error("DTLS fingerprint mismatch with authenticated SDP");
  }
  return fp;
}
