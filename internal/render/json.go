package render

import (
	"encoding/json"
	"time"

	"github.com/alexremn/finalizer-doctor/internal/model"
)

// JSON renders machine-readable output for CI/scripting: one entry per target.
func JSON(targets []Target, unlisted []string) string {
	type outVerdict struct {
		Finalizer   string           `json:"finalizer"`
		Owner       string           `json:"owner"`
		Kind        string           `json:"kind"`
		State       string           `json:"state"`
		SafeToClear bool             `json:"safeToClear"`
		Evidence    []model.Evidence `json:"evidence"`
		Advice      string           `json:"advice,omitempty"`
	}
	type outTarget struct {
		Target            string       `json:"target"`
		DeletionTimestamp *time.Time   `json:"deletionTimestamp,omitempty"`
		State             string       `json:"state"`
		Verdicts          []outVerdict `json:"verdicts"`
		Plan              model.Plan   `json:"plan"`
		Blocked           string       `json:"blocked,omitempty"`
		Confirm           string       `json:"confirm,omitempty"`
		ApplyCommand      string       `json:"applyCommand,omitempty"`
		StuckInside       []string     `json:"stuckInside,omitempty"`
	}
	doc := struct {
		Targets  []outTarget `json:"targets"`
		Unlisted []string    `json:"unlisted,omitempty"` // --all: resources that could not be listed
	}{Targets: []outTarget{}, Unlisted: unlisted}
	for _, t := range targets {
		ot := outTarget{
			Target: t.Arg, DeletionTimestamp: t.DeletedAt, State: string(t.State), Plan: t.Plan,
			Blocked: t.Blocked, Confirm: t.Confirm, ApplyCommand: t.ApplyCommand(), StuckInside: t.StuckInside,
		}
		for _, v := range t.Verdicts {
			ot.Verdicts = append(ot.Verdicts, outVerdict{
				Finalizer: v.Finalizer, Owner: v.Owner.MatchReason, Kind: v.Owner.Kind,
				State: string(v.State), SafeToClear: v.SafeToClear, Evidence: v.Evidence, Advice: v.Advice,
			})
		}
		doc.Targets = append(doc.Targets, ot)
	}
	out, _ := json.MarshalIndent(doc, "", "  ")
	return string(out) + "\n"
}
