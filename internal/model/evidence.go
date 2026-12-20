package model

// Class classifies a single piece of Evidence. It drives both the verdict
// algorithm (verdict-engine.md §6) and the render tags (§10).
type Class string

// Evidence classes, from strongest dead signal to non-signal.
const (
	ClassDeadHard   Class = "DeadHard"   // hard proof the owner is gone
	ClassLive       Class = "Live"       // positive proof the owner is alive
	ClassNeutral    Class = "Neutral"    // confirmatory non-deadward fact
	ClassUnreadable Class = "Unreadable" // a relevant source could not be read
)

// Tag is the short label shown in human output.
func (c Class) Tag() string {
	switch c {
	case ClassDeadHard:
		return "[hard]"
	case ClassLive:
		return "[live]"
	case ClassNeutral:
		return "[ ok ]"
	default:
		return "[????]"
	}
}

// Evidence is one observed fact about an owner's liveness.
type Evidence struct {
	Signal   string // short signal name, e.g. "APIService availability"
	Source   Source // which evidence source produced it
	Observed string // human-readable observation, surfaced verbatim
	Class    Class
}
