package apply

import (
	"errors"

	"github.com/alexremn/finalizer-doctor/internal/model"
)

// ErrGateRefused is returned when authorization fails (exit code 3).
var ErrGateRefused = errors.New("safety gate not satisfied")

// Gate authorizes a mutation. A --confirm digest must match the current proof;
// without one, an interactive run requires the typed resource name.
type Gate struct {
	Interactive bool
	Confirm     string // value of --confirm (digest); decides alone when set
	typedName   string // captured from the prompt on the interactive path
}

// WithTypedName returns a copy of the gate carrying the operator's typed input
// (interactive path). Keeping the field unexported keeps Authorize deterministic.
func (g Gate) WithTypedName(name string) Gate {
	g.typedName = name
	return g
}

// Authorize checks the gate against the current verdicts, resourceVersion and orphans.
func (g Gate) Authorize(ref model.ResourceRef, verdicts []model.Verdict, resourceVersion string, orphans []model.ResourceRef) error {
	if g.Confirm == "" && g.Interactive && g.typedName == ref.Name {
		return nil
	}
	if g.Confirm != "" && g.Confirm == Digest(ref, verdicts, resourceVersion, orphans) {
		return nil
	}
	return ErrGateRefused
}
