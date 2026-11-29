package admin

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"cosmossdk.io/log"
	"github.com/gorilla/mux"

	"github.com/valargroup/vote-sdk/testutil/proxytest"
	"github.com/valargroup/vote-sdk/x/vote/types"
)

// delegateTestChainID is the chain of the test router's node.
const delegateTestChainID = "svote-1"

// signedDelegateRequest returns a POST /api/register-delegate body for
// chainID signed by a fresh key, as the admin page builds it, and the key's
// sv1 address.
func signedDelegateRequest(t *testing.T, chainID, handle, proofURL string) (map[string]any, string) {
	t.Helper()
	ts := time.Now().Unix()
	address, sig, pub := signRegisterWire(t, func(address string) any {
		return registerDelegatePayloadWire{ChainID: chainID, Address: address, Handle: handle, ProofURL: proofURL, Timestamp: ts}
	})
	return map[string]any{
		"chain_id": chainID, "address": address, "handle": handle, "proof_url": proofURL, "timestamp": ts,
		"signature": sig, "pub_key": pub,
	}, address
}

// delegateTestRouter serves the delegate queue routes for a node on
// delegateTestChainID and a stand-in for the node's by-address route, where
// live maps each registered address to its index.
func delegateTestRouter(t *testing.T, live map[string]uint32) (*mux.Router, *Store) {
	t.Helper()
	st, err := NewStore(filepath.Join(t.TempDir(), "d.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	a := &Admin{logger: log.NewNopLogger(), store: st}
	r := mux.NewRouter()
	r.HandleFunc("/shielded-vote/v1/delegates/by-address/{address}", func(w http.ResponseWriter, req *http.Request) {
		index, ok := live[mux.Vars(req)["address"]]
		if !ok {
			http.Error(w, `{"error":"no live delegate entry"}`, http.StatusNotFound)
			return
		}
		fmt.Fprintf(w, `{"delegate":{"index":%d,"address":%q,"handle":"alice"}}`, index, mux.Vars(req)["address"])
	})
	RegisterDelegateRoutes(r, func() *Admin { return a }, delegateTestChainID, log.NewNopLogger())
	return r, st
}

// postDelegate sends body to POST /api/register-delegate and returns the
// status and decoded answer.
func postDelegate(t *testing.T, r http.Handler, body map[string]any) (int, map[string]any) {
	t.Helper()
	b, _ := json.Marshal(body)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/register-delegate", bytes.NewReader(b)))
	var resp map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode %s: %v", w.Body.String(), err)
	}
	return w.Code, resp
}

// TestRegisterDelegatePayloadWire pins the signed text the admin page builds:
// compact JSON in this key order, without HTML escaping.
func TestRegisterDelegatePayloadWire(t *testing.T) {
	t.Parallel()
	got, err := marshalRegisterPayloadWire(registerDelegatePayloadWire{
		ChainID: "svote-1", Address: "sv1abc", Handle: "Alice", ProofURL: "https://x.com/Alice/status/1790000000000000000", Timestamp: 1790000000,
	})
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"chain_id":"svote-1","address":"sv1abc","handle":"Alice","proof_url":"https://x.com/Alice/status/1790000000000000000","timestamp":1790000000}`
	if string(got) != want {
		t.Fatalf("payload:\n got %s\nwant %s", got, want)
	}
}

// TestHandleRegisterDelegate checks the request rules, including that a
// request signed for another chain is refused, and both answers: a pending
// row replaced by a later request, and "registered" once the address has a
// live entry.
func TestHandleRegisterDelegate(t *testing.T) {
	t.Parallel()
	proxytest.SkipUnlessEnabled(t)

	t.Run("refused", func(t *testing.T) {
		t.Parallel()
		r, st := delegateTestRouter(t, nil)
		otherChain, _ := signedDelegateRequest(t, "zvote-1", "alice", "https://x.com/alice/status/1790000000000000000")
		otherHandle, _ := signedDelegateRequest(t, delegateTestChainID, "alice", "https://x.com/mallory/status/1790000000000000000")
		leadingZero, _ := signedDelegateRequest(t, delegateTestChainID, "alice", "https://x.com/alice/status/01790000000000000000")
		badSig, _ := signedDelegateRequest(t, delegateTestChainID, "alice", "https://x.com/alice/status/1790000000000000000")
		badSig["timestamp"] = badSig["timestamp"].(int64) + 1
		for name, c := range map[string]struct {
			body   map[string]any
			status int
		}{
			"another chain":          {otherChain, 400},
			"post by another handle": {otherHandle, 400},
			"post id with a zero":    {leadingZero, 400},
			"signature":              {badSig, 401},
		} {
			if status, resp := postDelegate(t, r, c.body); status != c.status {
				t.Errorf("%s: want %d, got %d: %v", name, c.status, status, resp)
			}
		}
		if rows, _ := st.ListPendingDelegates(); len(rows) != 0 {
			t.Fatalf("refused requests queued %+v", rows)
		}
	})

	t.Run("pending then replaced", func(t *testing.T) {
		t.Parallel()
		r, st := delegateTestRouter(t, nil)
		body, address := signedDelegateRequest(t, delegateTestChainID, "Alice", "https://twitter.com/ALICE/status/1790000000000000000")
		if status, resp := postDelegate(t, r, body); status != 200 || resp["status"] != "pending" {
			t.Fatalf("want pending, got %d %v", status, resp)
		}
		rows, err := st.ListPendingDelegates()
		if err != nil || len(rows) != 1 || rows[0].Address != address || rows[0].Handle != "alice" || rows[0].ProofID != "1790000000000000000" {
			t.Fatalf("pending rows %+v, %v", rows, err)
		}
		// The same address asks again for another post: its row is replaced.
		if err := st.UpsertPendingDelegate(PendingDelegate{Address: address, Handle: "alice", ProofURL: "old", ProofID: "1", RequestedAt: 1, ExpiresAt: time.Now().Unix() + 60}); err != nil {
			t.Fatal(err)
		}
		if status, _ := postDelegate(t, r, body); status != 200 {
			t.Fatalf("second request: %d", status)
		}
		if rows, _ := st.ListPendingDelegates(); len(rows) != 1 || rows[0].ProofID != "1790000000000000000" || rows[0].RequestedAt == 1 {
			t.Fatalf("row not replaced: %+v", rows)
		}
	})

	t.Run("registered", func(t *testing.T) {
		t.Parallel()
		body, address := signedDelegateRequest(t, delegateTestChainID, "alice", "https://x.com/alice/status/1790000000000000000")
		r, st := delegateTestRouter(t, map[string]uint32{address: 17})
		now := time.Now().Unix()
		if err := st.UpsertPendingDelegate(PendingDelegate{Address: address, Handle: "alice", ProofURL: "u", ProofID: "1", RequestedAt: now, ExpiresAt: now + 60}); err != nil {
			t.Fatal(err)
		}
		status, resp := postDelegate(t, r, body)
		if status != 200 || resp["status"] != "registered" || resp["delegate_index"] != float64(17) {
			t.Fatalf("want registered #17, got %d %v", status, resp)
		}
		if rows, _ := st.ListPendingDelegates(); len(rows) != 0 {
			t.Fatalf("registered address still pending: %+v", rows)
		}
	})
}

// TestDelegateQueueGate checks both queue routes against the proxy
// delegation gate: while dormant they answer 404 and a valid signed request
// queues nothing, and once open the request is queued.
func TestDelegateQueueGate(t *testing.T) {
	t.Parallel()
	r, st := delegateTestRouter(t, nil)
	body, _ := signedDelegateRequest(t, delegateTestChainID, "alice", "https://x.com/alice/status/1790000000000000000")
	want := http.StatusNotFound
	if types.ProxyDelegationEnabled {
		want = http.StatusOK
	}
	if status, resp := postDelegate(t, r, body); status != want {
		t.Fatalf("POST: want %d, got %d: %v", want, status, resp)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/pending-delegates", nil))
	if w.Code != want {
		t.Fatalf("GET: want %d, got %d: %s", want, w.Code, w.Body.String())
	}
	rows, err := st.ListPendingDelegates()
	if err != nil {
		t.Fatal(err)
	}
	if queued := len(rows) == 1; queued != types.ProxyDelegationEnabled {
		t.Fatalf("gate open %v, queued %+v", types.ProxyDelegationEnabled, rows)
	}
}

// TestHandleGetPendingDelegatesDropsRegistered lists the queue without the
// rows whose address now has a live entry.
func TestHandleGetPendingDelegatesDropsRegistered(t *testing.T) {
	t.Parallel()
	proxytest.SkipUnlessEnabled(t)
	r, st := delegateTestRouter(t, map[string]uint32{"sv1registered": 3})
	now := time.Now().Unix()
	for _, address := range []string{"sv1registered", "sv1waiting"} {
		if err := st.UpsertPendingDelegate(PendingDelegate{Address: address, Handle: "h", ProofURL: "u", ProofID: "1", RequestedAt: now, ExpiresAt: now + 60}); err != nil {
			t.Fatal(err)
		}
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/pending-delegates", nil))
	var rows []PendingDelegate
	if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil || len(rows) != 1 || rows[0].Address != "sv1waiting" {
		t.Fatalf("pending delegates %s, %v", w.Body.String(), err)
	}
	if left, _ := st.ListPendingDelegates(); len(left) != 1 {
		t.Fatalf("the registered row was not removed: %+v", left)
	}
}
