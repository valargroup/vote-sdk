package helper

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/valargroup/vote-sdk/internal/saplingclose"
)

// WatchSaplingClose installs the production chain check before Run. Maintenance
// runs at startup and every 30 seconds, with all proof workers drained.
func (p *Processor) WatchSaplingClose(applied func() (bool, error)) {
	p.saplingApplied = applied
}

func (p *Processor) checkSaplingClose() error {
	if p.saplingApplied == nil {
		return nil
	}
	applied, err := p.saplingApplied()
	if err != nil || !applied {
		return err
	}
	if err := p.store.applySaplingClose(); err != nil {
		return fmt.Errorf("reschedule Sapling shares: %w", err)
	}
	p.saplingApplied = nil
	p.logger.Info("applied Sapling helper deadline", "cutoff", saplingclose.Cutoff)
	return nil
}

// Keep earlier schedules. Spread late reveals across the remaining time before
// the usual retry window (40% of the time left, capped at six hours).
func saplingSubmitAt(at, now uint64) uint64 {
	if at <= now {
		return at
	}
	end := lastMinuteWindowStart(now, saplingclose.Cutoff)
	if now+uint64(retrySafetyBuffer/time.Second) >= saplingclose.Cutoff {
		return now
	}
	if at < end {
		return at
	}
	return now + rand.Uint64N(end-now)
}

// applySaplingClose changes only local scheduling data. Keep the public round
// cache and original_submit_at intact for validating unmodified wallet retries.
func (s *ShareStore) applySaplingClose() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.inFlight) != 0 {
		return fmt.Errorf("cannot change deadlines while shares are in flight")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// A persisted shorter deadline marks rows already handled on a prior run.
	// Read only scheduling columns, never the share witnesses.
	rows, err := tx.Query(`SELECT rowid, share_index, proposal_id, tree_position,
		submit_at, vote_end_time, retry_state FROM shares
		WHERE round_id=? AND state=0 AND (vote_end_time>? OR vote_end_time=0)`,
		saplingclose.Round, saplingclose.Cutoff)
	if err != nil {
		return err
	}
	defer rows.Close()
	type change struct {
		row   int64
		key   string
		at    uint64
		retry string
	}
	var changes []change
	now := min(uint64(s.now().Unix()), saplingclose.Cutoff-1)
	for rows.Next() {
		var c change
		var index, proposal uint32
		var pos, oldEnd, at uint64
		var raw string
		if err := rows.Scan(&c.row, &index, &proposal, &pos, &at, &oldEnd, &raw); err != nil {
			return err
		}
		c.at = saplingSubmitAt(at, now)
		c.retry, err = shortenSaplingRetry(raw, oldEnd)
		if err != nil {
			// Leave invalid progress invalid. Never reset its budget or block
			// unrelated shares from moving to the earlier deadline.
			s.logError("cannot shorten invalid Sapling retry schedule", "error", err)
			c.retry = raw
		}
		if c.at != at || c.retry != raw {
			c.key = schedKey(saplingclose.Round, index, proposal, pos)
			changes = append(changes, c)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	// Include terminal rows in the same closure and reconciliation totals.
	if _, err := tx.Exec(`UPDATE shares SET vote_end_time=?
		WHERE round_id=? AND (vote_end_time>? OR vote_end_time=0)`,
		saplingclose.Cutoff, saplingclose.Round, saplingclose.Cutoff); err != nil {
		return err
	}
	stmt, err := tx.Prepare("UPDATE shares SET submit_at=?, retry_state=? WHERE rowid=?")
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, c := range changes {
		if _, err := stmt.Exec(c.at, c.retry, c.row); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	for _, c := range changes {
		s.schedule[c.key] = scheduledTime(c.at, time.Unix(int64(now), 0))
	}
	s.saplingClosedEarly = true
	s.notifyScheduleChangedLocked()
	return nil
}

// Preserve spent slots and the last attempt across the change. A final retry
// beyond the new deadline would otherwise fail decodeRetryState on every load.
func shortenSaplingRetry(raw string, oldEnd uint64) (string, error) {
	state, err := decodeRetryState(raw, oldEnd)
	if err != nil || state == nil {
		return raw, err
	}
	latest := retryCutoff(state.FirstAttempt, saplingclose.Cutoff)
	if !state.FinalAttempt.After(latest) {
		return raw, nil
	}
	state.FinalAttempt = latest
	state.NextSlot = min(state.NextSlot, len(retryTimes(state.FirstAttempt, latest)))
	b, err := json.Marshal(state)
	return string(b), err
}
