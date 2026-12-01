import { describe, expect, it } from "vitest";
import { delegateRequestText, parseXPostUrl } from "./delegate";

describe("parseXPostUrl", () => {
  it("reads a post link as the admin server takes it", () => {
    expect(parseXPostUrl(" https://x.com/Alice_1/status/1790000000000000000?s=20 ")).toEqual({
      url: "https://x.com/Alice_1/status/1790000000000000000",
      handle: "alice_1",
      proofId: "1790000000000000000",
    });
    expect(parseXPostUrl("https://twitter.com/alice/status/1")?.url).toBe("https://twitter.com/alice/status/1");
    for (const refused of [
      "http://x.com/alice/status/1",
      "https://x.com.example/alice/status/1",
      "https://x.com/alice/status/01",
      "https://x.com/alice/status/123456789012345678901",
      "https://x.com/alice/likes/1",
    ]) {
      expect(parseXPostUrl(refused)).toBeNull();
    }
  });
});

describe("delegateRequestText", () => {
  it("is the compact JSON the admin server verifies", () => {
    expect(delegateRequestText({ timestamp: 1790000000, proof_url: "https://x.com/Alice/status/1790000000000000000", handle: "Alice", address: "sv1abc", chain_id: "svote-1" })).toBe(
      '{"chain_id":"svote-1","address":"sv1abc","handle":"Alice","proof_url":"https://x.com/Alice/status/1790000000000000000","timestamp":1790000000}',
    );
  });
});
