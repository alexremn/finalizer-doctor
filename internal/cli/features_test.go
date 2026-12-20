package cli

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/alexremn/finalizer-doctor/internal/cluster/clustertest"
)

func TestBuiltInFinalizerSaysWhatItWaitsFor(t *testing.T) {
	cr := stuckCR()
	cr.SetFinalizers([]string{"kubernetes.io/pvc-protection"})
	out, _ := run(t, &clustertest.Fake{GetFn: getOnly(cr)}, widgetOpts)
	assert.Contains(t, out, "try first:        find the pods that still mount this claim")
}

func TestStuckNamespaceListsTheStuckObjectsInsideIt(t *testing.T) {
	stuck := stuckCR()
	stuck.SetNamespace("demo")
	stuck.SetName("w9")
	fine := unstructured.Unstructured{Object: map[string]any{}}
	fine.SetNamespace("demo")
	fine.SetName("w8")
	f := &clustertest.Fake{
		GetFn: getOnly(stuckNamespace()),
		Preferred: []*metav1.APIResourceList{{GroupVersion: "example.com/v1", APIResources: []metav1.APIResource{
			{Name: "widgets", Namespaced: true, Verbs: metav1.Verbs{"list"}}}}},
		Lists: map[string]*unstructured.UnstructuredList{clustertest.ListKey(widgetsGVR, "demo"): {Items: []unstructured.Unstructured{stuck, fine}}},
	}
	out, _ := run(t, f, Options{Target: "ns/demo", Now: now})
	assert.Contains(t, out, "  stuck inside:     widgets.example.com/w9 -n demo\n")
	assert.NotContains(t, out, "w8")

	out, _ = run(t, f, Options{Target: "ns/demo", Output: "json", Now: now})
	var doc struct {
		Targets []struct {
			StuckInside []string `json:"stuckInside"`
		} `json:"targets"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &doc), out)
	assert.Equal(t, []string{"widgets.example.com/w9 -n demo"}, doc.Targets[0].StuckInside)
}

// afterApply serves the stuck widget until the first change, then after.
func afterApply(after func() (*unstructured.Unstructured, error)) func() *clustertest.Fake {
	return func() *clustertest.Fake {
		f := &clustertest.Fake{APIServiceObjs: []unstructured.Unstructured{deadAPIService()}}
		f.GetFn = func(ctx context.Context, gvr schema.GroupVersionResource, ns, name string) (*unstructured.Unstructured, error) {
			if len(f.Mutations) > 0 {
				return after()
			}
			cr := stuckCR()
			return &cr, nil
		}
		return f
	}
}

func TestApplyReportsWhetherTheObjectIsGone(t *testing.T) {
	gone := afterApply(func() (*unstructured.Unstructured, error) {
		return notFound(context.Background(), widgetsGVR, "team-a", "w1")
	})
	_, out, code := applyShown(t, gone, widgetOpts)
	require.Equal(t, 0, code, out)
	assert.Contains(t, out, "result: widgets.example.com/w1 -n team-a is gone\n")

	held := afterApply(func() (*unstructured.Unstructured, error) {
		cr := stuckCR()
		cr.SetFinalizers([]string{"other.io/hold"})
		return &cr, nil
	})
	_, out, code = applyShown(t, held, widgetOpts)
	require.Equal(t, 0, code, out)
	assert.Contains(t, out, "result: widgets.example.com/w1 -n team-a is still deleting, held by other.io/hold\n")
}
