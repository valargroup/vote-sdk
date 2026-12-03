package app

import (
	"encoding/hex"
	"fmt"
	"sync"

	"cosmossdk.io/log"

	"github.com/valargroup/vote-sdk/crypto/p521"
	"github.com/valargroup/vote-sdk/sentry"
	votekeeper "github.com/valargroup/vote-sdk/x/vote/keeper"
	"github.com/valargroup/vote-sdk/x/vote/types"
)

// suite1TallyJobs solves suite 1 totals in the background, keyed by round, so
// PrepareProposal only injects results that are already cached. The cache
// lives in memory: after a restart the next proposal starts the job again.
type suite1TallyJobs struct {
	mu     sync.Mutex
	rounds map[string]*suite1TallyJob
}

// suite1TallyJob is one round's job. entries and err are set once done.
type suite1TallyJob struct {
	done    bool
	entries []*types.TallyEntry
	err     error
}

// newSuite1TallyJobs returns an empty job set.
func newSuite1TallyJobs() *suite1TallyJobs {
	return &suite1TallyJobs{rounds: make(map[string]*suite1TallyJob)}
}

// result returns the round's solved totals once its job is done. On the first
// call for a round it snapshots the accumulators and partials through load
// and starts the job, returning ok == false. Jobs of other rounds are
// dropped, since only one round tallies at a time.
func (j *suite1TallyJobs) result(
	roundID []byte,
	threshold int,
	load func() ([]votekeeper.Suite1Accumulator, error),
	logger log.Logger,
) (entries []*types.TallyEntry, ok bool, err error) {
	key := hex.EncodeToString(roundID)
	j.mu.Lock()
	defer j.mu.Unlock()
	for other := range j.rounds {
		if other != key {
			delete(j.rounds, other)
		}
	}
	if job, started := j.rounds[key]; started {
		return job.entries, job.done && job.err == nil, job.err
	}

	accs, err := load()
	if err != nil {
		return nil, false, err
	}
	job := &suite1TallyJob{}
	j.rounds[key] = job
	go func() {
		entries, err := solveSuite1Totals(accs, threshold)
		j.mu.Lock()
		job.done, job.entries, job.err = true, entries, err
		j.mu.Unlock()
		if err != nil {
			logger.Error("suite 1 tally job failed", "round", key, "err", err)
			sentry.CaptureErr(err, map[string]string{"handler": "PrepareProposal", "stage": "suite1_tally_job", "round_id": key})
			return
		}
		logger.Info("suite 1 tally job done", "round", key, "entries", len(entries))
	}()
	return nil, false, nil
}

// solveSuite1Totals recovers every accumulator's total: it Lagrange-combines
// t partials per accumulator in parallel, then solves sum B - [s]A = [V]G'
// with the shared BSGS table.
func solveSuite1Totals(accs []votekeeper.Suite1Accumulator, threshold int) ([]*types.TallyEntry, error) {
	points, err := votekeeper.Suite1ValuePoints(accs, threshold)
	if err != nil {
		return nil, err
	}
	entries := make([]*types.TallyEntry, len(accs))
	for i, acc := range accs {
		v, err := p521.SolveBSGS(points[i])
		if err != nil {
			return nil, fmt.Errorf("BSGS (proposal=%d, decision=%d): %w", acc.ProposalID, acc.VoteDecision, err)
		}
		entries[i] = &types.TallyEntry{ProposalId: acc.ProposalID, VoteDecision: acc.VoteDecision, TotalValue: v}
	}
	return entries, nil
}
