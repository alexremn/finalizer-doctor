// Package render produces human and JSON output for the diagnosed targets.
package render

import (
	"fmt"
	"strings"
	"time"
	"unicode"

	"k8s.io/apimachinery/pkg/util/duration"

	"github.com/alexremn/finalizer-doctor/internal/model"
)

// Target is one stuck object as the dry-run reports it.
type Target struct {
	Arg       string     // the object as command-line arguments, e.g. "ns/demo"
	ApplyArgs string     // further arguments apply needs, e.g. " --owner ..."
	DeletedAt *time.Time // when its deletion started
	State     model.State
	Verdicts  []model.Verdict
	Plan      model.Plan
	Blocked   string // why a webhook would reject the clear; "" if none
	Confirm   string // the --confirm digest; "" unless it can be applied
	// StuckInside lists, for a namespace, the stuck objects in it as arguments.
	StuckInside []string
}

// ApplyCommand is the command that applies the plan, or "" when there is none.
func (t Target) ApplyCommand() string {
	if t.Confirm == "" {
		return ""
	}
	return "kubectl finalizer-doctor " + t.Arg + t.ApplyArgs + " --apply --confirm=" + t.Confirm
}

// Human renders the explain block (verdict-engine.md §10) for every target.
func Human(targets []Target, now time.Time) string {
	var b strings.Builder
	for i, t := range targets {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString(t.Arg)
		if t.DeletedAt != nil {
			fmt.Fprintf(&b, " (deleting for %s)", duration.HumanDuration(now.Sub(*t.DeletedAt)))
		}
		b.WriteString("\n")
		writeVerdicts(&b, t.Verdicts, t.Plan)
		for _, in := range t.StuckInside {
			fmt.Fprintf(&b, "  stuck inside:     %s\n", in)
		}
		if t.Blocked != "" {
			fmt.Fprintf(&b, "blocked: %s — remove/fix the webhook, then re-run\n", oneLine(t.Blocked))
		}
		if cmd := t.ApplyCommand(); cmd != "" {
			fmt.Fprintf(&b, "to apply: %s\n", cmd)
		}
	}
	return Printable(b.String())
}

// oneLine collapses whitespace, so that text from the cluster (a status
// message, a webhook's error) cannot start a line of its own.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// Printable replaces control and format characters (such as bidi overrides),
// which could come from the cluster in a name or a status message, so that
// output cannot steer the terminal or show text in another order.
func Printable(s string) string {
	return strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && (unicode.IsControl(r) || unicode.Is(unicode.Cf, r)) {
			return '?'
		}
		return r
	}, s)
}

func writeVerdicts(b *strings.Builder, verdicts []model.Verdict, plan model.Plan) {
	for _, v := range verdicts {
		fmt.Fprintf(b, "blocking finalizer: %s\n", v.Finalizer)
		fmt.Fprintf(b, "  attributed to:    %s [%s]\n", oneLine(v.Owner.MatchReason), v.Owner.Kind)
		fmt.Fprintf(b, "  verdict:          %s\n", v.State)
		fmt.Fprintln(b, "  evidence:")
		for _, e := range v.Evidence {
			fmt.Fprintf(b, "    %s %s\n", e.Class.Tag(), oneLine(e.Observed))
		}
		if v.Advice != "" {
			fmt.Fprintf(b, "  try first:        %s\n", v.Advice)
		}
	}
	if len(plan.Actions) > 0 {
		fmt.Fprintln(b, "  plan:")
		for i, a := range plan.Actions {
			fmt.Fprintf(b, "    %d. %s\n", i+1, strings.Join(strings.Fields(fmt.Sprintf("%s %s %s (%s)", a.Kind, a.Target, a.Finalizer, a.Reason)), " "))
		}
	}
	for _, n := range plan.Notes {
		fmt.Fprintf(b, "  note: %s\n", n)
	}
}
