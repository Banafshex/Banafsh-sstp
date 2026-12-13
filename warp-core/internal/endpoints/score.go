package endpoints

import (
	"math"
	"sort"
	"time"
)

// Weights of the score. They add up to 1, so the score is a 0..1 number that
// can be shown or logged without translation.
const (
	weightRTT      = 0.5
	weightLoss     = 0.3
	weightVerified = 0.2

	// ScoreRTTWindow is the RTT at which the latency term reaches zero. Beyond
	// it a WARP endpoint is unusable anyway.
	ScoreRTTWindow = 2000 * time.Millisecond

	// ScoreFreshWithin is how long a trace verification counts in full. After
	// that it still counts, but half: a country confirmed yesterday is weaker
	// evidence than one confirmed a minute ago.
	ScoreFreshWithin = 24 * time.Hour
)

// Score ranks a candidate. Unknown RTT and unverified countries are not
// penalised as hard as being far away, because they are simply unknown — a
// fresh install must still be able to pick something.
func Score(c Candidate, now time.Time) float64 {
	rttTerm := 0.0
	if c.RTT > 0 {
		ratio := float64(c.RTT) / float64(ScoreRTTWindow)
		if ratio > 1 {
			ratio = 1
		}
		rttTerm = 1 - ratio
	}

	lossTerm := 1 - clamp01(c.Loss)

	verifiedTerm := 0.0
	if c.Verified() {
		verifiedTerm = 0.5
		if age := now.Sub(c.VerifiedAt); age >= 0 && age <= ScoreFreshWithin {
			verifiedTerm = 1
		}
	}

	s := weightRTT*rttTerm + weightLoss*lossTerm + weightVerified*verifiedTerm
	// Round so that two runs over the same data compare equal.
	return math.Round(s*10000) / 10000
}

// Rank fills Score and sorts in place: best first, ties broken by key so the
// order is reproducible (and a list does not shuffle under the user's finger).
func Rank(cands []Candidate, now time.Time) {
	for i := range cands {
		cands[i].Score = Score(cands[i], now)
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].Score != cands[j].Score {
			return cands[i].Score > cands[j].Score
		}
		return cands[i].Key() < cands[j].Key()
	})
}
