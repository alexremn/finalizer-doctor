package cli

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/alexremn/finalizer-doctor/internal/cluster/clustertest"
)

var claim = map[string]string{"example.com/cleanup": "ops/widget-controller"}

// uninstalled serves the stuck widget, the CRD that keeps its finalizer
// UNKNOWN, and answers for workloads with workload(resource, ns, name).
func uninstalled(workload func(resource, ns, name string) (*unstructured.Unstructured, error)) func() *clustertest.Fake {
	return func() *clustertest.Fake {
		crd := unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"group": "example.com"}}}
		return &clustertest.Fake{
			CRDObjs: []unstructured.Unstructured{crd},
			GetFn: func(_ context.Context, gvr schema.GroupVersionResource, ns, name string) (*unstructured.Unstructured, error) {
				if gvr.Group == "apps" {
					return workload(gvr.Resource, ns, name)
				}
				cr := stuckCR()
				return &cr, nil
			},
		}
	}
}

func gone(resource, _, name string) (*unstructured.Unstructured, error) {
	return nil, apierrors.NewNotFound(schema.GroupResource{Group: "apps", Resource: resource}, name)
}

func TestOwnerYouNamedThatIsGoneMakesTheFinalizerDead(t *testing.T) {
	out, _ := run(t, uninstalled(gone)(), Options{Target: widgetOpts.Target, Namespace: "team-a"})
	assert.Contains(t, out, "verdict:          UNKNOWN", "without a claim")

	o := Options{Target: widgetOpts.Target, Namespace: "team-a", Owners: claim}
	out, _ = run(t, uninstalled(gone)(), o)
	assert.Contains(t, out, "verdict:          DEAD")
	assert.Contains(t, out, "no Deployment, StatefulSet or DaemonSet ops/widget-controller exists")
	assert.Contains(t, out, "--owner example.com/cleanup=ops/widget-controller --apply --confirm=")

	f, out, code := applyShown(t, uninstalled(gone), o)
	require.Equal(t, 0, code, out)
	assert.Len(t, f.Mutations, 1)
}

func TestOwnerYouNamedThatStillRunsIsSlow(t *testing.T) {
	running := func(resource, ns, name string) (*unstructured.Unstructured, error) {
		if resource == "statefulsets" {
			return &unstructured.Unstructured{Object: map[string]any{}}, nil
		}
		return gone(resource, ns, name)
	}
	out, _ := run(t, uninstalled(running)(), Options{Target: widgetOpts.Target, Namespace: "team-a", Owners: claim})
	assert.Contains(t, out, "verdict:          SLOW")
	assert.NotContains(t, out, "to apply:")
}

func TestOwnerThatCannotBeCheckedIsUnknown(t *testing.T) {
	forbidden := func(resource, _, name string) (*unstructured.Unstructured, error) {
		return nil, apierrors.NewForbidden(schema.GroupResource{Group: "apps", Resource: resource}, name, assert.AnError)
	}
	out, _ := run(t, uninstalled(forbidden)(), Options{Target: widgetOpts.Target, Namespace: "team-a", Owners: claim})
	assert.Contains(t, out, "verdict:          UNKNOWN")
	assert.NotContains(t, out, "to apply:")
}

func TestConfirmationIsForTheOwnerYouNamed(t *testing.T) {
	o := Options{Target: widgetOpts.Target, Namespace: "team-a", Owners: claim}
	shown, _ := run(t, uninstalled(gone)(), o)
	o.Apply, o.Confirm = true, digestIn(t, shown)
	o.Owners = map[string]string{"example.com/cleanup": "ops/some-other-name"}
	f := uninstalled(gone)()
	_, code := run(t, f, o)
	assert.Equal(t, 3, code)
	assert.Empty(t, f.Mutations)
}

func TestOwnerMustNameAnUnattributedFinalizerOfTheTarget(t *testing.T) {
	for fin, f := range map[string]*clustertest.Fake{
		"other.io/x":          uninstalled(gone)(),                                                                        // not on the object
		"example.com/cleanup": {GetFn: getOnly(stuckCR()), APIServiceObjs: []unstructured.Unstructured{deadAPIService()}}, // attributed already
	} {
		_, code, err := Run(context.Background(), f, Options{Target: widgetOpts.Target, Namespace: "team-a", Owners: map[string]string{fin: "ops/x"}})
		assert.Equal(t, 1, code, fin)
		var inv *InvalidInvocation
		assert.ErrorAs(t, err, &inv, fin)
	}
}

func TestOwnerForATargetThatFinishedDeletingIsNotAnError(t *testing.T) {
	f := uninstalled(gone)()
	calls := 0
	get := f.GetFn
	f.GetFn = func(ctx context.Context, gvr schema.GroupVersionResource, ns, name string) (*unstructured.Unstructured, error) {
		if calls++; calls > 1 && gvr.Group != "apps" { // gone after the first read
			return notFound(ctx, gvr, ns, name)
		}
		return get(ctx, gvr, ns, name)
	}
	out, code := run(t, f, Options{Target: widgetOpts.Target, Namespace: "team-a", Owners: claim})
	assert.Equal(t, 0, code)
	assert.Equal(t, "no stuck resources found\n", out)
}

// A namespace that does not exist cannot be told apart from a typo in it.
func TestOwnerInANamespaceThatDoesNotExistIsUnknown(t *testing.T) {
	f := uninstalled(gone)()
	get := f.GetFn
	f.GetFn = func(ctx context.Context, gvr schema.GroupVersionResource, ns, name string) (*unstructured.Unstructured, error) {
		if gvr.Resource == "namespaces" && name == "ops" {
			return notFound(ctx, gvr, ns, name)
		}
		return get(ctx, gvr, ns, name)
	}
	out, _ := run(t, f, Options{Target: widgetOpts.Target, Namespace: "team-a", Owners: claim})
	assert.Contains(t, out, "verdict:          UNKNOWN")
	assert.Contains(t, out, "namespace ops does not exist")
}

func TestApplyCommandKeepsTheConnectionFlags(t *testing.T) {
	o := Options{Target: widgetOpts.Target, Namespace: "team-a", Owners: claim, ConnArgs: connArgs("/k/config", "staging", "dev", []string{"ops"})}
	out, _ := run(t, uninstalled(gone)(), o)
	assert.Contains(t, out, "--kubeconfig=/k/config --context=staging --as=dev --as-group=ops --owner ")
}
