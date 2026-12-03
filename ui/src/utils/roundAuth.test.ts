import { describe, expect, it } from "vitest";
import {
  assertMatchingRoundAuthResponse,
  canonicalPayloadV2,
  roundAuthPayload,
} from "./roundAuth";

const layout = {
  pir_depth: 19,
  tier0_layers: 12,
  tier1_layers: 7,
  poly_len: 4096,
};

function toBase64(bytes: Uint8Array): string {
  let binary = "";
  for (const byte of bytes) binary += String.fromCharCode(byte);
  return btoa(binary);
}

describe("round-auth v2 response validation", () => {
  it("rejects an old v2 server payload that omits poly_len", () => {
    const payload = canonicalPayloadV2(
      "aa".repeat(32),
      toBase64(Uint8Array.from({ length: 32 }, (_, index) => index)),
      layout
    );
    const expectedPayloadB64 = toBase64(payload);
    const expectedPayloadHash = "expected-hash";

    expect(Array.from(payload.slice(-4))).toEqual([0, 16, 0, 0]);
    expect(() =>
      assertMatchingRoundAuthResponse(
        {
          canonical_payload_b64: toBase64(payload.slice(0, -4)),
          signed_payload_hash: "legacy-hash",
          auth_version: 2,
        },
        2,
        expectedPayloadB64,
        expectedPayloadHash
      )
    ).toThrow(/does not bind/);
  });

  it("rejects a mismatched hash even when the payload matches", () => {
    expect(() =>
      assertMatchingRoundAuthResponse(
        {
          canonical_payload_b64: "expected-payload",
          signed_payload_hash: "wrong-hash",
          auth_version: 2,
        },
        2,
        "expected-payload",
        "expected-hash"
      )
    ).toThrow(/hash/);
  });
});

describe("round-auth v3", () => {
  it("signs a 67-byte P-521 ea_pk with the v3 layout", () => {
    const eaPk = Uint8Array.from({ length: 67 }, (_, index) => (index === 0 ? 2 : 0x11));
    const { authVersion, cryptoSuite, payload } = roundAuthPayload(
      "ab".repeat(32),
      toBase64(eaPk),
      layout
    );
    const tag = new TextEncoder().encode("zcash-shielded-vote:round-auth:v3");
    expect(authVersion).toBe(3);
    expect(cryptoSuite).toBe(1);
    expect(Array.from(payload.slice(0, tag.length))).toEqual(Array.from(tag));
    const afterRound = tag.length + 32;
    expect(Array.from(payload.slice(afterRound, afterRound + 8))).toEqual([1, 0, 0, 0, 67, 0, 0, 0]);
    expect(Array.from(payload.slice(afterRound + 8, afterRound + 75))).toEqual(Array.from(eaPk));
    expect(payload.length).toBe(tag.length + 32 + 8 + 67 + 16);
  });

  it("keeps v2 for a 32-byte Pallas ea_pk", () => {
    const { authVersion } = roundAuthPayload("ab".repeat(32), toBase64(new Uint8Array(32)), layout);
    expect(authVersion).toBe(2);
  });
});
