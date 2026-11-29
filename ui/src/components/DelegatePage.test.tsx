// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { DelegatePage } from "./DelegatePage";
import * as chainApi from "../api/chain";
import * as cosmosTx from "../api/cosmosTx";
import type { UseWallet } from "../hooks/useWallet";

const ADDRESS = "sv1qypqxpq9qcrsszg2pvxq6rs0zqg3yyc546l6ah";

vi.mock("../api/chain", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/chain")>();
  return {
    ...actual,
    getApiBase: () => "https://vote.example",
    fetchChainId: vi.fn(async () => "svote-1"),
    getProtocolCapabilities: vi.fn(async () => ({ proxy_delegation_version: 1 })),
    getDelegateByAddress: vi.fn(),
    getPendingDelegates: vi.fn(async () => []),
    findNewestDelegateEntry: vi.fn(async () => null),
    registerDelegate: vi.fn(async () => ({ status: "pending", expires_at: 1 })),
    listRounds: vi.fn(),
    getDelegateBallot: vi.fn(async () => null),
  };
});
vi.mock("../api/cosmosTx", () => ({ submitDelegateBallot: vi.fn(async () => ({ code: 0, tx_hash: "AB" })) }));

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
let container: HTMLDivElement;
let root: Root;
const signPayload = vi.fn<UseWallet["signPayload"]>(async () => ({ signature: "c2ln", pubKey: "cHVi" }));
const wallet = { address: ADDRESS, chainId: "svote-1", signer: {}, source: "keplr", signPayload } as unknown as UseWallet;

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

/** The button labelled label, if rendered. */
const button = (label: string) => Array.from(container.querySelectorAll("button")).find((b) => b.textContent?.trim() === label);
/** Let async loads and handlers finish. */
const settle = () => new Promise((resolve) => setTimeout(resolve, 20));

/** Types value into the input with id. */
async function type(id: string, value: string) {
  const input = container.querySelector<HTMLInputElement>(`#${id}`)!;
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(input, value);
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
}

it("shows the marker and sends a signed request for the post's canonical link", async () => {
  vi.mocked(chainApi.getDelegateByAddress).mockResolvedValue(null);
  await act(async () => {
    root.render(<DelegatePage wallet={wallet} />);
    await settle();
  });
  expect(container.textContent).toContain(`zcash-vote-delegate v1 ${ADDRESS}`);
  expect(container.textContent).toContain("Not registered.");

  await type("delegate-handle", "@Alice");
  await type("delegate-post", "https://x.com/alice/status/1790000000000000000?s=20");
  await act(async () => {
    button("Sign and send request")!.click();
    await settle();
  });
  const signed = JSON.parse(signPayload.mock.calls[0][0]);
  expect(signed).toMatchObject({ chain_id: "svote-1", address: ADDRESS, handle: "alice", proof_url: "https://x.com/alice/status/1790000000000000000" });
  expect(chainApi.registerDelegate).toHaveBeenCalledWith({ ...signed, signature: "c2ln", pub_key: "cHVi" });
});

it("hides the registration form while the chain has proxy delegation off", async () => {
  vi.mocked(chainApi.getDelegateByAddress).mockResolvedValue(null);
  vi.mocked(chainApi.getProtocolCapabilities).mockResolvedValueOnce({});
  await act(async () => {
    root.render(<DelegatePage wallet={wallet} />);
    await settle();
  });
  expect(container.textContent).toContain("hasn't enabled proxy delegation");
  expect(container.querySelector("#delegate-handle")).toBeNull();
});

it("drops a status read that finishes after Keplr switched accounts", async () => {
  const other = "sv1zqfrzgqdxxqr6qa3f5j7wn4p8l3e2c7yhwkkwr";
  let finishFirst!: (entry: chainApi.ProxyDelegateEntry) => void;
  vi.mocked(chainApi.getDelegateByAddress).mockImplementation((address) =>
    address === ADDRESS ? new Promise((resolve) => (finishFirst = resolve)) : Promise.resolve(null),
  );
  await act(async () => {
    root.render(<DelegatePage wallet={wallet} />);
    await settle();
  });
  await act(async () => {
    root.render(<DelegatePage wallet={{ ...wallet, address: other }} />);
    await settle();
  });
  await act(async () => {
    finishFirst({ index: 17, address: ADDRESS, handle: "alice", proof_id: "1" });
    await settle();
  });
  expect(container.textContent).toContain("Not registered.");
  expect(container.textContent).not.toContain("Ballots");
});

/** An open proxy round with two proposals, and a plain round the page skips. */
const ROUNDS = {
  rounds: [
    {
      vote_round_id: btoa("\x01".repeat(32)),
      status: 1,
      title: "Proxy round",
      proxy_delegation: { enabled: true },
      proposals: [
        { id: 1, title: "First", description: "", options: [{ label: "Yes" }, { label: "No" }] },
        { id: 2, title: "Second", description: "", options: [{ label: "A" }, { label: "B" }, { label: "C" }] },
      ],
    },
    { vote_round_id: btoa("\x02".repeat(32)), status: 1, title: "Plain round", proposals: [] },
  ],
};

/** Renders the page for entry #17, picks the options labelled labels and confirms the ballot. */
async function sendBallot(...labels: string[]) {
  vi.mocked(chainApi.getDelegateByAddress).mockResolvedValue({ index: 17, address: ADDRESS, handle: "alice", proof_id: "1" });
  vi.mocked(chainApi.listRounds).mockResolvedValue(ROUNDS);
  await act(async () => {
    root.render(<DelegatePage wallet={wallet} />);
    await settle();
  });
  expect(container.textContent).toContain("Registered as #17 @alice");
  expect(container.textContent).toContain("ask the coordinators to retire #17");
  expect(container.textContent).not.toContain("Plain round");

  const radio = (label: string) =>
    Array.from(container.querySelectorAll("label")).find((l) => l.textContent?.trim() === label)!.querySelector("input")!;
  for (const label of labels) await act(async () => radio(label).click());
  await act(async () => button("Send ballot")!.click());
  expect(cosmosTx.submitDelegateBallot).not.toHaveBeenCalled();
  await act(async () => {
    button("Confirm ballot")!.click();
    await settle();
  });
}

it("sends a ballot's choices in proposal order after a confirmation", async () => {
  await sendBallot("No", "C");
  expect(cosmosTx.submitDelegateBallot).toHaveBeenCalledOnce();
  const [, , roundId, options] = vi.mocked(cosmosTx.submitDelegateBallot).mock.calls[0];
  expect(roundId).toBe("01".repeat(32));
  expect(options).toEqual([1, 2]);
});

it("shows the stored ballot after code 57 and doesn't count a different one", async () => {
  vi.mocked(cosmosTx.submitDelegateBallot).mockResolvedValueOnce({ code: 57, codespace: "vote", tx_hash: "AB", log: "ballot exists" });
  vi.mocked(chainApi.getDelegateBallot)
    .mockResolvedValueOnce(null)
    .mockResolvedValueOnce({ delegate_index: 17, options: [0, 2], height: 9 });
  await sendBallot("No", "C");
  expect(container.textContent).toContain("Your ballot landed at height 9.");
  expect(container.textContent).toContain("this one didn't count");
});
