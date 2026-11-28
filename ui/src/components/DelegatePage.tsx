import { useCallback, useEffect, useRef, useState } from "react";
import { AlertCircle, CheckCircle2, Loader2, RefreshCw, Vote, Wallet } from "lucide-react";
import * as chainApi from "../api/chain";
import * as cosmosTx from "../api/cosmosTx";
import { useProxyDelegationSupported } from "../hooks/useProxyDelegationSupported";
import type { UseWallet } from "../hooks/useWallet";
import { delegateMarker, delegateRequestText, isDelegateHandle, parseXPostUrl } from "../utils/delegate";
import { CopyButton } from "./CopyButton";

/** Reason codes of a coordinator status action (contracts-v1 §2.4). */
const STATUS_REASONS: Record<number, string> = {
  1: "impersonation",
  2: "key lost or compromised",
  3: "legal",
  4: "coordinator review",
  99: "other",
};

/** What the chain and the admin server say about the connected address. */
type DelegateStatus =
  | { kind: "live"; entry: chainApi.ProxyDelegateEntry }
  | { kind: "pending"; request: chainApi.PendingDelegate }
  | { kind: "retired"; entry: chainApi.ProxyDelegateEntry }
  | { kind: "none" };

/**
 * Reads the address's status: its live entry by address, else its pending
 * request, else its newest entry if that retired.
 */
async function loadDelegateStatus(address: string): Promise<DelegateStatus> {
  const live = await chainApi.getDelegateByAddress(address);
  if (live) return { kind: "live", entry: live };
  const [pending, newest] = await Promise.all([
    chainApi.getPendingDelegates().catch(() => []),
    chainApi.findNewestDelegateEntry(address).catch(() => null),
  ]);
  const request = pending.find((row) => row.address === address);
  if (request) return { kind: "pending", request };
  if (newest?.status === chainApi.DELEGATE_RETIRED) return { kind: "retired", entry: newest };
  return { kind: "none" };
}

/** A round's id as the hex the chain's REST paths take. */
function roundIdHex(round: chainApi.ChainRound): string {
  return Array.from(atob(round.vote_round_id ?? ""), (ch) => ch.charCodeAt(0).toString(16).padStart(2, "0")).join("");
}

/** Whether a ballot answer is ErrDelegateBallotExists, code 57 in codespace vote (contracts-v1 §6). */
function isBallotExists(result: chainApi.BroadcastResult): boolean {
  return result.code === 57 && result.codespace === "vote";
}

/** The message of an error, or of a failed transaction. */
function errorText(err: unknown): string {
  return err instanceof Error ? err.message : String(err);
}

/**
 * The delegate area, for any connected account: ask coordinators to register
 * it for an X handle, see its registry status, ballot on each active proxy
 * round and retire. Delegates sign with their own account, which is the
 * address of their registry entry.
 */
export function DelegatePage({ wallet }: { wallet: UseWallet }) {
  const address = wallet.address;
  const proxySupported = useProxyDelegationSupported();
  // A status is kept with the address it was read for, and a read that
  // finishes after Keplr switched accounts is dropped.
  const [loaded, setLoaded] = useState<{ address: string; status: DelegateStatus } | null>(null);
  const connected = useRef(address);
  const [statusError, setStatusError] = useState("");
  const [loading, setLoading] = useState(false);
  // Counts Refresh clicks, so the ballot section reloads its rounds and ballots too.
  const [reloads, setReloads] = useState(0);

  const refresh = useCallback(async () => {
    if (!address) return;
    setLoading(true);
    setStatusError("");
    try {
      const status = await loadDelegateStatus(address);
      if (connected.current === address) setLoaded({ address, status });
    } catch (err) {
      if (connected.current === address) setStatusError(errorText(err));
    } finally {
      if (connected.current === address) setLoading(false);
    }
  }, [address]);

  useEffect(() => {
    connected.current = address;
    void refresh();
  }, [address, refresh]);

  const status = loaded?.address === address ? loaded.status : null;
  // Ballot and retire sign with the connected account, so they act only on its own entry.
  const live = status?.kind === "live" && status.entry.address === address ? status.entry : null;

  return (
    <div className="flex-1 overflow-y-auto">
      <div className="max-w-3xl mx-auto px-6 py-10 space-y-6">
        <div className="flex items-start justify-between gap-4">
          <div>
            <div className="flex items-center gap-2 mb-2">
              <Vote size={18} className="text-accent" />
              <h1 className="text-lg font-bold text-text-primary">Delegate</h1>
            </div>
            <p className="text-[11px] text-text-muted max-w-2xl">
              Become a public delegate that voters can lend their weight to in proxy delegation rounds. Your
              connected account is your delegate identity: post its marker on X, ask coordinators to register you,
              then vote each round with a ballot signed by this account.
            </p>
          </div>
          <button
            type="button"
            onClick={() => {
              setReloads((n) => n + 1);
              void refresh();
            }}
            disabled={!address}
            className="p-2 hover:bg-surface-3 rounded-lg text-text-muted hover:text-text-secondary cursor-pointer disabled:opacity-40"
            title="Refresh"
          >
            <RefreshCw size={14} className={loading ? "animate-spin" : ""} />
          </button>
        </div>

        <section className="bg-surface-1 border border-border-subtle rounded-xl p-5 space-y-3">
          <div className="flex flex-col gap-2 md:flex-row md:items-center md:justify-between">
            <div className="flex items-center gap-2 min-w-0 text-[11px] text-text-primary font-mono break-all">
              <Wallet size={12} className="text-text-muted shrink-0" />
              {address ?? "No Keplr account connected"}
            </div>
            {!address && (
              <button
                onClick={wallet.connect}
                disabled={wallet.connecting}
                className="px-3 py-2 bg-accent/90 hover:bg-accent text-surface-0 rounded-lg text-[11px] font-semibold cursor-pointer disabled:opacity-50"
              >
                {wallet.connecting ? "Connecting..." : "Connect Keplr"}
              </button>
            )}
          </div>
          {wallet.error && <p className="text-[10px] text-danger">{wallet.error}</p>}
          {statusError && <p className="text-[10px] text-danger">{statusError}</p>}
          {address && status && <StatusLine status={status} />}
          {proxySupported === false && (
            <p className="text-[11px] text-text-muted">This chain hasn&apos;t enabled proxy delegation, so it can&apos;t register delegates yet.</p>
          )}
          {address && !status && !statusError && (
            <p className="text-[11px] text-text-muted inline-flex items-center gap-1">
              <Loader2 size={12} className="animate-spin" /> Reading your registry status...
            </p>
          )}
        </section>

        {proxySupported && address && status && status.kind !== "live" && (
          <RegisterSection wallet={wallet} address={address} pending={status.kind === "pending" ? status.request : null} onSent={refresh} />
        )}

        {address && live && (
          <>
            <BallotsSection wallet={wallet} entry={live} reload={reloads} />
            <RetireSection wallet={wallet} entry={live} onRetired={refresh} />
          </>
        )}
      </div>
    </div>
  );
}

/** One line on the address's registry status. */
function StatusLine({ status }: { status: DelegateStatus }) {
  switch (status.kind) {
    case "live":
      return status.entry.status === chainApi.DELEGATE_SUSPENDED ? (
        <p className="text-[11px] text-warning">
          Suspended: #{status.entry.index} @{status.entry.handle}, reason{" "}
          {STATUS_REASONS[status.entry.status_reason ?? 0] ?? status.entry.status_reason}. A suspended delegate can&apos;t
          ballot or retire until coordinators lift the suspension.
        </p>
      ) : (
        <p className="text-[11px] text-success inline-flex items-center gap-1">
          <CheckCircle2 size={12} /> Registered as #{status.entry.index} @{status.entry.handle}
        </p>
      );
    case "pending":
      return (
        <p className="text-[11px] text-text-secondary">
          Pending: coordinators are reviewing your request for @{status.request.handle}. It expires{" "}
          {new Date(status.request.expires_at * 1000).toLocaleString()}.
        </p>
      );
    case "retired":
      return (
        <p className="text-[11px] text-text-secondary">
          Retired: #{status.entry.index} @{status.entry.handle}. You can register again below.
        </p>
      );
    case "none":
      return <p className="text-[11px] text-text-secondary">Not registered.</p>;
  }
}

/** Builds, signs and sends a registration request for the connected address. */
function RegisterSection({
  wallet,
  address,
  pending,
  onSent,
}: {
  wallet: UseWallet;
  address: string;
  pending: chainApi.PendingDelegate | null;
  onSent: () => Promise<void>;
}) {
  const [handleInput, setHandleInput] = useState(pending?.handle ?? "");
  const [postInput, setPostInput] = useState(pending?.proof_url ?? "");
  const [sending, setSending] = useState(false);
  const [error, setError] = useState("");
  const [message, setMessage] = useState("");

  const handle = handleInput.trim().replace(/^@/, "").toLowerCase();
  const post = parseXPostUrl(postInput);
  const marker = delegateMarker(address);
  const problem = !isDelegateHandle(handle)
    ? "An X handle is 1 to 15 letters, digits or _."
    : !post
      ? "Paste the link to your post, https://x.com/<handle>/status/<id>."
      : post.handle !== handle
        ? `That post is by @${post.handle}, not @${handle}.`
        : "";

  const send = async () => {
    if (problem || !post) return;
    setSending(true);
    setError("");
    setMessage("");
    try {
      const fields = { address, handle, proof_url: post.url, timestamp: Math.floor(Date.now() / 1000) };
      const signed = await wallet.signPayload(delegateRequestText(fields));
      const resp = await chainApi.registerDelegate({ ...fields, signature: signed.signature, pub_key: signed.pubKey });
      setMessage(
        resp.status === "registered"
          ? `This account is already registered as #${resp.delegate_index}.`
          : "Request sent. Coordinators will check your post and register you.",
      );
      await onSent();
    } catch (err) {
      setError(errorText(err));
    } finally {
      setSending(false);
    }
  };

  const inputClass =
    "w-full px-3 py-2 bg-surface-2 border border-border-subtle rounded-lg text-xs text-text-primary placeholder:text-text-muted focus:outline-none focus:border-accent/50 font-mono";

  return (
    <section className="bg-surface-1 border border-border-subtle rounded-xl p-5 space-y-4">
      <h2 className="text-xs font-semibold text-text-primary">Ask to be registered</h2>
      <ol className="list-decimal pl-4 space-y-1 text-[11px] text-text-secondary">
        <li>From your X account, post exactly this line and nothing else:</li>
      </ol>
      <div className="flex items-center gap-2">
        <code className="flex-1 min-w-0 px-3 py-2 bg-surface-2 rounded-lg text-[11px] text-text-primary font-mono break-all">{marker}</code>
        <CopyButton value={marker} label="Copy" />
      </div>
      <ol start={2} className="list-decimal pl-4 space-y-1 text-[11px] text-text-secondary">
        <li>Enter your handle and the post&apos;s link, then sign the request with this account.</li>
      </ol>
      <div className="grid gap-4 md:grid-cols-2">
        <div>
          <label className="block text-[11px] text-text-secondary mb-1" htmlFor="delegate-handle">
            X handle
          </label>
          <input id="delegate-handle" value={handleInput} onChange={(e) => setHandleInput(e.target.value)} placeholder="alice" spellCheck={false} className={inputClass} />
        </div>
        <div>
          <label className="block text-[11px] text-text-secondary mb-1" htmlFor="delegate-post">
            Post link
          </label>
          <input id="delegate-post" value={postInput} onChange={(e) => setPostInput(e.target.value)} placeholder="https://x.com/alice/status/..." spellCheck={false} className={inputClass} />
        </div>
      </div>
      {(handleInput || postInput) && problem && <p className="text-[10px] text-warning">{problem}</p>}
      <div className="flex items-center justify-between gap-2">
        <p className="text-[10px] text-text-muted">
          Coordinators read the post before registering you, and a request expires after 7 days. Sending again
          replaces your request.
        </p>
        <button
          onClick={() => void send()}
          disabled={!!problem || sending || !wallet.signer}
          className="px-3 py-2 bg-accent/90 hover:bg-accent text-surface-0 rounded-lg text-[11px] font-semibold cursor-pointer disabled:opacity-50 whitespace-nowrap"
        >
          {sending ? "Signing..." : "Sign and send request"}
        </button>
      </div>
      {error && <p className="text-[10px] text-danger">{error}</p>}
      {message && <p className="text-[10px] text-success">{message}</p>}
    </section>
  );
}

/** Fails a signing when Keplr signs with another account than the entry's. */
function sameAccount(address: string) {
  return (signer: string) => {
    if (signer !== address) throw new Error("Keplr switched accounts. Reconnect and try again.");
  };
}

/**
 * The ballot of a live entry on each active proxy delegation round. A change
 * of reload reloads the rounds and their stored ballots.
 */
function BallotsSection({ wallet, entry, reload }: { wallet: UseWallet; entry: chainApi.ProxyDelegateEntry; reload: number }) {
  const [rounds, setRounds] = useState<chainApi.ChainRound[] | null>(null);
  const [error, setError] = useState("");

  useEffect(() => {
    let cancelled = false;
    chainApi
      .listRounds()
      .then((resp) => {
        if (cancelled) return;
        setRounds(chainApi.getActiveRoundsFromList(resp.rounds).filter((round) => round.proxy_delegation?.enabled));
      })
      .catch((err) => !cancelled && setError(errorText(err)));
    return () => {
      cancelled = true;
    };
  }, [reload]);

  return (
    <section className="bg-surface-1 border border-border-subtle rounded-xl overflow-hidden">
      <div className="px-5 py-3 border-b border-border-subtle">
        <h2 className="text-xs font-semibold text-text-primary">Ballots</h2>
        <p className="text-[10px] text-text-muted mt-0.5">
          Pick one option on every proposal. Each voter who delegated to you is counted with your ballot. A ballot is
          final: it can&apos;t be changed once it lands.
        </p>
      </div>
      {error && <p className="px-5 py-3 text-[10px] text-danger">{error}</p>}
      {rounds && rounds.length === 0 && <p className="px-5 py-3 text-[11px] text-text-muted">No proxy delegation round is open.</p>}
      <div className="divide-y divide-border-subtle">
        {rounds?.map((round) => (
          <RoundBallot key={round.vote_round_id} wallet={wallet} entry={entry} round={round} reload={reload} />
        ))}
      </div>
    </section>
  );
}

/** One round's stored ballot, or the form that sends it. A change of reload rereads the ballot. */
function RoundBallot({
  wallet,
  entry,
  round,
  reload,
}: {
  wallet: UseWallet;
  entry: chainApi.ProxyDelegateEntry;
  round: chainApi.ChainRound;
  reload: number;
}) {
  const roundId = roundIdHex(round);
  const proposals = round.proposals ?? [];
  const [stored, setStored] = useState<chainApi.DelegateBallotRecord | null | undefined>(undefined);
  const [choices, setChoices] = useState<Record<number, number>>({});
  const [confirming, setConfirming] = useState(false);
  const [sending, setSending] = useState(false);
  const [error, setError] = useState("");

  const loadBallot = useCallback(async () => {
    try {
      setStored(await chainApi.getDelegateBallot(roundId, entry.index));
    } catch (err) {
      setError(errorText(err));
    }
  }, [roundId, entry.index]);

  useEffect(() => {
    void loadBallot();
  }, [loadBallot, reload]);

  const complete = proposals.length > 0 && proposals.every((_, i) => choices[i] !== undefined);
  const suspended = entry.status === chainApi.DELEGATE_SUSPENDED;

  const send = async () => {
    if (!wallet.signer || !complete) return;
    setSending(true);
    setError("");
    const options = proposals.map((_, i) => choices[i]);
    let failure = "";
    try {
      const result = await cosmosTx.submitDelegateBallot(chainApi.getApiBase(), wallet.signer, roundId, options, sameAccount(entry.address));
      if (result.code !== 0 && !isBallotExists(result)) failure = result.log || `Transaction failed with code ${result.code}`;
    } catch (err) {
      failure = errorText(err);
    }
    // A confirmation timeout or code 57 can hide a ballot that landed, so the
    // stored ballot decides: the send succeeded only if it holds these
    // options (contracts-v1 §11.12).
    try {
      const ballot = await chainApi.getDelegateBallot(roundId, entry.index);
      setStored(ballot);
      const sent = ballot?.options?.length === options.length && options.every((option, i) => ballot.options?.[i] === option);
      if (ballot && !sent) {
        setError("A different ballot from you had already landed for this round, shown above. A ballot is final, so this one didn't count.");
      } else if (!ballot) {
        setError(failure || "The ballot isn't on chain yet. Refresh to check again.");
      }
    } catch (err) {
      setError(failure || errorText(err));
    } finally {
      setSending(false);
    }
  };

  return (
    <div className="px-5 py-4 space-y-3">
      <div>
        <div className="text-[11px] font-semibold text-text-primary">{round.title || round.description || roundId.slice(0, 16)}</div>
        <div className="text-[10px] text-text-muted font-mono">{roundId.slice(0, 16)}...</div>
      </div>
      {stored === undefined && !error && <Loader2 size={12} className="animate-spin text-text-muted" />}
      {proposals.map((proposal, i) => (
        <div key={proposal.id ?? i}>
          <p className="text-[11px] text-text-secondary mb-1">
            {i + 1}. {proposal.title}
          </p>
          {stored ? (
            <p className="text-[11px] text-success">{proposal.options?.[stored.options?.[i] ?? 0]?.label ?? `option ${stored.options?.[i] ?? 0}`}</p>
          ) : (
            stored === null && (
              <div className="flex flex-wrap gap-3">
                {(proposal.options ?? []).map((option, o) => (
                  <label key={o} className="inline-flex items-center gap-1.5 text-[11px] text-text-primary cursor-pointer">
                    <input
                      type="radio"
                      name={`${roundId}-${i}`}
                      checked={choices[i] === o}
                      disabled={suspended || sending}
                      onChange={() => {
                        setChoices((current) => ({ ...current, [i]: o }));
                        setConfirming(false);
                      }}
                    />
                    {option.label ?? `Option ${o}`}
                  </label>
                ))}
              </div>
            )
          )}
        </div>
      ))}
      {stored && <p className="text-[10px] text-text-muted">Your ballot landed at height {stored.height}.</p>}
      {stored === null && !suspended && (
        <div className="flex items-center justify-end gap-2">
          {confirming && <span className="text-[10px] text-warning">A ballot is final. Send it?</span>}
          <button
            onClick={() => (confirming ? void send() : setConfirming(true))}
            disabled={!complete || sending || !wallet.signer}
            className="px-3 py-2 bg-accent/90 hover:bg-accent text-surface-0 rounded-lg text-[11px] font-semibold cursor-pointer disabled:opacity-50"
          >
            {sending ? "Sending..." : confirming ? "Confirm ballot" : "Send ballot"}
          </button>
        </div>
      )}
      {error && <p className="text-[10px] text-danger">{error}</p>}
    </div>
  );
}

/** Retires an ACTIVE entry for good, after a confirmation. */
function RetireSection({
  wallet,
  entry,
  onRetired,
}: {
  wallet: UseWallet;
  entry: chainApi.ProxyDelegateEntry;
  onRetired: () => Promise<void>;
}) {
  const [confirming, setConfirming] = useState(false);
  const [sending, setSending] = useState(false);
  const [error, setError] = useState("");
  if (entry.status === chainApi.DELEGATE_SUSPENDED) return null;

  const retire = async () => {
    if (!wallet.signer) return;
    setSending(true);
    setError("");
    try {
      const result = await cosmosTx.retireDelegate(chainApi.getApiBase(), wallet.signer, sameAccount(entry.address));
      if (result.code !== 0) throw new Error(result.log || `Transaction failed with code ${result.code}`);
      await onRetired();
    } catch (err) {
      setError(errorText(err));
    } finally {
      setSending(false);
    }
  };

  return (
    <section className="bg-surface-1 border border-border-subtle rounded-xl p-5 space-y-3">
      <h2 className="text-xs font-semibold text-text-primary">Retire</h2>
      <p className="text-[11px] text-text-secondary">
        Retiring #{entry.index} is final. Ballots you already sent still count, but voters can no longer pick you. To
        come back, you register again under a new number.
      </p>
      <div className="flex items-center justify-end gap-2">
        {confirming && (
          <span className="inline-flex items-center gap-1 text-[10px] text-warning">
            <AlertCircle size={12} /> Retire #{entry.index} for good?
          </span>
        )}
        <button
          onClick={() => (confirming ? void retire() : setConfirming(true))}
          disabled={sending || !wallet.signer}
          className="px-3 py-2 rounded-lg border border-danger/40 text-danger hover:bg-danger/10 text-[11px] font-semibold cursor-pointer disabled:opacity-50"
        >
          {sending ? "Retiring..." : confirming ? "Confirm retire" : "Retire"}
        </button>
      </div>
      {error && <p className="text-[10px] text-danger">{error}</p>}
    </section>
  );
}
