package helper

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"cosmossdk.io/log"
	"github.com/stretchr/testify/require"

	"github.com/valargroup/vote-sdk/internal/saplingclose"
)

func TestSaplingCloseQueue(t *testing.T) {
	const end = saplingclose.Cutoff
	const original = end + 24*3600
	now := end - 24*3600
	path := filepath.Join(t.TempDir(), "helper.db")
	open := func() *ShareStore {
		s, err := NewShareStore(path, func(string) (RoundInfo, error) {
			return RoundInfo{CreatedAtTime: end - 7*86400, VoteEndTime: original}, nil
		})
		require.NoError(t, err)
		s.now = func() time.Time { return time.Unix(int64(now), 0) }
		return s
	}
	s := open()
	defer func() { require.NoError(t, s.Close()) }()
	late := testPayload(saplingclose.Round, 0)
	late.SubmitAt = original - 1
	other := late
	other.VoteRoundID = "other"
	early := testPayload(saplingclose.Round, 1)
	early.SubmitAt = now + 1200
	insert := func(p SharePayload) {
		result, err := s.Enqueue(p)
		require.NoError(t, err)
		require.Equal(t, EnqueueInserted, result)
	}
	scheduled := func(p SharePayload, deadline uint64) uint64 {
		var at, wallet, storedEnd uint64
		require.NoError(t, s.db.QueryRow("SELECT submit_at,original_submit_at,vote_end_time FROM shares WHERE round_id=? AND share_index=?", p.VoteRoundID, p.EncShare.ShareIndex).Scan(&at, &wallet, &storedEnd))
		require.Equal(t, p.SubmitAt, wallet)
		require.Equal(t, deadline, storedEnd)
		key := schedKey(p.VoteRoundID, p.EncShare.ShareIndex, p.ProposalID, p.TreePosition)
		require.Equal(t, int64(at), s.schedule[key].Unix())
		return at
	}
	insert(late)
	insert(other)
	insert(early)
	applied := false
	proc := &Processor{store: s, logger: log.NewNopLogger()}
	proc.WatchSaplingClose(func() (bool, error) { return applied, nil })
	require.NoError(t, proc.checkSaplingClose())
	require.Equal(t, late.SubmitAt, scheduled(late, original))
	applied = true
	require.NoError(t, proc.checkSaplingClose())
	at := scheduled(late, end)
	require.GreaterOrEqual(t, at, now)
	require.Less(t, at, end-6*3600)
	require.Equal(t, other.SubmitAt, scheduled(other, original))
	require.Equal(t, early.SubmitAt, scheduled(early, end))
	require.NoError(t, s.Close())
	s = open()
	require.NoError(t, s.applySaplingClose())
	require.Equal(t, at, scheduled(late, end))
	result, err := s.Enqueue(late)
	require.NoError(t, err)
	require.Equal(t, EnqueueDuplicate, result)
	info, err := s.getRoundInfo(saplingclose.Round)
	require.NoError(t, err)
	require.Equal(t, original, info.VoteEndTime)
	late.EncShare.ShareIndex = 2
	insert(late)
	require.Less(t, scheduled(late, end), end-6*3600)
	now = end - 60
	late.EncShare.ShareIndex = 3
	insert(late)
	require.Equal(t, now, scheduled(late, end))
	now = end
	late.EncShare.ShareIndex = 4
	_, err = s.Enqueue(late)
	require.ErrorIs(t, err, ErrInvalidSubmitAt)
}

func TestSaplingCloseRetryBudget(t *testing.T) {
	const end = saplingclose.Cutoff
	const old = end + 86400
	first := time.Unix(int64(end)-7200, 0)
	for _, used := range []int{2, 5} {
		state := retryState{FirstAttempt: first, FinalAttempt: retryCutoff(first, old), NextSlot: used, LastAttempt: first.Add(time.Minute), LastHeight: 42}
		raw, err := json.Marshal(state)
		require.NoError(t, err)
		shortened, err := shortenSaplingRetry(string(raw), old)
		require.NoError(t, err)
		got, err := decodeRetryState(shortened, end)
		require.NoError(t, err)
		require.True(t, got.FinalAttempt.Equal(retryCutoff(first, end)))
		require.True(t, got.LastAttempt.Equal(state.LastAttempt))
		require.Equal(t, state.LastHeight, got.LastHeight)
		require.Equal(t, used, got.NextSlot)
	}
}
