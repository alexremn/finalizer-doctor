package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/alexremn/finalizer-doctor/internal/cluster/clustertest"
)

func failWebhookConfig() unstructured.Unstructured {
	return unstructured.Unstructured{Object: map[string]any{
		"webhooks": []any{map[string]any{
			"name":          "v.example.com",
			"failurePolicy": "Fail",
			"rules": []any{map[string]any{
				"operations": []any{"UPDATE"},
				"apiGroups":  []any{"example.com"},
				"resources":  []any{"widgets"},
			}},
			"clientConfig": map[string]any{"service": map[string]any{"name": "hook", "namespace": "kube-system"}},
		}},
	}}
}

func notReadyEndpointSlice() unstructured.Unstructured {
	es := unstructured.Unstructured{Object: map[string]any{
		"endpoints": []any{map[string]any{"conditions": map[string]any{"ready": false}}},
	}}
	es.SetNamespace("kube-system")
	es.SetLabels(map[string]string{"kubernetes.io/service-name": "hook"})
	return es
}

func blockedFake() *clustertest.Fake {
	cr := stuckCR()
	f := &clustertest.Fake{
		APIServiceObjs: []unstructured.Unstructured{deadAPIService()},
		ValidatingObjs: []unstructured.Unstructured{failWebhookConfig()},
		EndpointObjs:   []unstructured.Unstructured{notReadyEndpointSlice()},
	}
	f.GetFn = func(context.Context, schema.GroupVersionResource, string, string) (*unstructured.Unstructured, error) {
		c := cr
		return &c, nil
	}
	return f
}

func TestRunDryRunShowsWebhookBlocked(t *testing.T) {
	out, code, err := Run(context.Background(), blockedFake(), Options{Target: "widgets.example.com/w1", Namespace: "team-a"})
	require.NoError(t, err)
	assert.Equal(t, 2, code)
	assert.Contains(t, out, "blocked")
	assert.NotContains(t, out, "to apply:", "no apply hint when blocked")
}

func TestRunApplyWebhookBlockedRefuses(t *testing.T) {
	out, code, err := Run(context.Background(), blockedFake(), Options{Target: "widgets.example.com/w1", Namespace: "team-a", Apply: true, Confirm: "anytoken0000"})
	require.NoError(t, err)
	assert.Equal(t, 3, code)
	assert.Contains(t, out, "refused")
	assert.Empty(t, blockedFake().Mutations)
}

// A webhook on namespaces does not see /finalize, a separate subresource.
func TestWebhookOnNamespacesDoesNotBlockFinalize(t *testing.T) {
	hook := failWebhookConfig()
	whs, _, _ := unstructured.NestedSlice(hook.Object, "webhooks")
	_ = unstructured.SetNestedSlice(whs[0].(map[string]any), []any{map[string]any{"operations": []any{"UPDATE"}, "apiGroups": []any{""}, "resources": []any{"namespaces"}}}, "rules")
	_ = unstructured.SetNestedSlice(hook.Object, whs, "webhooks")
	f := &clustertest.Fake{GetFn: getOnly(stuckNamespace()), APIServiceObjs: []unstructured.Unstructured{unavailableAPI("a.io", "ServiceNotFound")}, ValidatingObjs: []unstructured.Unstructured{hook}}
	out, _ := run(t, f, Options{Target: "ns/demo"})
	assert.Contains(t, out, "to apply:")
}

func TestWebhookLimitedToOtherNamespacesDoesNotBlock(t *testing.T) {
	for team, blocked := range map[string]bool{"a": true, "b": false} {
		hook := failWebhookConfig()
		whs, _, _ := unstructured.NestedSlice(hook.Object, "webhooks")
		whs[0].(map[string]any)["namespaceSelector"] = map[string]any{"matchLabels": map[string]any{"team": team}}
		_ = unstructured.SetNestedSlice(hook.Object, whs, "webhooks")
		ns := unstructured.Unstructured{Object: map[string]any{}}
		ns.SetName("team-a")
		ns.SetLabels(map[string]string{"team": "a"})
		cr := stuckCR()
		f := &clustertest.Fake{APIServiceObjs: []unstructured.Unstructured{deadAPIService()}, ValidatingObjs: []unstructured.Unstructured{hook}}
		f.GetFn = func(_ context.Context, gvr schema.GroupVersionResource, _, _ string) (*unstructured.Unstructured, error) {
			if gvr.Resource == "namespaces" {
				return ns.DeepCopy(), nil
			}
			return cr.DeepCopy(), nil
		}
		out, _ := run(t, f, widgetOpts)
		assert.Equal(t, blocked, strings.Contains(out, "blocked:"), "selector team=%s:\n%s", team, out)
	}
}

func TestWebhookOnNamespaceFinalizeBlocksTheNamespaceClear(t *testing.T) {
	hook := failWebhookConfig()
	whs, _, _ := unstructured.NestedSlice(hook.Object, "webhooks")
	_ = unstructured.SetNestedSlice(whs[0].(map[string]any), []any{map[string]any{"operations": []any{"UPDATE"}, "apiGroups": []any{""}, "resources": []any{"namespaces/finalize"}}}, "rules")
	_ = unstructured.SetNestedSlice(hook.Object, whs, "webhooks")
	f := &clustertest.Fake{GetFn: getOnly(stuckNamespace()), APIServiceObjs: []unstructured.Unstructured{unavailableAPI("a.io", "ServiceNotFound")}, ValidatingObjs: []unstructured.Unstructured{hook}}
	out, _ := run(t, f, Options{Target: "ns/demo"})
	assert.Contains(t, out, "blocked:")
	assert.NotContains(t, out, "to apply:")
}
