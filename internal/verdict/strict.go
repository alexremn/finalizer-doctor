package verdict

import "github.com/alexremn/finalizer-doctor/internal/model"

// Strict is the verdict strategy (verdict-engine.md §6).
type Strict struct{}

// Verdict applies, in order: unknown-owner veto, cannot-probe (unreadable
// liveness source) veto, live-signal downgrade, then the hard-dead test.
func (Strict) Verdict(owner model.OwnerCandidate, ev []model.Evidence) model.Verdict {
	if owner.Kind == "Unknown" {
		return finalize(owner, ev, model.StateUnknown)
	}
	if unreadableLiveness(ev) { // cannot-probe ≠ dead
		return finalize(owner, ev, model.StateUnknown)
	}
	if hasClass(ev, model.ClassLive) {
		return finalize(owner, ev, model.StateSlow)
	}
	if hasClass(ev, model.ClassDeadHard) {
		return finalize(owner, ev, model.StateDead)
	}
	return finalize(owner, ev, model.StateUnknown)
}
