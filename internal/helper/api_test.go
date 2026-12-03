package helper

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"cosmossdk.io/log"

	"github.com/valargroup/vote-sdk/x/vote/types"
)

const apiTestRoundID = "0100000000000000000000000000000000000000000000000000000000000000"

func newTestRouter(t *testing.T) (*mux.Router, *ShareStore) {
	t.Helper()
	store := newTestStore(t)
	router := mux.NewRouter()
	RegisterRoutes(router, store, log.NewNopLogger())
	return router, store
}

func newQueueStatusRouter(t *testing.T, token string) (*mux.Router, *ShareStore) {
	t.Helper()
	store := newTestStore(t)
	router := mux.NewRouter()
	RegisterRoutesWithGetters(
		router,
		func() *ShareStore { return store },
		func() string { return token },
		func() bool { return true },
		func() bool { return true },
		nil,
		nil,
		nil,
		log.NewNopLogger(),
	)
	return router, store
}

func newQueueSummaryRouter(t *testing.T, store *ShareStore, token string, expose bool) *mux.Router {
	t.Helper()
	router := mux.NewRouter()
	RegisterRoutesWithQueueSummaryGetters(
		router,
		func() *ShareStore { return store },
		func() string { return token },
		func() bool { return false },
		func() bool { return expose },
		func() bool { return true },
		nil,
		nil,
		nil,
		log.NewNopLogger(),
	)
	return router
}

func newValidatedSubmitRouter(t *testing.T, validator SharePayloadValidator, roundStatus RoundStatusChecker, choiceValidators ...ShareChoiceValidator) (*mux.Router, *ShareStore) {
	t.Helper()
	store := newTestStore(t)
	router := mux.NewRouter()
	choiceValidator := ShareChoiceValidator(func(string, uint32, uint32) error { return nil })
	if len(choiceValidators) > 0 {
		choiceValidator = choiceValidators[0]
	}
	RegisterRoutesWithValidationGetters(
		router,
		func() *ShareStore { return store },
		func() string { return "" },
		func() bool { return false },
		func() bool { return true },
		func() bool { return true },
		nil,
		nil,
		nil,
		func() RoundStatusChecker { return roundStatus },
		func() SharePayloadValidator { return validator },
		func() ShareChoiceValidator { return choiceValidator },
		nil,
		log.NewNopLogger(),
	)
	return router, store
}

func enqueueInserted(t *testing.T, s *ShareStore, p SharePayload) {
	t.Helper()
	result, err := s.Enqueue(p)
	require.NoError(t, err)
	require.Equal(t, EnqueueInserted, result)
}

func validPayloadJSON() string {
	p := testPayload(apiTestRoundID, 0)
	b, _ := json.Marshal(p)
	return string(b)
}

func TestSubmitShare_Success(t *testing.T) {
	router, store := newTestRouter(t)

	payload := testPayload(apiTestRoundID, types.MaxShareIndex)
	body, err := json.Marshal(payload)
	require.NoError(t, err)
	req := httptest.NewRequest("POST", "/shielded-vote/v1/shares", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)
	assert.Equal(t, http.StatusOK, w.Code)

	var resp submitResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "queued", resp.Status)

	// Verify share was actually enqueued.
	status := store.Status()
	assert.Equal(t, 1, status[apiTestRoundID].Total)
}

func TestSubmitShare_ConsistencyValidation(t *testing.T) {
	t.Run("valid payload reaches queue", func(t *testing.T) {
		validatorCalls := 0
		validator := func([32]byte, [16][32]byte, [32]byte, [32]byte, [32]byte, uint32) (bool, error) {
			validatorCalls++
			return true, nil
		}
		router, store := newValidatedSubmitRouter(t, validator, func(string) (bool, error) { return true, nil })

		req := httptest.NewRequest(http.MethodPost, "/shielded-vote/v1/shares", strings.NewReader(validPayloadJSON()))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, 1, validatorCalls)
		assert.Equal(t, 1, store.Status()[apiTestRoundID].Total)
	})

	t.Run("inconsistent payload is caller error", func(t *testing.T) {
		validator := func([32]byte, [16][32]byte, [32]byte, [32]byte, [32]byte, uint32) (bool, error) {
			return false, nil
		}
		router, store := newValidatedSubmitRouter(t, validator, func(string) (bool, error) { return true, nil })

		req := httptest.NewRequest(http.MethodPost, "/shielded-vote/v1/shares", strings.NewReader(validPayloadJSON()))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), ErrInvalidSharePayload.Error())
		assert.Empty(t, store.Status())
	})

	t.Run("inactive round is caller state", func(t *testing.T) {
		validator := func([32]byte, [16][32]byte, [32]byte, [32]byte, [32]byte, uint32) (bool, error) {
			return true, nil
		}
		router, store := newValidatedSubmitRouter(t, validator, func(string) (bool, error) { return false, nil })

		req := httptest.NewRequest(http.MethodPost, "/shielded-vote/v1/shares", strings.NewReader(validPayloadJSON()))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusConflict, w.Code)
		assert.Contains(t, w.Body.String(), "not active")
		assert.Empty(t, store.Status())
	})

}

func TestSubmitShare_RoundChoiceValidation(t *testing.T) {
	payloadValidator := SharePayloadValidator(func([32]byte, [16][32]byte, [32]byte, [32]byte, [32]byte, uint32) (bool, error) {
		return true, nil
	})

	t.Run("proposal-specific option is rejected before queueing", func(t *testing.T) {
		choiceValidator := ShareChoiceValidator(func(roundID string, proposalID, voteDecision uint32) error {
			assert.Equal(t, apiTestRoundID, roundID)
			assert.Equal(t, uint32(1), proposalID)
			assert.Equal(t, uint32(2), voteDecision)
			return fmt.Errorf("%w: vote_decision 2 is not an option", ErrInvalidRoundChoice)
		})
		router, store := newValidatedSubmitRouter(t, payloadValidator, func(string) (bool, error) { return true, nil }, choiceValidator)
		payload := testPayload(apiTestRoundID, 0)
		payload.VoteDecision = 2
		body, err := json.Marshal(payload)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/shielded-vote/v1/shares", strings.NewReader(string(body)))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), ErrInvalidRoundChoice.Error())
		assert.Empty(t, store.Status())
	})

	t.Run("round read failure remains a helper error", func(t *testing.T) {
		choiceValidator := ShareChoiceValidator(func(string, uint32, uint32) error { return assert.AnError })
		router, store := newValidatedSubmitRouter(t, payloadValidator, func(string) (bool, error) { return true, nil }, choiceValidator)

		req := httptest.NewRequest(http.MethodPost, "/shielded-vote/v1/shares", strings.NewReader(validPayloadJSON()))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.Empty(t, store.Status())
	})
}

func TestSubmitShare_ConfiguredValidatorsFailClosed(t *testing.T) {
	validPayloadValidator := SharePayloadValidator(func([32]byte, [16][32]byte, [32]byte, [32]byte, [32]byte, uint32) (bool, error) {
		return true, nil
	})
	activeRound := RoundStatusChecker(func(string) (bool, error) { return true, nil })

	t.Run("payload validator", func(t *testing.T) {
		router, store := newValidatedSubmitRouter(t, nil, activeRound)
		assertSubmitUnavailable(t, router, store)
	})

	t.Run("round status checker", func(t *testing.T) {
		router, store := newValidatedSubmitRouter(t, validPayloadValidator, nil)
		assertSubmitUnavailable(t, router, store)
	})

	t.Run("choice validator", func(t *testing.T) {
		router, store := newValidatedSubmitRouter(t, validPayloadValidator, activeRound, nil)
		assertSubmitUnavailable(t, router, store)
	})

	t.Run("commitment tree", func(t *testing.T) {
		store := newTestStore(t)
		router := mux.NewRouter()
		RegisterRoutesWithGetters(
			router,
			func() *ShareStore { return store },
			func() string { return "" },
			func() bool { return false },
			func() bool { return true },
			func() TreeReader { return nil },
			func() VCHashFunc {
				return func([32]byte, [32]byte, uint32, uint32) ([32]byte, error) { return [32]byte{}, nil }
			},
			nil,
			log.NewNopLogger(),
		)
		assertSubmitUnavailable(t, router, store)
	})
}

func assertSubmitUnavailable(t *testing.T, router *mux.Router, store *ShareStore) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/shielded-vote/v1/shares", strings.NewReader(validPayloadJSON()))
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	assert.Empty(t, store.Status())
}

func TestShareStatus_PendingThenConfirmed(t *testing.T) {
	store := newTestStore(t)
	roundID := apiTestRoundID
	enqueueInserted(t, store, testPayload(roundID, 0))

	var nf [32]byte
	nf[0] = 0xAB
	nfHex := hex.EncodeToString(nf[:])

	var checkerCalls int
	checker := ShareNullifierChecker(func(roundIDHex string, shareNullifier []byte) (bool, error) {
		checkerCalls++
		assert.Equal(t, roundID, roundIDHex)
		assert.Equal(t, nf[:], shareNullifier)
		return checkerCalls >= 2, nil
	})

	router := mux.NewRouter()
	RegisterRoutesWithGetters(
		router,
		func() *ShareStore { return store },
		func() string { return "" },
		func() bool { return false },
		func() bool { return true },
		nil,
		nil,
		func() ShareNullifierChecker { return checker },
		log.NewNopLogger(),
	)

	path := "/shielded-vote/v1/share-status/" + roundID + "/" + nfHex
	req1 := httptest.NewRequest("GET", path, nil)
	w1 := httptest.NewRecorder()
	router.ServeHTTP(w1, req1)
	assert.Equal(t, http.StatusOK, w1.Code)
	var body1 shareSubmissionStatusResponse
	require.NoError(t, json.Unmarshal(w1.Body.Bytes(), &body1))
	assert.Equal(t, "pending", body1.Status)

	req2 := httptest.NewRequest("GET", path, nil)
	w2 := httptest.NewRecorder()
	router.ServeHTTP(w2, req2)
	assert.Equal(t, http.StatusOK, w2.Code)
	var body2 shareSubmissionStatusResponse
	require.NoError(t, json.Unmarshal(w2.Body.Bytes(), &body2))
	assert.Equal(t, "confirmed", body2.Status)
}

func TestSubmitShare_InvalidJSON(t *testing.T) {
	router, _ := newTestRouter(t)

	req := httptest.NewRequest("POST", "/shielded-vote/v1/shares", strings.NewReader("not json"))
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestSubmitShare_RejectsMultipleJSONObjects(t *testing.T) {
	router, _ := newTestRouter(t)
	body := validPayloadJSON() + validPayloadJSON()
	req := httptest.NewRequest(http.MethodPost, "/shielded-vote/v1/shares", strings.NewReader(body))
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "expected one object")
}

func TestSubmitShare_ValidationErrors(t *testing.T) {
	tests := []struct {
		name    string
		modify  func(*SharePayload)
		errPart string
	}{
		{
			name:    "bad shares_hash base64",
			modify:  func(p *SharePayload) { p.SharesHash = "not-valid-base64!!!" },
			errPart: "shares_hash",
		},
		{
			name: "noncanonical shares_hash",
			modify: func(p *SharePayload) {
				invalid := make([]byte, 32)
				for i := range invalid {
					invalid[i] = 0xff
				}
				p.SharesHash = base64.StdEncoding.EncodeToString(invalid)
			},
			errPart: "non-canonical",
		},
		{
			name:    "identity ciphertext point",
			modify:  func(p *SharePayload) { p.EncShare.C1 = base64.StdEncoding.EncodeToString(make([]byte, 32)) },
			errPart: "identity",
		},
		{
			name:    "share_index out of range",
			modify:  func(p *SharePayload) { p.EncShare.ShareIndex = types.MaxShareIndex + 1 },
			errPart: "share_index",
		},
		{
			name:    "vote_decision out of range",
			modify:  func(p *SharePayload) { p.VoteDecision = 8 },
			errPart: "vote_decision",
		},
		{
			name:    "bad round_id hex",
			modify:  func(p *SharePayload) { p.VoteRoundID = "ZZ" },
			errPart: "vote_round_id",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			router, _ := newTestRouter(t)

			p := testPayload(apiTestRoundID, 0)
			tc.modify(&p)
			body, _ := json.Marshal(p)

			req := httptest.NewRequest("POST", "/shielded-vote/v1/shares", strings.NewReader(string(body)))
			w := httptest.NewRecorder()

			router.ServeHTTP(w, req)
			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Contains(t, w.Body.String(), tc.errPart)
		})
	}
}

func TestStatus_Empty(t *testing.T) {
	router, _ := newTestRouter(t)

	req := httptest.NewRequest("GET", "/shielded-vote/v1/status", nil)
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)
	assert.Equal(t, http.StatusOK, w.Code)

	var resp statusResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "ok", resp.Status)
}

func TestStatus_WithShares(t *testing.T) {
	router, store := newTestRouter(t)

	roundID := apiTestRoundID
	enqueueInserted(t, store, testPayload(roundID, 0))
	enqueueInserted(t, store, testPayload(roundID, 1))

	req := httptest.NewRequest("GET", "/shielded-vote/v1/status", nil)
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)
	assert.Equal(t, http.StatusOK, w.Code)

	var resp statusResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "ok", resp.Status)

	// Queue counts are intentionally omitted from the response to prevent
	// timing correlation by observers polling the status endpoint.
}

func TestQueueStatus_DisabledByDefault(t *testing.T) {
	router, _ := newTestRouter(t)

	req := httptest.NewRequest("GET", "/shielded-vote/v1/queue-status", nil)
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestQueueStatus_RequiresTokenWhenEnabled(t *testing.T) {
	router, store := newQueueStatusRouter(t, "secret-token")
	roundID := apiTestRoundID
	enqueueInserted(t, store, testPayload(roundID, 0))

	t.Run("missing token rejected", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/shielded-vote/v1/queue-status", nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		assert.Equal(t, http.StatusUnauthorized, w.Code)
	})

	t.Run("wrong token rejected", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/shielded-vote/v1/queue-status", nil)
		req.Header.Set("X-Helper-Token", "wrong")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		assert.Equal(t, http.StatusUnauthorized, w.Code)
	})

	t.Run("valid token returns status", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/shielded-vote/v1/queue-status", nil)
		req.Header.Set("X-Helper-Token", "secret-token")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		assert.Equal(t, http.StatusOK, w.Code)

		var resp map[string]QueueStatus
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, 1, resp[roundID].Total)
		assert.Equal(t, 1, resp[roundID].Pending)
		assert.Equal(t, 1, resp[roundID].Ready)
		assert.Equal(t, 0, resp[roundID].NotYetDue)
		assert.Equal(t, 0, resp[roundID].Processing)
	})
}

func TestQueueSummary_PublicNoToken(t *testing.T) {
	roundID := apiTestRoundID
	start := uint64(time.Now().Add(-10 * time.Minute).Unix())
	end := start + 10*60
	fetcher := func(roundID string) (RoundInfo, error) {
		return RoundInfo{CreatedAtTime: start, VoteEndTime: end}, nil
	}
	store, err := NewShareStore(":memory:", fetcher)
	require.NoError(t, err)
	defer store.Close()

	p := testPayload(roundID, 0)
	p.SubmitAt = start + 60
	enqueueInserted(t, store, p)

	router := newQueueSummaryRouter(t, store, "secret-token", true)
	req := httptest.NewRequest("GET", "/shielded-vote/v1/queue-summary/"+roundID, nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	var resp QueueSummary
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, roundID, resp.RoundID)
	assert.Equal(t, uint64(60), resp.BucketSeconds)
	assert.Equal(t, 1, resp.Ready)
	assert.Equal(t, 0, resp.NotYetDue)
	assert.Equal(t, 0, resp.Processing)
	assert.Equal(t, 1, resp.Buckets[1].OverduePending)
}

func TestQueueSummary_Disabled(t *testing.T) {
	store := newTestStore(t)
	router := newQueueSummaryRouter(t, store, "", false)
	roundID := apiTestRoundID

	req := httptest.NewRequest("GET", "/shielded-vote/v1/queue-summary/"+roundID, nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestQueueSummary_InvalidAndUnknownRound(t *testing.T) {
	fetcher := func(roundID string) (RoundInfo, error) {
		return RoundInfo{}, fmt.Errorf("%w: %s", ErrUnknownRound, roundID)
	}
	store, err := NewShareStore(":memory:", fetcher)
	require.NoError(t, err)
	defer store.Close()
	router := newQueueSummaryRouter(t, store, "", true)

	t.Run("invalid round id", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/shielded-vote/v1/queue-summary/not-hex", nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("unknown round", func(t *testing.T) {
		roundID := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		req := httptest.NewRequest("GET", "/shielded-vote/v1/queue-summary/"+roundID, nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		assert.Equal(t, http.StatusNotFound, w.Code)
	})
}

func TestRoutes_HelperUnavailable(t *testing.T) {
	router := mux.NewRouter()
	RegisterRoutesWithStoreGetter(router, func() *ShareStore { return nil }, log.NewNopLogger())

	t.Run("shares returns 503", func(t *testing.T) {
		req := httptest.NewRequest("POST", "/shielded-vote/v1/shares", strings.NewReader(validPayloadJSON()))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	})

	t.Run("status returns 503", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/shielded-vote/v1/status", nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	})
}

func TestRoutes_IngressDisabledReturnsServiceUnavailable(t *testing.T) {
	store := newTestStore(t)
	router := mux.NewRouter()
	RegisterRoutesWithGetters(
		router,
		func() *ShareStore { return store },
		func() string { return "" },
		func() bool { return true },
		func() bool { return false },
		nil,
		nil,
		nil,
		log.NewNopLogger(),
	)

	t.Run("shares returns 503", func(t *testing.T) {
		req := httptest.NewRequest("POST", "/shielded-vote/v1/shares", strings.NewReader(validPayloadJSON()))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	})

	t.Run("status returns 503", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/shielded-vote/v1/status", nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	})
}

func TestRoutes_BecomeReadyAfterStoreSet(t *testing.T) {
	router := mux.NewRouter()
	var store *ShareStore
	RegisterRoutesWithStoreGetter(router, func() *ShareStore { return store }, log.NewNopLogger())

	req1 := httptest.NewRequest("GET", "/shielded-vote/v1/status", nil)
	w1 := httptest.NewRecorder()
	router.ServeHTTP(w1, req1)
	assert.Equal(t, http.StatusServiceUnavailable, w1.Code)

	store = newTestStore(t)
	req2 := httptest.NewRequest("GET", "/shielded-vote/v1/status", nil)
	w2 := httptest.NewRecorder()
	router.ServeHTTP(w2, req2)
	assert.Equal(t, http.StatusOK, w2.Code)
}

func TestSubmitShare_DuplicateIsIdempotent(t *testing.T) {
	router, _ := newTestRouter(t)
	body := validPayloadJSON()

	req1 := httptest.NewRequest("POST", "/shielded-vote/v1/shares", strings.NewReader(body))
	w1 := httptest.NewRecorder()
	router.ServeHTTP(w1, req1)
	require.Equal(t, http.StatusOK, w1.Code)

	req2 := httptest.NewRequest("POST", "/shielded-vote/v1/shares", strings.NewReader(body))
	w2 := httptest.NewRecorder()
	router.ServeHTTP(w2, req2)
	require.Equal(t, http.StatusOK, w2.Code)

	var resp submitResponse
	require.NoError(t, json.Unmarshal(w2.Body.Bytes(), &resp))
	assert.Equal(t, "duplicate", resp.Status)
}

func TestSubmitShare_RetryRepairsTerminalizedCorruptRow(t *testing.T) {
	router, store := newTestRouter(t)
	body := validPayloadJSON()

	first := httptest.NewRecorder()
	router.ServeHTTP(first, httptest.NewRequest(http.MethodPost, "/shielded-vote/v1/shares", strings.NewReader(body)))
	require.Equal(t, http.StatusOK, first.Code)
	_, err := store.db.Exec("UPDATE shares SET share_comms = 'not-json' WHERE round_id = ?", apiTestRoundID)
	require.NoError(t, err)
	assert.Empty(t, store.TakeReadyBatch(1))

	retry := httptest.NewRecorder()
	router.ServeHTTP(retry, httptest.NewRequest(http.MethodPost, "/shielded-vote/v1/shares", strings.NewReader(body)))
	require.Equal(t, http.StatusOK, retry.Code)
	var response submitResponse
	require.NoError(t, json.Unmarshal(retry.Body.Bytes(), &response))
	assert.Equal(t, "queued", response.Status)
	assert.Len(t, store.TakeReadyBatch(1), 1)
}

func TestSubmitShare_RetryRejectsCorruptRowWithUnreadableState(t *testing.T) {
	router, store := newTestRouter(t)
	body := validPayloadJSON()

	first := httptest.NewRecorder()
	router.ServeHTTP(first, httptest.NewRequest(http.MethodPost, "/shielded-vote/v1/shares", strings.NewReader(body)))
	require.Equal(t, http.StatusOK, first.Code)
	key := schedKey(apiTestRoundID, 0, 1, 0)
	scheduledBefore := store.schedule[key]
	_, err := store.db.Exec(
		"UPDATE shares SET share_comms = 'not-json', state = '2x' WHERE round_id = ?",
		apiTestRoundID,
	)
	require.NoError(t, err)

	retry := httptest.NewRecorder()
	router.ServeHTTP(retry, httptest.NewRequest(http.MethodPost, "/shielded-vote/v1/shares", strings.NewReader(body)))
	assert.Equal(t, http.StatusConflict, retry.Code)
	assert.Equal(t, scheduledBefore, store.schedule[key])
	assert.Empty(t, store.inFlight)

	var state, comms string
	err = store.db.QueryRow("SELECT state, share_comms FROM shares WHERE round_id = ?", apiTestRoundID).Scan(&state, &comms)
	require.NoError(t, err)
	assert.Equal(t, "2x", state)
	assert.Equal(t, "not-json", comms)
}

func TestSubmitShare_RoundIDCaseIsIdempotent(t *testing.T) {
	router, store := newTestRouter(t)
	roundID := "ab" + strings.Repeat("00", 31)

	first := testPayload(roundID, 0)
	firstBody, err := json.Marshal(first)
	require.NoError(t, err)
	firstRequest := httptest.NewRequest(http.MethodPost, "/shielded-vote/v1/shares", strings.NewReader(string(firstBody)))
	firstResponse := httptest.NewRecorder()
	router.ServeHTTP(firstResponse, firstRequest)
	require.Equal(t, http.StatusOK, firstResponse.Code)

	second := first
	second.VoteRoundID = strings.ToUpper(roundID)
	secondBody, err := json.Marshal(second)
	require.NoError(t, err)
	secondRequest := httptest.NewRequest(http.MethodPost, "/shielded-vote/v1/shares", strings.NewReader(string(secondBody)))
	secondResponse := httptest.NewRecorder()
	router.ServeHTTP(secondResponse, secondRequest)
	require.Equal(t, http.StatusOK, secondResponse.Code)

	var response submitResponse
	require.NoError(t, json.Unmarshal(secondResponse.Body.Bytes(), &response))
	assert.Equal(t, "duplicate", response.Status)
	assert.Equal(t, 1, store.Status()[roundID].Total)
	assert.Len(t, store.Status(), 1)
}

func TestSubmitShare_ConflictingPayloadReturnsConflict(t *testing.T) {
	router, _ := newTestRouter(t)

	first := testPayload(apiTestRoundID, 0)
	b1, _ := json.Marshal(first)
	req1 := httptest.NewRequest("POST", "/shielded-vote/v1/shares", strings.NewReader(string(b1)))
	w1 := httptest.NewRecorder()
	router.ServeHTTP(w1, req1)
	require.Equal(t, http.StatusOK, w1.Code)

	conflicting := first
	conflicting.SharesHash = "AQAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	b2, _ := json.Marshal(conflicting)
	req2 := httptest.NewRequest("POST", "/shielded-vote/v1/shares", strings.NewReader(string(b2)))
	w2 := httptest.NewRecorder()
	router.ServeHTTP(w2, req2)
	require.Equal(t, http.StatusConflict, w2.Code)
}

func TestSubmitShare_APITokenAuth(t *testing.T) {
	store := newTestStore(t)
	router := mux.NewRouter()
	RegisterRoutesWithGetters(
		router,
		func() *ShareStore { return store },
		func() string { return "secret-token" },
		func() bool { return false },
		func() bool { return true },
		nil,
		nil,
		nil,
		log.NewNopLogger(),
	)

	t.Run("missing token rejected", func(t *testing.T) {
		req := httptest.NewRequest("POST", "/shielded-vote/v1/shares", strings.NewReader(validPayloadJSON()))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		assert.Equal(t, http.StatusUnauthorized, w.Code)
	})

	t.Run("wrong token rejected", func(t *testing.T) {
		req := httptest.NewRequest("POST", "/shielded-vote/v1/shares", strings.NewReader(validPayloadJSON()))
		req.Header.Set("X-Helper-Token", "wrong")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		assert.Equal(t, http.StatusUnauthorized, w.Code)
	})

	t.Run("valid token accepted", func(t *testing.T) {
		req := httptest.NewRequest("POST", "/shielded-vote/v1/shares", strings.NewReader(validPayloadJSON()))
		req.Header.Set("X-Helper-Token", "secret-token")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		assert.Equal(t, http.StatusOK, w.Code)
	})
}

// vcTestRouter creates a router with VC cross-check enabled.
// The mock VCHash returns a fixed 32-byte commitment; the mock TreeReader
// returns that same commitment at position 0 so the check passes.
func vcTestRouter(t *testing.T) (*mux.Router, *ShareStore, *vcMockTree) {
	t.Helper()
	fetcher := func(roundID string) (RoundInfo, error) {
		now := uint64(time.Now().Unix())
		return RoundInfo{CreatedAtTime: now, VoteEndTime: now + uint64(time.Hour/time.Second)}, nil
	}
	store, err := NewShareStore(":memory:", fetcher)
	require.NoError(t, err)
	t.Cleanup(func() { store.Close() })

	tree := &vcMockTree{leaves: make(map[uint64][]byte)}
	var commitment [32]byte
	commitment[0] = 0xAB
	tree.leaves[0] = commitment[:]

	vcHash := func(roundID, sharesHash [32]byte, proposalID, voteDecision uint32) ([32]byte, error) {
		return commitment, nil
	}

	router := mux.NewRouter()
	RegisterRoutesWithGetters(
		router,
		func() *ShareStore { return store },
		func() string { return "" },
		func() bool { return false },
		func() bool { return true },
		func() TreeReader { return tree },
		func() VCHashFunc { return vcHash },
		nil,
		log.NewNopLogger(),
	)
	return router, store, tree
}

// vcMockTree implements TreeReader for VC cross-check tests.
type vcMockTree struct {
	leaves map[uint64][]byte
}

func (m *vcMockTree) ForRound(_ []byte) TreeReader { return m }

func (m *vcMockTree) GetTreeStatus() (TreeStatus, error) {
	return TreeStatus{LeafCount: 1, AnchorHeight: 1}, nil
}

func (m *vcMockTree) LatestBlockHeight() uint64 { return 1 }

func (m *vcMockTree) MerklePath(_ uint64, _ uint32) ([]byte, error) {
	return make([]byte, 772), nil
}

func (m *vcMockTree) LeafAt(position uint64) ([]byte, error) {
	return m.leaves[position], nil
}

func TestSubmitShare_VCCrossCheck_Match(t *testing.T) {
	router, store, _ := vcTestRouter(t)

	req := httptest.NewRequest("POST", "/shielded-vote/v1/shares", strings.NewReader(validPayloadJSON()))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	var resp submitResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "queued", resp.Status)

	roundID := apiTestRoundID
	status := store.Status()
	assert.Equal(t, 1, status[roundID].Total)
}

func TestSubmitShare_VCCrossCheck_Mismatch(t *testing.T) {
	router, _, tree := vcTestRouter(t)

	// Change the on-chain leaf to something different from what vcHash returns.
	badLeaf := make([]byte, 32)
	badLeaf[0] = 0xFF
	tree.leaves[0] = badLeaf

	req := httptest.NewRequest("POST", "/shielded-vote/v1/shares", strings.NewReader(validPayloadJSON()))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "invalid vote commitment")
}

func TestSubmitShare_VCCrossCheck_NoLeaf(t *testing.T) {
	router, _, tree := vcTestRouter(t)

	// Remove the leaf at position 0.
	delete(tree.leaves, 0)

	req := httptest.NewRequest("POST", "/shielded-vote/v1/shares", strings.NewReader(validPayloadJSON()))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "no leaf at position")
}

func TestSubmitShare_UnknownRound(t *testing.T) {
	// Build a store whose round fetcher rejects unknown rounds.
	fetcher := func(roundID string) (RoundInfo, error) {
		return RoundInfo{}, fmt.Errorf("%w: %s", ErrUnknownRound, roundID)
	}
	store, err := NewShareStore(":memory:", fetcher)
	require.NoError(t, err)
	defer store.Close()

	router := mux.NewRouter()
	RegisterRoutes(router, store, log.NewNopLogger())

	// The VC check is not wired (nil getVCHash), so we get past that.
	// The round rejection happens in Enqueue → getRoundTimes.
	req := httptest.NewRequest("POST", "/shielded-vote/v1/shares", strings.NewReader(validPayloadJSON()))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "unknown voting round")
}

func TestSubmitShare_LegacyRegistrationWithoutVCCrossCheck(t *testing.T) {
	// Package tests retain a minimal compatibility registration. Production
	// supplies configured validator getters and fails closed when they return nil.
	store := newTestStore(t)
	router := mux.NewRouter()
	RegisterRoutesWithGetters(
		router,
		func() *ShareStore { return store },
		func() string { return "" },
		func() bool { return false },
		func() bool { return true },
		nil,
		nil,
		nil,
		log.NewNopLogger(),
	)

	req := httptest.NewRequest("POST", "/shielded-vote/v1/shares", strings.NewReader(validPayloadJSON()))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
}

func TestEnqueue_UnknownRoundRejected(t *testing.T) {
	fetcher := func(roundID string) (RoundInfo, error) {
		return RoundInfo{}, fmt.Errorf("%w: %s", ErrUnknownRound, roundID)
	}
	s, err := NewShareStore(":memory:", fetcher)
	require.NoError(t, err)
	defer s.Close()

	p := testPayload(apiTestRoundID, 0)
	_, err = s.Enqueue(p)
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrUnknownRound)
}

func TestVerifyCommitment_HashMismatch(t *testing.T) {
	tree := &vcMockTree{leaves: make(map[uint64][]byte)}
	wrongLeaf := make([]byte, 32)
	wrongLeaf[0] = 0x01
	tree.leaves[0] = wrongLeaf

	var fixedCommitment [32]byte
	fixedCommitment[0] = 0x99
	vcHash := func(roundID, sharesHash [32]byte, proposalID, voteDecision uint32) ([32]byte, error) {
		return fixedCommitment, nil
	}

	handler := &apiHandler{
		getTree:   func() TreeReader { return tree },
		getVCHash: func() VCHashFunc { return vcHash },
		logger:    log.NewNopLogger(),
	}

	roundHex := strings.Repeat("aa", 32)
	sharesB64 := base64.StdEncoding.EncodeToString(make([]byte, 32))
	p := &SharePayload{
		VoteRoundID:  roundHex,
		SharesHash:   sharesB64,
		ProposalID:   1,
		VoteDecision: 0,
		TreePosition: 0,
	}
	_, err := handler.verifyCommitment(p)
	assert.ErrorIs(t, err, ErrInvalidCommitment)
	assert.Contains(t, err.Error(), "hash mismatch")
}

func TestVerifyCommitment_Match(t *testing.T) {
	var commitment [32]byte
	commitment[0] = 0xBB
	tree := &vcMockTree{leaves: map[uint64][]byte{0: commitment[:]}}
	vcHash := func(roundID, sharesHash [32]byte, proposalID, voteDecision uint32) ([32]byte, error) {
		return commitment, nil
	}

	handler := &apiHandler{
		getTree:   func() TreeReader { return tree },
		getVCHash: func() VCHashFunc { return vcHash },
		logger:    log.NewNopLogger(),
	}

	roundHex := strings.Repeat("aa", 32)
	sharesB64 := base64.StdEncoding.EncodeToString(make([]byte, 32))
	p := &SharePayload{
		VoteRoundID:  roundHex,
		SharesHash:   sharesB64,
		ProposalID:   1,
		VoteDecision: 0,
		TreePosition: 0,
	}
	vc, err := handler.verifyCommitment(p)
	assert.NoError(t, err)
	assert.Equal(t, &commitment, vc)
}

// Verify that varying tree_position bypasses PK dedup but is caught by VC check.
func TestSubmitShare_VCCrossCheck_BlocksPositionVariation(t *testing.T) {
	router, _, _ := vcTestRouter(t)

	// First request at position 0 succeeds (leaf matches).
	req1 := httptest.NewRequest("POST", "/shielded-vote/v1/shares", strings.NewReader(validPayloadJSON()))
	w1 := httptest.NewRecorder()
	router.ServeHTTP(w1, req1)
	assert.Equal(t, http.StatusOK, w1.Code)

	// Attacker tries same payload but with tree_position=999 — no leaf there.
	p := testPayload(apiTestRoundID, 0)
	p.TreePosition = 999
	body, _ := json.Marshal(p)

	req2 := httptest.NewRequest("POST", "/shielded-vote/v1/shares", strings.NewReader(string(body)))
	w2 := httptest.NewRecorder()
	router.ServeHTTP(w2, req2)
	assert.Equal(t, http.StatusBadRequest, w2.Code)
	assert.Contains(t, w2.Body.String(), "no leaf at position")
}
