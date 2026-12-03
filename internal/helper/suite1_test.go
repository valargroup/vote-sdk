package helper

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"cosmossdk.io/log"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/require"

	"github.com/valargroup/vote-sdk/ffi/zkp"
	"github.com/valargroup/vote-sdk/x/vote/types"
)

// testRoundKey stands in for a round's 67-byte ea_pk where no check opens it.
var testRoundKey = bytes.Repeat([]byte{0x02}, 67)

// suite1TestRouter registers the submit route with suite 1 hooks for a round
// of the given suite and ea_pk, a tree whose leaf 0 is leaf, and vcHash.
func suite1TestRouter(t *testing.T, suite uint32, roundKey []byte, deps Suite1Deps, leaf [32]byte, vcHash VCHashFunc) (*mux.Router, *ShareStore) {
	t.Helper()
	store := newTestStore(t)
	tree := &vcMockTree{leaves: map[uint64][]byte{0: leaf[:]}}
	deps.RoundKey = func(string) (uint32, []byte, error) { return suite, roundKey, nil }
	router := mux.NewRouter()
	RegisterRoutesWithValidationGetters(
		router,
		func() *ShareStore { return store },
		func() string { return "" },
		func() bool { return false },
		func() bool { return true },
		func() bool { return true },
		func() TreeReader { return tree },
		func() VCHashFunc { return vcHash },
		nil,
		func() RoundStatusChecker { return func(string) (bool, error) { return true, nil } },
		func() SharePayloadValidator {
			return func([32]byte, [16][32]byte, [32]byte, [32]byte, [32]byte, uint32) (bool, error) { return true, nil }
		},
		func() ShareChoiceValidator { return func(string, uint32, uint32) error { return nil } },
		func() *Suite1Deps { return &deps },
		log.NewNopLogger(),
	)
	return router, store
}

// suite1Payload is testPayload in wire v2: p521_share in place of enc_share.
func suite1Payload(shareIndex uint32) SharePayload {
	p := testPayload(apiTestRoundID, 0)
	p.EncShare = EncryptedShareWire{}
	p.P521Share = &P521ShareWire{
		ShareIndex:  shareIndex,
		Commitment:  base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x07}, 32)),
		Ciphertext:  base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x03}, types.P521CiphertextSize)),
		BridgeProof: base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x09}, types.BridgeProofSize)),
	}
	return p
}

func postShare(t *testing.T, router *mux.Router, payload any) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(payload)
	require.NoError(t, err)
	req := httptest.NewRequest("POST", "/shielded-vote/v1/shares", bytes.NewReader(body))
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w
}

// passingSuite1Deps accepts every suite 1 check and records the bridge inputs.
func passingSuite1Deps(bridgeInputs *zkp.Suite1RevealInputs, bridgeErr error) Suite1Deps {
	return Suite1Deps{
		PayloadValidator: func([32]byte, [16][32]byte, [32]byte, [32]byte, []byte, uint32) (bool, error) { return true, nil },
		ShareNullifier: func(vc [32]byte, index uint32, blind [32]byte) ([32]byte, error) {
			return [32]byte{0xAA, byte(index)}, nil
		},
		VerifyBridge: func(_ []byte, inputs zkp.Suite1RevealInputs) error {
			*bridgeInputs = inputs
			return bridgeErr
		},
	}
}

// TestSubmitShareSuite1Intake checks wire v2 intake: the shape must match the
// round's suite, the bridge is verified with the recomputed share nullifier
// and the round's ea_pk before the share is queued, and a rejected bridge or
// inconsistent payload returns 400. The queued row keeps the suite 1 share.
func TestSubmitShareSuite1Intake(t *testing.T) {
	leaf := [32]byte{0xAB}
	vcHash := func([32]byte, [32]byte, uint32, uint32) ([32]byte, error) { return leaf, nil }

	var seen zkp.Suite1RevealInputs
	router, store := suite1TestRouter(t, types.CryptoSuiteP521, testRoundKey, passingSuite1Deps(&seen, nil), leaf, vcHash)
	w := postShare(t, router, suite1Payload(5))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, []byte{0xAA, 5}, seen.ShareNullifier[:2], "bridge sees the recomputed share nullifier")
	require.Equal(t, testRoundKey, seen.RoundKey)

	queued, ok := store.loadShare(apiTestRoundID, 5, 1, 0)
	require.True(t, ok)
	require.Equal(t, suite1Payload(5).P521Share, queued.Payload.P521Share)
	require.Equal(t, uint32(5), queued.Payload.EncShare.ShareIndex)

	// A suite 0 share for a suite 1 round, and the reverse, are rejected.
	w = postShare(t, router, testPayload(apiTestRoundID, 1))
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), "crypto suite")
	suite0Router, _ := suite1TestRouter(t, types.CryptoSuitePallas, testRoundKey, passingSuite1Deps(&seen, nil), leaf, vcHash)
	w = postShare(t, suite0Router, suite1Payload(1))
	require.Equal(t, http.StatusBadRequest, w.Code)

	// A payload carrying both shapes is rejected.
	both := suite1Payload(2)
	both.EncShare = testPayload(apiTestRoundID, 2).EncShare
	w = postShare(t, router, both)
	require.Equal(t, http.StatusBadRequest, w.Code)

	rejecting, _ := suite1TestRouter(t, types.CryptoSuiteP521, testRoundKey, passingSuite1Deps(&seen, errors.New("challenge mismatch")), leaf, vcHash)
	w = postShare(t, rejecting, suite1Payload(3))
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), "invalid bridge proof")

	inconsistent := passingSuite1Deps(&seen, nil)
	inconsistent.PayloadValidator = func([32]byte, [16][32]byte, [32]byte, [32]byte, []byte, uint32) (bool, error) { return false, nil }
	badPayload, _ := suite1TestRouter(t, types.CryptoSuiteP521, testRoundKey, inconsistent, leaf, vcHash)
	w = postShare(t, badPayload, suite1Payload(4))
	require.Equal(t, http.StatusBadRequest, w.Code)
}

// TestSubmitShareSuite1BadCommitment checks that a p521_share commitment
// that is not a strict, non-identity Pallas point gets 400 at wire
// validation instead of reaching the payload validator, whose decode
// failure would be a 500.
func TestSubmitShareSuite1BadCommitment(t *testing.T) {
	leaf := [32]byte{0xAB}
	vcHash := func([32]byte, [32]byte, uint32, uint32) ([32]byte, error) { return leaf, nil }
	var seen zkp.Suite1RevealInputs
	deps := passingSuite1Deps(&seen, nil)
	deps.PayloadValidator = func([32]byte, [16][32]byte, [32]byte, [32]byte, []byte, uint32) (bool, error) {
		return false, errors.New("commitment is not a valid Pallas point")
	}
	router, _ := suite1TestRouter(t, types.CryptoSuiteP521, testRoundKey, deps, leaf, vcHash)

	for name, commitment := range map[string][]byte{
		"identity":      make([]byte, 32),
		"non-canonical": bytes.Repeat([]byte{0xFF}, 32),
	} {
		payload := suite1Payload(1)
		payload.P521Share.Commitment = base64.StdEncoding.EncodeToString(commitment)
		w := postShare(t, router, payload)
		require.Equal(t, http.StatusBadRequest, w.Code, name)
		require.Contains(t, w.Body.String(), "p521_share.commitment", name)
	}
}

// TestSubmitShareSuite1BridgeUnavailable checks that a helper missing its
// bridge verifier answers 503, like every other unavailable intake check.
func TestSubmitShareSuite1BridgeUnavailable(t *testing.T) {
	leaf := [32]byte{0xAB}
	vcHash := func([32]byte, [32]byte, uint32, uint32) ([32]byte, error) { return leaf, nil }
	var seen zkp.Suite1RevealInputs
	deps := passingSuite1Deps(&seen, nil)
	deps.VerifyBridge = nil
	router, _ := suite1TestRouter(t, types.CryptoSuiteP521, testRoundKey, deps, leaf, vcHash)

	w := postShare(t, router, suite1Payload(1))
	require.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
}

// TestSuite1ShareExportImport checks that the rescue export carries a suite
// 1 share and import restores it.
func TestSuite1ShareExportImport(t *testing.T) {
	store := newTestStore(t)
	payload := suite1Payload(7)
	payload.EncShare.ShareIndex = 7
	enqueueInserted(t, store, payload)

	export, err := store.ExportQueue(apiTestRoundID, time.Now())
	require.NoError(t, err)
	require.Len(t, export.Rows, 1)
	require.Equal(t, payload.P521Share, export.Rows[0].P521Share)

	fresh := newTestStore(t)
	result, err := fresh.ImportQueue(export, QueueImportOptions{})
	require.NoError(t, err)
	require.Equal(t, 1, result.Inserted)
	restored, ok := fresh.loadShare(apiTestRoundID, 7, 1, 0)
	require.True(t, ok)
	require.Equal(t, payload.P521Share, restored.Payload.P521Share)
}

// suite1MockProver records the ZKP3' inputs it was asked to prove.
type suite1MockProver struct {
	commitment [32]byte
	ciphertext [types.P521CiphertextSize]byte
	shareIndex uint32
}

func (m *suite1MockProver) GenerateShareRevealProofSuite1(
	_ []byte, _ [16][32]byte, _ [32]byte, commitment [32]byte, ciphertext [types.P521CiphertextSize]byte,
	shareIndex uint32, _, _ uint32, _ [32]byte,
) ([]byte, [32]byte, [32]byte, error) {
	m.commitment, m.ciphertext, m.shareIndex = commitment, ciphertext, shareIndex
	return []byte{0xAA}, [32]byte{0xBB}, [32]byte{}, nil
}

// TestProcessorSuite1Reveal checks that a queued suite 1 share is proved with
// ZKP3' and revealed with p521_ciphertext, share_commitment and bridge_proof
// and no enc_share.
func TestProcessorSuite1Reveal(t *testing.T) {
	store := newTestStore(t)
	var body map[string]any
	chain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnprocessableEntity)
		w.Write([]byte(`{"tx_hash":"","code":2,"log":"nullifier already spent"}`))
	}))
	defer chain.Close()

	prover := &suite1MockProver{}
	proc := NewProcessor(store, newMockTreeReader(), &mockProver{}, NewChainSubmitter(chain.URL), log.NewNopLogger(), 1, nil)
	proc.suite1Prover = prover
	roundID := hex.EncodeToString(make([]byte, 32))
	payload := suite1Payload(9)
	payload.VoteRoundID = roundID
	payload.EncShare.ShareIndex = 9
	enqueueInserted(t, store, payload)
	proc.processBatch(context.Background())

	require.Equal(t, uint32(9), prover.shareIndex)
	require.Equal(t, bytes.Repeat([]byte{0x07}, 32), prover.commitment[:])
	require.Equal(t, payload.P521Share.Ciphertext, body["p521_ciphertext"])
	require.Equal(t, payload.P521Share.Commitment, body["share_commitment"])
	require.Equal(t, payload.P521Share.BridgeProof, body["bridge_proof"])
	require.NotContains(t, body, "enc_share")
	require.Equal(t, 1, store.Status()[roundID].Submitted)
}
