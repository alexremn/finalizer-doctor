package apply

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/alexremn/finalizer-doctor/internal/cluster/clustertest"
	"github.com/alexremn/finalizer-doctor/internal/model"
)

func nsRef() model.ResourceRef {
	return model.ResourceRef{GVR: schema.GroupVersionResource{Version: "v1", Resource: "namespaces"}, Name: "foo"}
}

func dead(rv string, meta, spec []string) ReverifyFunc {
	return func(model.ResourceRef) (ReverifyResult, error) {
		return ReverifyResult{State: model.StateDead, ResourceVersion: rv, MetadataFinalizers: meta, SpecFinalizers: spec}, nil
	}
}

func TestRemoveFinalizerKeepsOthers(t *testing.T) {
	assert.Equal(t, []string{"b"}, removeFinalizer([]string{"a", "b"}, "a"))
	assert.Equal(t, []string{}, removeFinalizer([]string{"a"}, "a"))
	assert.Equal(t, []string{"a", "b"}, removeFinalizer([]string{"a", "b"}, "missing"))
}

func TestExecuteRunsActionsInOrder(t *testing.T) {
	f := &clustertest.Fake{}
	plan := model.Plan{Actions: []model.Action{
		{Kind: model.ActionCleanOrphan, Target: model.ResourceRef{GVR: schema.GroupVersionResource{Version: "v1", Resource: "configmaps"}, Namespace: "foo", Name: "child"}},
		{Kind: model.ActionFinalizeNamespace, Target: nsRef(), Finalizer: "kubernetes"},
	}}

	res, err := Execute(context.Background(), f, plan, dead("100", nil, []string{"kubernetes"}))
	require.NoError(t, err)
	assert.Equal(t, 2, res.Completed)
	require.Len(t, f.Mutations, 2)
	assert.Contains(t, f.Mutations[0], "Delete")
	assert.Contains(t, f.Mutations[1], "FinalizeNamespace foo")
}

func TestExecuteAbortsWhenReverifyNoLongerDead(t *testing.T) {
	f := &clustertest.Fake{}
	plan := model.Plan{Actions: []model.Action{{Kind: model.ActionFinalizeNamespace, Target: nsRef(), Finalizer: "kubernetes"}}}
	reverify := func(model.ResourceRef) (ReverifyResult, error) { return ReverifyResult{State: model.StateSlow}, nil }

	_, err := Execute(context.Background(), f, plan, reverify)
	assert.ErrorIs(t, err, ErrReverifyChanged)
	assert.Empty(t, f.Mutations, "must not mutate when re-verify is no longer DEAD")
}

func TestExecuteStopsOnFirstError(t *testing.T) {
	f := &clustertest.Fake{Errs: map[string]error{"PatchFinalizers": assert.AnError}}
	plan := model.Plan{Actions: []model.Action{
		{Kind: model.ActionClearFinalizer, Target: model.ResourceRef{GVR: schema.GroupVersionResource{Version: "v1", Resource: "configmaps"}, Namespace: "foo", Name: "c"}, Finalizer: "op/x"},
	}}
	res, err := Execute(context.Background(), f, plan, dead("5", []string{"op/x"}, nil))
	require.Error(t, err)
	assert.Equal(t, 0, res.Completed)
}

// conflicting answers the first n real patches with 409 Conflict, as when
// somebody else writes the object between the re-read and the patch.
type conflicting struct {
	*clustertest.Fake
	n int
}

func (c *conflicting) PatchFinalizers(ctx context.Context, gvr schema.GroupVersionResource, ns, name string, fins []string, rv string, dryRun bool) error {
	if !dryRun && c.n > 0 {
		c.n--
		return apierrors.NewConflict(gvr.GroupResource(), name, assert.AnError)
	}
	return c.Fake.PatchFinalizers(ctx, gvr, ns, name, fins, rv, dryRun)
}

func clearPlan() model.Plan {
	return model.Plan{Actions: []model.Action{{Kind: model.ActionClearFinalizer, Target: nsRef(), Finalizer: "a"}}}
}

func TestExecuteRetriesAfterAConcurrentWrite(t *testing.T) {
	c := &conflicting{Fake: &clustertest.Fake{}, n: 1}
	res, err := Execute(context.Background(), c, clearPlan(), dead("7", []string{"a"}, nil))
	require.NoError(t, err)
	assert.Equal(t, 1, res.Completed)
	assert.Len(t, c.Mutations, 1)
}

func TestExecuteGivesUpWhenTheObjectKeepsChanging(t *testing.T) {
	c := &conflicting{Fake: &clustertest.Fake{}, n: 100}
	_, err := Execute(context.Background(), c, clearPlan(), dead("7", []string{"a"}, nil))
	require.Error(t, err)
	assert.Empty(t, c.Mutations)
}
