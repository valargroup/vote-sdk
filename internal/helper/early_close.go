package helper

import (
	"fmt"
	"time"
)

// ApplyEarlyClose runs before the regtest worker starts. Keep original_submit_at
// for duplicate checks. Spread queued work over the first six minutes, leaving
// four minutes for retries. An already accelerated row keeps its schedule.
func (s *ShareStore) ApplyEarlyClose(round string, end uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.inFlight) != 0 {
		return fmt.Errorf("cannot reschedule an active worker")
	}
	if end < 600 {
		return fmt.Errorf("invalid early close")
	}
	if _, err := s.db.Exec(`UPDATE shares SET
 submit_at=CASE WHEN submit_at>? THEN min(submit_at,? + abs(random() % 360)) ELSE submit_at END,
 vote_end_time=?,retry_state=''
 WHERE round_id=? AND state=0 AND vote_end_time>?`, end-600, end-600, end, round, end); err != nil {
		return fmt.Errorf("reschedule outstanding regtest shares: %w", err)
	}
	s.earlyRound, s.earlyEnd = round, end
	if err := s.recover(); err != nil {
		return err
	}
	s.notifyScheduleChangedLocked()
	return nil
}

func (s *ShareStore) adjustArrival(round string, info *RoundInfo, scheduled *uint64, arrival time.Time) error {
	if s.earlyEnd == 0 || round != s.earlyRound {
		return nil
	}
	if arrival.Unix() >= int64(s.earlyEnd) {
		return fmt.Errorf("%w: early close reached", ErrInvalidSubmitAt)
	}
	info.VoteEndTime = s.earlyEnd
	if *scheduled >= s.earlyEnd-240 {
		*scheduled = uint64(arrival.Unix())
	}
	return nil
}
