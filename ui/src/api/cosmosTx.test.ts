import { describe, expect, it } from "vitest";
import {
  encodeCreateVotingSessionPayload,
  encodeRegisterDelegatePayload,
  encodeSubmitDelegateBallot,
  type CreateVotingSessionValue,
} from "./cosmosTx";

/** Lowercase hex of bytes. */
function hex(bytes: Uint8Array): string {
  return Array.from(bytes, (byte) => byte.toString(16).padStart(2, "0")).join("");
}

/** A MsgCreateVotingSession payload as the publish flow builds it. */
function session(proxyDelegation: boolean): CreateVotingSessionValue {
  return {
    creator: "sv1creator",
    snapshotHeight: 1000,
    snapshotBlockhash: new Uint8Array(32).fill(1),
    proposalsHash: new Uint8Array(32).fill(2),
    voteEndTime: 1_893_456_000,
    nullifierImtRoot: new Uint8Array(32).fill(3),
    ncRoot: new Uint8Array(32).fill(4),
    proposals: [{ id: 1, title: "Upgrade", description: "", options: [{ index: 0, label: "Yes" }, { index: 1, label: "No" }] }],
    description: "",
    title: "Round",
    discussionURL: "",
    proxyDelegation,
  };
}

describe("encodeCreateVotingSessionPayload", () => {
  it("sets field 12 only for a proxy delegation round", () => {
    const plain = encodeCreateVotingSessionPayload(session(false));
    const proxy = encodeCreateVotingSessionPayload(session(true));
    expect(Array.from(proxy.slice(plain.length))).toEqual([0x60, 0x01]);
    expect(Array.from(proxy.slice(0, plain.length))).toEqual(Array.from(plain));
  });
});

describe("proxy delegate messages", () => {
  it("encodes MsgRegisterDelegate as fields 1 to 4", () => {
    const payload = encodeRegisterDelegatePayload({ creator: "c", address: "a", handle: "h", proofId: "1" });
    expect(hex(payload)).toBe("0a0163" + "120161" + "1a0168" + "220131");
  });

  it("packs a ballot's options in proposal order, option 0 included", () => {
    const ballot = encodeSubmitDelegateBallot({ creator: "c", voteRoundId: new Uint8Array([0xaa, 0xbb]), options: [0, 2, 1] });
    expect(hex(ballot)).toBe("0a0163" + "1202aabb" + "1a03000201");
  });
});
