package helper

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRegtestEarlyCloseSchedule(t *testing.T) {
	s := newTestStore(t)
	now := time.Now().Unix()
	s.now = func() time.Time { return time.Unix(now, 0) }
	p := testPayload("early", 0)
	p.SubmitAt = uint64(now + 7200)
	other := p
	other.VoteRoundID = "normal"
	for _, payload := range []SharePayload{p, other} {
		result, err := s.Enqueue(payload)
		require.NoError(t, err)
		require.Equal(t, EnqueueInserted, result)
	}
	end := uint64(now + 600)
	require.NoError(t, s.ApplyEarlyClose("early", end))
	scheduled := func(round string, index uint32) uint64 {
		var at, original, deadline uint64
		err := s.db.QueryRow("SELECT submit_at, original_submit_at, vote_end_time FROM shares WHERE round_id=? AND share_index=?", round, index).Scan(&at, &original, &deadline)
		require.NoError(t, err)
		require.Equal(t, p.SubmitAt, original)
		if round == "early" {
			require.Equal(t, end, deadline)
		}
		require.Equal(t, int64(at), s.schedule[schedKey(round, index, p.ProposalID, p.TreePosition)].Unix())
		return at
	}
	at := scheduled("early", 0)
	require.GreaterOrEqual(t, at, uint64(now))
	require.Less(t, at, uint64(now+360))
	require.Equal(t, other.SubmitAt, scheduled("normal", 0))
	require.NoError(t, s.ApplyEarlyClose("early", end))
	require.Equal(t, at, scheduled("early", 0))
	result, err := s.Enqueue(p)
	require.NoError(t, err)
	require.Equal(t, EnqueueDuplicate, result)
	p.EncShare.ShareIndex = 1
	now += 450
	_, err = s.Enqueue(p)
	require.NoError(t, err)
	require.Equal(t, uint64(now), scheduled("early", 1))
	now = int64(end)
	p.EncShare.ShareIndex = 2
	_, err = s.Enqueue(p)
	require.ErrorIs(t, err, ErrInvalidSubmitAt)
}
