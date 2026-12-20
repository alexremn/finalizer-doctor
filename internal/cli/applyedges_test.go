package cli

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/alexremn/finalizer-doctor/internal/cluster/clustertest"
)

// namespaceHeldBy is the stuck namespace "demo" held by the given finalizers.
func namespaceHeldBy(metadata, spec []string) unstructured.Unstructured {
	ns := stuckNamespace()
	ns.SetFinalizers(metadata)
	specs := make([]any, 0, len(spec))
	for _, s := range spec {
		specs = append(specs, s)
	}
	_ = unstructured.SetNestedSlice(ns.Object, specs, "spec", "finalizers")
	return ns
}

func applyShown(t *testing.T, newFake func() *clustertest.Fake, o Options) (*clustertest.Fake, string, int) {
	t.Helper()
	shown, _ := run(t, newFake(), o)
	o.Apply, o.Confirm = true, digestIn(t, shown)
	f := newFake()
	out, code := run(t, f, o)
	return f, out, code
}

func TestApplyRemovesANamespaceSpecFinalizerThroughFinalize(t *testing.T) {
	f, out, code := applyShown(t, func() *clustertest.Fake {
		return &clustertest.Fake{GetFn: getOnly(namespaceHeldBy(nil, []string{"example.com/cleanup"})), APIServiceObjs: []unstructured.Unstructured{deadAPIService()}}
	}, Options{Target: "ns/demo"})
	require.Equal(t, 0, code, out)
	assert.Equal(t, []string{"FinalizeNamespace demo rv=1"}, f.Mutations)
}

func TestNamespaceMetadataClearNeedsPatchNotFinalize(t *testing.T) {
	f, out, code := applyShown(t, func() *clustertest.Fake {
		return &clustertest.Fake{
			GetFn:          getOnly(namespaceHeldBy([]string{"example.com/cleanup"}, nil)),
			APIServiceObjs: []unstructured.Unstructured{deadAPIService()},
			Allowed:        map[string]bool{clustertest.AllowKey("get", "namespaces", ""): true, clustertest.AllowKey("patch", "namespaces", ""): true},
		}
	}, Options{Target: "ns/demo"})
	require.Equal(t, 0, code, out)
	assert.Equal(t, []string{"PatchFinalizers namespaces//demo rv=1"}, f.Mutations)
}

func TestApplyChecksPermissionForEveryStepBeforeChangingAnything(t *testing.T) {
	newFake := func() *clustertest.Fake {
		f := familyFake(ownedBy("child", "parent"))
		f.Allowed = map[string]bool{clustertest.AllowKey("get", "widgets", ""): true, clustertest.AllowKey("patch", "widgets", ""): true}
		return f
	}
	shown, _ := run(t, newFake(), widgetOpts)
	o := widgetOpts
	o.Apply, o.Confirm = true, digestIn(t, shown)
	f := newFake()
	_, code, err := Run(t.Context(), f, o)
	assert.Equal(t, 1, code)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `"delete" on configmaps`)
	assert.Empty(t, f.Mutations)
}
