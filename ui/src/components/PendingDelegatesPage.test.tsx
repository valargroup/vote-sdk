// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { PendingDelegatesPage } from "./PendingDelegatesPage";
import * as cosmosTx from "../api/cosmosTx";
import type { UseWallet } from "../hooks/useWallet";

const ADDRESS = "sv1qypqxpq9qcrsszg2pvxq6rs0zqg3yyc546l6ah";

vi.mock("../api/chain", () => ({
  getApiBase: () => "https://vote.example",
  getProtocolCapabilities: vi.fn(async () => ({ proxy_delegation_version: 1 })),
  supportsProxyDelegation: () => true,
  getPendingDelegates: vi.fn(async () => [
    {
      address: ADDRESS,
      handle: "alice",
      proof_url: "https://x.com/Alice/status/1790000000000000000",
      proof_id: "1790000000000000000",
      requested_at: 1,
      expires_at: 2,
    },
  ]),
}));
vi.mock("../api/cosmosTx", () => ({ proposeRegisterDelegate: vi.fn(async () => ({ code: 0, tx_hash: "ABCDEF0123456789" })) }));

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
let container: HTMLDivElement;
let root: Root;
beforeEach(() => {
  vi.clearAllMocks();
  container = document.createElement("div");
  document.body.appendChild(container);
  root = createRoot(container);
});
afterEach(async () => {
  await act(async () => root.unmount());
  container.remove();
});

it("shows each request's post and marker and proposes its registration", async () => {
  const wallet = { address: "sv1coordinator", signer: {} } as UseWallet;
  await act(async () => {
    root.render(<PendingDelegatesPage wallet={wallet} />);
    await new Promise((resolve) => setTimeout(resolve, 20));
  });
  expect(container.querySelector("a")!.getAttribute("href")).toBe("https://x.com/Alice/status/1790000000000000000");
  expect(container.textContent).toContain(`zcash-vote-delegate v1 ${ADDRESS}`);

  const propose = Array.from(container.querySelectorAll("button")).find((b) => b.textContent === "Propose registration")!;
  await act(async () => propose.click());
  expect(cosmosTx.proposeRegisterDelegate).toHaveBeenCalledWith("https://vote.example", wallet.signer, {
    address: ADDRESS,
    handle: "alice",
    proofId: "1790000000000000000",
  });
  expect(container.textContent).toContain("Proposed");
});
