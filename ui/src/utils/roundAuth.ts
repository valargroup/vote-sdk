import type { AttestRoundEntryResponse, PirLayout } from "../api/chain";

// Round-auth v2 signed preimage: domain tag || round_id (32 raw bytes) ||
// ea_pk (32 bytes) || pir_depth || tier0_layers || tier1_layers || poly_len
// (each u32 LE). Must match internal/votingconfig.CanonicalPayloadV2 and the
// wallet-side (librustvoting) verifier byte-for-byte.
const ROUND_AUTH_DOMAIN_TAG_V2 = "zcash-shielded-vote:round-auth:v2";

// Round-auth v3 signs suite 1 (P-521 tally) rounds: domain tag || round_id
// (32 raw bytes) || crypto_suite (u32 LE) || len(ea_pk) (u32 LE) || ea_pk
// (67 bytes) || pir_depth || tier0_layers || tier1_layers || poly_len (u32
// LE each). Must match internal/votingconfig.CanonicalPayloadV3.
const ROUND_AUTH_DOMAIN_TAG_V3 = "zcash-shielded-vote:round-auth:v3";
const CRYPTO_SUITE_P521 = 1;
const P521_EA_PK_BYTES = 67;

function base64ToBytes(value: string): Uint8Array {
  const binary = atob(value);
  const bytes = new Uint8Array(binary.length);
  for (let i = 0; i < binary.length; i += 1) {
    bytes[i] = binary.charCodeAt(i);
  }
  return bytes;
}

function hexToBytes(hex: string): Uint8Array {
  const bytes = new Uint8Array(hex.length / 2);
  for (let i = 0; i < bytes.length; i += 1) {
    bytes[i] = parseInt(hex.slice(i * 2, i * 2 + 2), 16);
  }
  return bytes;
}

function u32le(value: number): Uint8Array {
  const bytes = new Uint8Array(4);
  new DataView(bytes.buffer).setUint32(0, value, true);
  return bytes;
}

export function canonicalPayloadV2(
  roundIdHex: string,
  eaPKB64: string,
  layout: PirLayout
): Uint8Array {
  const tag = new TextEncoder().encode(ROUND_AUTH_DOMAIN_TAG_V2);
  const roundIdBytes = hexToBytes(roundIdHex);
  const eaPKBytes = base64ToBytes(eaPKB64);
  const boundBytes = new Uint8Array(16);
  boundBytes.set(u32le(layout.pir_depth), 0);
  boundBytes.set(u32le(layout.tier0_layers), 4);
  boundBytes.set(u32le(layout.tier1_layers), 8);
  boundBytes.set(u32le(layout.poly_len), 12);
  const payload = new Uint8Array(
    tag.length + roundIdBytes.length + eaPKBytes.length + boundBytes.length
  );
  payload.set(tag, 0);
  payload.set(roundIdBytes, tag.length);
  payload.set(eaPKBytes, tag.length + roundIdBytes.length);
  payload.set(boundBytes, tag.length + roundIdBytes.length + eaPKBytes.length);
  return payload;
}

function concatBytes(parts: Uint8Array[]): Uint8Array {
  const out = new Uint8Array(parts.reduce((n, part) => n + part.length, 0));
  let offset = 0;
  for (const part of parts) {
    out.set(part, offset);
    offset += part.length;
  }
  return out;
}

export function canonicalPayloadV3(
  roundIdHex: string,
  eaPKB64: string,
  layout: PirLayout
): Uint8Array {
  const eaPKBytes = base64ToBytes(eaPKB64);
  if (eaPKBytes.length !== P521_EA_PK_BYTES) {
    throw new Error(`round-auth v3 needs a ${P521_EA_PK_BYTES}-byte ea_pk`);
  }
  return concatBytes([
    new TextEncoder().encode(ROUND_AUTH_DOMAIN_TAG_V3),
    hexToBytes(roundIdHex),
    u32le(CRYPTO_SUITE_P521),
    u32le(eaPKBytes.length),
    eaPKBytes,
    u32le(layout.pir_depth),
    u32le(layout.tier0_layers),
    u32le(layout.tier1_layers),
    u32le(layout.poly_len),
  ]);
}

export interface RoundAuthPayload {
  authVersion: 2 | 3;
  // Set for auth_version 3 (suite 1) entries.
  cryptoSuite?: number;
  payload: Uint8Array;
}

// roundAuthPayload signs a 32-byte Pallas ea_pk (suite 0) with v2 and a
// 67-byte P-521 ea_pk (suite 1) with v3.
export function roundAuthPayload(
  roundIdHex: string,
  eaPKB64: string,
  layout: PirLayout
): RoundAuthPayload {
  if (base64ToBytes(eaPKB64).length === P521_EA_PK_BYTES) {
    return {
      authVersion: 3,
      cryptoSuite: CRYPTO_SUITE_P521,
      payload: canonicalPayloadV3(roundIdHex, eaPKB64, layout),
    };
  }
  return { authVersion: 2, payload: canonicalPayloadV2(roundIdHex, eaPKB64, layout) };
}

export function assertMatchingRoundAuthResponse(
  response: AttestRoundEntryResponse,
  expectedAuthVersion: number,
  expectedPayloadB64: string,
  expectedPayloadHash: string
): void {
  if (response.auth_version !== expectedAuthVersion) {
    throw new Error(
      `sign-config-entry returned auth_version ${response.auth_version}; expected ${expectedAuthVersion}`
    );
  }
  if (response.canonical_payload_b64 !== expectedPayloadB64) {
    throw new Error(
      "sign-config-entry returned a canonical payload that does not bind the requested round authorization fields"
    );
  }
  if (response.signed_payload_hash !== expectedPayloadHash) {
    throw new Error(
      "sign-config-entry returned a signed payload hash that does not match the canonical payload"
    );
  }
}
