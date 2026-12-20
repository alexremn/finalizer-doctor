package apply

import (
	"context"
	"errors"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/alexremn/finalizer-doctor/internal/cluster"
	"github.com/alexremn/finalizer-doctor/internal/model"
)

// ErrReverifyChanged is returned when a per-action re-verify is no longer DEAD.
var ErrReverifyChanged = errors.New("re-verify no longer DEAD; aborting")

// ReverifyResult is the fresh state read immediately before a mutation: the
// parent verdict, the action target's resourceVersion, and its CURRENT
// finalizers (so the clear is surgical, not a blind wipe).
type ReverifyResult struct {
	State              model.State
	ResourceVersion    string
	MetadataFinalizers []string
	SpecFinalizers     []string
}

// ReverifyFunc re-snapshots and re-runs the verdict for one target. Injected so
// apply stays testable.
type ReverifyFunc func(model.ResourceRef) (ReverifyResult, error)

// Result reports how far execution got.
type Result struct {
	Completed int
	Audit     []string
}

// Execute runs the plan's actions in order, re-verifying DEAD immediately before
// each irreversible action and pinning resourceVersion on the mutation
// (safety-model.md §4, §6, §11). Stops on first error.
func Execute(ctx context.Context, c cluster.Client, plan model.Plan, reverify ReverifyFunc) (Result, error) {
	var res Result
	if err := rehearse(ctx, c, plan, reverify); err != nil {
		return res, fmt.Errorf("nothing was changed: %w", err)
	}
	for _, a := range plan.Actions {
		rr, err := retried(ctx, c, a, reverify, false)
		if alreadyGone(a, err) {
			continue
		}
		if err != nil {
			return res, err
		}
		res.Completed++
		res.Audit = append(res.Audit, fmt.Sprintf("%s %s finalizer=%s rv=%s", a.Kind, a.Target, a.Finalizer, rr.ResourceVersion))
	}
	return res, nil
}

// rehearse asks the API server to accept every action (dryRun=All) before a
// multi-step plan starts, so that a webhook, policy or missing permission cannot
// stop it halfway.
func rehearse(ctx context.Context, c cluster.Client, plan model.Plan, reverify ReverifyFunc) error {
	if len(plan.Actions) < 2 {
		return nil
	}
	for _, a := range plan.Actions {
		if _, err := retried(ctx, c, a, reverify, true); err != nil && !alreadyGone(a, err) {
			return err
		}
	}
	return nil
}

// alreadyGone reports that somebody else finished deleting the orphan.
func alreadyGone(a model.Action, err error) bool {
	return a.Kind == model.ActionCleanOrphan && apierrors.IsNotFound(err)
}

// maxAttempts bounds the retries after a concurrent write (409 Conflict).
const maxAttempts = 3

// retried tries again, from a fresh diagnosis and read, when somebody else wrote
// the object between the read and the change.
func retried(ctx context.Context, c cluster.Client, a model.Action, reverify ReverifyFunc, dryRun bool) (ReverifyResult, error) {
	rr, err := attempt(ctx, c, a, reverify, dryRun)
	for i := 1; i < maxAttempts && apierrors.IsConflict(err) && ctx.Err() == nil; i++ {
		rr, err = attempt(ctx, c, a, reverify, dryRun)
	}
	return rr, err
}

func attempt(ctx context.Context, c cluster.Client, a model.Action, reverify ReverifyFunc, dryRun bool) (ReverifyResult, error) {
	rr, err := reverify(a.Target)
	if err != nil {
		return rr, fmt.Errorf("re-verify %s: %w", a.Target, err)
	}
	if rr.State != model.StateDead {
		return rr, ErrReverifyChanged
	}
	if err := perform(ctx, c, a, rr, dryRun); err != nil {
		return rr, fmt.Errorf("action %s on %s: %w", a.Kind, a.Target, err)
	}
	return rr, nil
}

func perform(ctx context.Context, c cluster.Client, a model.Action, rr ReverifyResult, dryRun bool) error {
	switch a.Kind {
	case model.ActionCleanOrphan:
		return c.Delete(ctx, a.Target.GVR, a.Target.Namespace, a.Target.Name, rr.ResourceVersion, dryRun)
	case model.ActionFinalizeNamespace:
		// Remove only the named spec finalizer, preserving any others.
		return c.FinalizeNamespace(ctx, a.Target.Name, removeFinalizer(rr.SpecFinalizers, a.Finalizer), rr.ResourceVersion, dryRun)
	case model.ActionClearFinalizer:
		// Remove only the named metadata finalizer, preserving any others.
		return c.PatchFinalizers(ctx, a.Target.GVR, a.Target.Namespace, a.Target.Name, removeFinalizer(rr.MetadataFinalizers, a.Finalizer), rr.ResourceVersion, dryRun)
	default:
		return fmt.Errorf("unknown action kind %q", a.Kind)
	}
}

// removeFinalizer returns list with x removed (least-blast-radius: other
// finalizers, incl. any added after the snapshot, are preserved).
func removeFinalizer(list []string, x string) []string {
	out := make([]string, 0, len(list))
	for _, s := range list {
		if s != x {
			out = append(out, s)
		}
	}
	return out
}
