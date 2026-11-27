import assert from "node:assert/strict";
import {
  bytesToHex,
  extractAndVerifySDPFingerprint,
  hexToBytes,
  noiseNKFinalize,
  noiseNKInitiate,
} from "../src/crypto.ts";

const rs = hexToBytes("8f40c5adb68f25624ae5b214ea767a6ec94d829d3d7b5e1ad1ba6f3e2138285f");
const ePriv = hexToBytes("202122232425262728292a2b2c2d2e2f303132333435363738393a3b3c3d3e3f");

const expectedMsg1 = "358072d6365880d1aeea329adf9121383851ed21a28e3b75e965d0d2cd166254ad7eba1831b66b234d975f54e6359a6f97258b7b16cdce40c34414";
const expectedMsg2 = "79a631eede1bf9c98f12032cdeadd0e7a079398fc786b88cc846ec89af85a51a6a781824c74f661923a5154cadfc6cdb93d3681149b5420b";
const expectedPkt1 = "0000000000000000d7977730879a87904087b828f3d38175bdc36df0b56aef6d906b";
const expectedPkt2 = "000000000000000065f921b02ed8693aab2d1fba2a12c8f0740d5d6bec315c203328";

const { msg1, state } = noiseNKInitiate(rs, new TextEncoder().encode("pair:123456"), ePriv);
assert.equal(bytesToHex(msg1), expectedMsg1, "Noise NK msg1 mismatch vs Go!");

const { payload2, session } = noiseNKFinalize(state, hexToBytes(expectedMsg2));
assert.equal(new TextDecoder().decode(payload2), "ok:dev_1", "Noise NK payload2 mismatch vs Go!");

const pkt1 = session.seal(new TextEncoder().encode("go-ts-ping"));
assert.equal(bytesToHex(pkt1), expectedPkt1, "Noise NK pkt1 mismatch vs Go!");

const pt2 = session.open(hexToBytes(expectedPkt2));
assert.equal(new TextDecoder().decode(pt2), "ts-go-pong", "Noise NK pkt2 decrypt mismatch vs Go!");

// Verify authenticated SDP fingerprint check (no k_dtls)
const sdp = "v=0\r\na=fingerprint:sha-256 AA:BB:CC:DD:EE:FF\r\n";
assert.equal(extractAndVerifySDPFingerprint(sdp, "aa:bb:cc:dd:ee:ff"), "AA:BB:CC:DD:EE:FF");
assert.throws(() => extractAndVerifySDPFingerprint(sdp, "11:22:33:44"));

console.log("PASS: Go <-> TypeScript Noise_NK_25519_ChaChaPoly_SHA256 vectors match byte-for-byte!");
