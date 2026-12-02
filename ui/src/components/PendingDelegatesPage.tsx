import { useCallback, useEffect, useState } from "react";
import { AlertCircle, ExternalLink, Inbox, Loader2, RefreshCw } from "lucide-react";
import * as chainApi from "../api/chain";
import * as cosmosTx from "../api/cosmosTx";
import { useProxyDelegationSupported } from "../hooks/useProxyDelegationSupported";
import type { UseWallet } from "../hooks/useWallet";
import { delegateMarker } from "../utils/delegate";
import { CopyButton } from "./CopyButton";

/** Formats unix seconds for people. */
function formatUnix(ts: number): string {
  return ts ? new Date(ts * 1000).toLocaleString() : "—";
}

/**
 * The coordinators' pending delegate queue: each request links to its X
 * post and shows the marker the post must equal. "Propose registration"
 * proposes MsgRegisterDelegate, which other coordinators approve on the
 * Approvals page.
 */
export function PendingDelegatesPage({ wallet }: { wallet: UseWallet }) {
  const supported = useProxyDelegationSupported();
  const [rows, setRows] = useState<chainApi.PendingDelegate[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [proposing, setProposing] = useState<string | null>(null);
  const [proposed, setProposed] = useState<Record<string, boolean>>({});
  const [result, setResult] = useState<{ ok: boolean; msg: string } | null>(null);

  const load = useCallback(async (silent: boolean) => {
    if (!silent) setLoading(true);
    setError("");
    try {
      setRows(await chainApi.getPendingDelegates());
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      if (!silent) setLoading(false);
    }
  }, []);

  useEffect(() => {
    if (!supported) return;
    void load(false);
    const id = setInterval(() => void load(true), 10_000);
    return () => clearInterval(id);
  }, [load, supported]);

  const propose = async (row: chainApi.PendingDelegate) => {
    if (!wallet.signer) return;
    setProposing(row.address);
    setResult(null);
    try {
      const res = await cosmosTx.proposeRegisterDelegate(chainApi.getApiBase(), wallet.signer, {
        address: row.address,
        handle: row.handle,
        proofId: row.proof_id,
      });
      if (res.code !== 0) throw new Error(res.log || `Transaction failed with code ${res.code}`);
      setProposed((current) => ({ ...current, [row.address]: true }));
      setResult({
        ok: true,
        msg: `Registration of @${row.handle} proposed (tx ${res.tx_hash.slice(0, 12)}...). It counts as your approval and executes once enough coordinators approve it on the Approvals page.`,
      });
    } catch (err) {
      setResult({ ok: false, msg: err instanceof Error ? err.message : String(err) });
    } finally {
      setProposing(null);
    }
  };

  return (
    <div className="flex-1 overflow-y-auto">
      <div className="max-w-5xl mx-auto px-6 py-12">
        <div className="flex items-center justify-between mb-6">
          <div className="flex items-center gap-3">
            <div className="w-10 h-10 rounded-xl bg-accent/15 flex items-center justify-center">
              <Inbox size={22} className="text-accent" />
            </div>
            <div>
              <h1 className="text-lg font-bold text-text-primary">Delegate queue</h1>
              <p className="text-[11px] text-text-muted">
                Accounts asking to become proxy delegates. Open each post and check that @handle posted it and that its
                whole text is the marker shown, then propose the registration. Nobody else checks the post.
              </p>
            </div>
          </div>
          <button
            type="button"
            onClick={() => void load(false)}
            disabled={!supported}
            className="p-2 hover:bg-surface-3 rounded-lg text-text-muted hover:text-text-secondary cursor-pointer disabled:opacity-40"
            title="Refresh"
          >
            <RefreshCw size={14} className={supported !== false && loading ? "animate-spin" : ""} />
          </button>
        </div>

        {!wallet.address && (
          <div className="flex items-center gap-2 bg-warning/10 border border-warning/30 rounded-lg p-3 mb-4">
            <AlertCircle size={14} className="text-warning shrink-0" />
            <p className="text-[11px] text-text-secondary">Connect a vote-manager wallet to propose registrations.</p>
          </div>
        )}
        {error && (
          <div className="flex items-center gap-2 bg-danger/10 border border-danger/30 rounded-lg p-3 mb-4">
            <AlertCircle size={14} className="text-danger shrink-0" />
            <p className="text-[11px] text-danger">{error}</p>
          </div>
        )}

        {supported === false && (
          <p className="text-xs text-text-muted text-center py-12">
            This chain hasn&apos;t enabled proxy delegation, so it has no delegate queue.
          </p>
        )}
        {supported !== false && loading && rows.length === 0 && (
          <div className="flex items-center justify-center py-16">
            <Loader2 size={22} className="text-text-muted animate-spin" />
          </div>
        )}
        {!loading && rows.length === 0 && !error && (
          <p className="text-xs text-text-muted text-center py-12">No pending delegate requests.</p>
        )}

        {rows.length > 0 && (
          <div className="overflow-hidden rounded-xl border border-border-subtle text-[11px] divide-y divide-border-subtle">
            {rows.map((row) => {
              const marker = delegateMarker(row.address);
              return (
                <div key={row.address} className="bg-surface-0 px-4 py-3 space-y-2">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex items-center gap-3 min-w-0">
                      <span className="font-semibold text-text-primary">@{row.handle}</span>
                      <a
                        href={row.proof_url}
                        target="_blank"
                        rel="noreferrer"
                        className="inline-flex items-center gap-1 text-accent hover:underline break-all"
                      >
                        {row.proof_url}
                        <ExternalLink size={10} />
                      </a>
                    </div>
                    {proposed[row.address] ? (
                      <span className="rounded-md bg-success/15 px-2 py-1 text-[10px] font-semibold text-success">Proposed</span>
                    ) : (
                      <button
                        type="button"
                        disabled={!wallet.signer || proposing === row.address}
                        onClick={() => void propose(row)}
                        className="rounded-md bg-accent/90 px-3 py-1 text-[10px] font-semibold text-surface-0 hover:bg-accent disabled:opacity-40 cursor-pointer"
                      >
                        {proposing === row.address ? "Proposing..." : "Propose registration"}
                      </button>
                    )}
                  </div>
                  <div className="flex items-center gap-2">
                    <span className="text-[10px] uppercase tracking-wider text-text-muted shrink-0">Post must read</span>
                    <code className="flex-1 min-w-0 font-mono text-text-secondary break-all">{marker}</code>
                    <CopyButton value={marker} label="Copy" />
                  </div>
                  <p className="text-[10px] text-text-muted">
                    Requested {formatUnix(row.requested_at)} · expires {formatUnix(row.expires_at)}
                  </p>
                </div>
              );
            })}
          </div>
        )}

        {result && <p className={`mt-4 text-[11px] ${result.ok ? "text-success" : "text-danger"}`}>{result.msg}</p>}
      </div>
    </div>
  );
}
