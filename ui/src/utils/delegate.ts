// Proxy delegates: Keplr accounts on the vote chain that ask coordinators to
// register them for an X handle (proxy delegation contracts-v1, revised
// registration). The admin server checks a request with
// internal/admin/register_delegate.go, which these rules mirror.

import { bech32 } from "bech32";

/** The bech32 prefix of a delegate's account address, sv1… (contracts-v1 §11.2). */
export const DELEGATE_ADDRESS_PREFIX = "sv";

/**
 * A delegate address's 20 bytes, or null unless s is the canonical form:
 * classic bech32 (not bech32m) with prefix sv, lowercase, over exactly 20
 * bytes (contracts-v1 §11.2).
 */
export function decodeDelegateAddress(s: string): Uint8Array | null {
  const decoded = bech32.decodeUnsafe(s);
  const bytes = decoded?.prefix === DELEGATE_ADDRESS_PREFIX ? bech32.fromWordsUnsafe(decoded.words) : undefined;
  if (!bytes || bytes.length !== 20) return null;
  // The decoder also takes the all-uppercase form; only the encoder's string is canonical.
  return bech32.encode(DELEGATE_ADDRESS_PREFIX, bech32.toWords(bytes)) === s ? Uint8Array.from(bytes) : null;
}

/** Whether handle is a canonical X handle: 1 to 15 bytes of [a-z0-9_] (contracts-v1 §2.5). */
export function isDelegateHandle(handle: string): boolean {
  return /^[a-z0-9_]{1,15}$/.test(handle);
}

/** The marker text a delegate's X post must equal (contracts-v1 §11.5). */
export function delegateMarker(address: string): string {
  return `zcash-vote-delegate v1 ${address}`;
}

/** The link to an entry's X post, from its canonical handle and post id. */
export function xPostUrl(handle: string, proofId: string): string {
  return `https://x.com/${handle}/status/${proofId}`;
}

/**
 * Reads a pasted X post link as the admin server accepts it,
 * https://x.com/<handle>/status/<id> or the same on twitter.com, dropping any
 * query or fragment the share button adds. The id must be a canonical post
 * id: 1 to 20 digits, no leading zero. Returns null for anything else.
 */
export function parseXPostUrl(text: string): { url: string; handle: string; proofId: string } | null {
  let url: URL;
  try {
    url = new URL(text.trim());
  } catch {
    return null;
  }
  const path = /^\/([A-Za-z0-9_]{1,15})\/status\/([1-9][0-9]{0,19})$/.exec(url.pathname);
  if (url.protocol !== "https:" || url.port || url.username || url.password || !path) return null;
  if (url.hostname !== "x.com" && url.hostname !== "twitter.com") return null;
  return { url: `https://${url.hostname}/${path[1]}/status/${path[2]}`, handle: path[1].toLowerCase(), proofId: path[2] };
}

/** The fields a delegate's registration request signs. */
export interface DelegateRequestFields {
  /** The chain the request is for. The admin server refuses any other. */
  chain_id: string;
  address: string;
  handle: string;
  proof_url: string;
  timestamp: number;
}

/**
 * The text a registration request signs with ADR-036 signArbitrary: compact
 * JSON with keys in this order, as the admin server rebuilds it.
 */
export function delegateRequestText(fields: DelegateRequestFields): string {
  const { chain_id, address, handle, proof_url, timestamp } = fields;
  return JSON.stringify({ chain_id, address, handle, proof_url, timestamp });
}
