package webhook

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/alexremn/finalizer-doctor/internal/model"
)

func whConfig(failurePolicy, group, resource, svcNS, svcName string) unstructured.Unstructured {
	wh := map[string]any{
		"name":          "v.example.com",
		"failurePolicy": failurePolicy,
		"rules": []any{map[string]any{
			"operations": []any{"UPDATE"},
			"apiGroups":  []any{group},
			"resources":  []any{resource},
		}},
		"clientConfig": map[string]any{"service": map[string]any{"name": svcName, "namespace": svcNS}},
	}
	cfg := unstructured.Unstructured{Object: map[string]any{"webhooks": []any{wh}}}
	return cfg
}

func endpointSlice(ns, svc string, ready bool) unstructured.Unstructured {
	es := unstructured.Unstructured{Object: map[string]any{
		"endpoints": []any{map[string]any{"conditions": map[string]any{"ready": ready}}},
	}}
	es.SetNamespace(ns)
	es.SetLabels(map[string]string{serviceNameLabel: svc})
	return es
}

func widgetRef() model.ResourceRef {
	return model.ResourceRef{GVR: schema.GroupVersionResource{Group: "example.com", Version: "v1", Resource: "widgets"}, Name: "w1"}
}

func TestBlocksWhenFailWebhookHasDeadBacking(t *testing.T) {
	snap := model.Snapshot{
		RawValidating:     []unstructured.Unstructured{whConfig("Fail", "example.com", "widgets", "kube-system", "hook")},
		RawEndpointSlices: []unstructured.Unstructured{endpointSlice("kube-system", "hook", false)},
		SourceStatus:      map[model.Source]model.ReadStatus{model.SourceEndpointSlices: model.ReadOK},
	}
	blocked, reason := Blocks(snap, model.StuckObject{Ref: widgetRef()}, "")
	assert.True(t, blocked)
	assert.Contains(t, reason, "dead service kube-system/hook")
}

func TestNoBlockWhenWebhookBackingReady(t *testing.T) {
	snap := model.Snapshot{
		RawValidating:     []unstructured.Unstructured{whConfig("Fail", "example.com", "widgets", "kube-system", "hook")},
		RawEndpointSlices: []unstructured.Unstructured{endpointSlice("kube-system", "hook", true)},
		SourceStatus:      map[model.Source]model.ReadStatus{model.SourceEndpointSlices: model.ReadOK},
	}
	blocked, _ := Blocks(snap, model.StuckObject{Ref: widgetRef()}, "")
	assert.False(t, blocked)
}

func TestNoBlockWhenFailurePolicyIgnore(t *testing.T) {
	snap := model.Snapshot{
		RawValidating:     []unstructured.Unstructured{whConfig("Ignore", "example.com", "widgets", "kube-system", "hook")},
		RawEndpointSlices: []unstructured.Unstructured{endpointSlice("kube-system", "hook", false)},
		SourceStatus:      map[model.Source]model.ReadStatus{model.SourceEndpointSlices: model.ReadOK},
	}
	blocked, _ := Blocks(snap, model.StuckObject{Ref: widgetRef()}, "")
	assert.False(t, blocked)
}

func TestNoBlockWhenRulesDoNotMatch(t *testing.T) {
	snap := model.Snapshot{
		RawValidating:     []unstructured.Unstructured{whConfig("Fail", "other.io", "things", "kube-system", "hook")},
		RawEndpointSlices: []unstructured.Unstructured{endpointSlice("kube-system", "hook", false)},
		SourceStatus:      map[model.Source]model.ReadStatus{model.SourceEndpointSlices: model.ReadOK},
	}
	blocked, _ := Blocks(snap, model.StuckObject{Ref: widgetRef()}, "")
	assert.False(t, blocked)
}

func TestWildcardRuleMatches(t *testing.T) {
	snap := model.Snapshot{
		RawMutating:       []unstructured.Unstructured{whConfig("Fail", "*", "*", "kube-system", "hook")},
		RawEndpointSlices: []unstructured.Unstructured{endpointSlice("kube-system", "hook", false)},
		SourceStatus:      map[model.Source]model.ReadStatus{model.SourceEndpointSlices: model.ReadOK},
	}
	blocked, _ := Blocks(snap, model.StuckObject{Ref: widgetRef()}, "")
	assert.True(t, blocked)
}

func TestNoBlockWhenEndpointsUnreadable(t *testing.T) {
	snap := model.Snapshot{
		RawValidating: []unstructured.Unstructured{whConfig("Fail", "example.com", "widgets", "kube-system", "hook")},
		SourceStatus:  map[model.Source]model.ReadStatus{model.SourceEndpointSlices: model.ReadUnreadable},
	}
	blocked, _ := Blocks(snap, model.StuckObject{Ref: widgetRef()}, "")
	assert.False(t, blocked, "indeterminate backing must not cause a false refusal")
}

// toDeletedService is a failurePolicy=Fail webhook with one rule whose Service
// no longer exists: it rejects every request it matches.
func toDeletedService(rule map[string]any, selectors map[string]any) model.Snapshot {
	wh := map[string]any{
		"name":         "v.example.com",
		"rules":        []any{rule},
		"clientConfig": map[string]any{"service": map[string]any{"name": "gone", "namespace": "kube-system"}},
	}
	for k, v := range selectors {
		wh[k] = v
	}
	return model.Snapshot{
		RawValidating: []unstructured.Unstructured{{Object: map[string]any{"webhooks": []any{wh}}}},
		SourceStatus:  map[model.Source]model.ReadStatus{model.SourceServices: model.ReadOK},
	}
}

func rule(ops, groups, resources []any, scope string) map[string]any {
	r := map[string]any{"operations": ops, "apiGroups": groups, "resources": resources}
	if scope != "" {
		r["scope"] = scope
	}
	return r
}

var (
	update    = []any{"UPDATE"}
	core      = []any{""}
	namespace = model.StuckObject{Ref: model.ResourceRef{GVR: schema.GroupVersionResource{Version: "v1", Resource: "namespaces"}, Name: "demo"}}
	widget    = model.StuckObject{Ref: model.ResourceRef{GVR: schema.GroupVersionResource{Group: "example.com", Version: "v1", Resource: "widgets"}, Namespace: "team-a", Name: "w1"}}
)

func TestRulesMatchTheWayTheAPIServerMatchesThem(t *testing.T) {
	for _, tc := range []struct {
		name        string
		rule        map[string]any
		obj         model.StuckObject
		subresource string
		blocks      bool
	}{
		{"*/* covers a resource", rule(update, []any{"*"}, []any{"*/*"}, ""), widget, "", true},
		{"*/* covers a subresource", rule(update, core, []any{"*/*"}, ""), namespace, "finalize", true},
		{"* covers a resource", rule(update, []any{"*"}, []any{"*"}, ""), widget, "", true},
		{"* leaves subresources out", rule(update, core, []any{"*"}, ""), namespace, "finalize", false},
		{"a resource leaves its subresources out", rule(update, core, []any{"namespaces"}, ""), namespace, "finalize", false},
		{"a resource covers itself", rule(update, core, []any{"namespaces"}, ""), namespace, "", true},
		{"a subresource covers only itself", rule(update, core, []any{"namespaces/finalize"}, ""), namespace, "", false},
		{"resource/subresource", rule(update, core, []any{"namespaces/finalize"}, ""), namespace, "finalize", true},
		{"resource/*", rule(update, core, []any{"namespaces/*"}, ""), namespace, "finalize", true},
		{"*/subresource", rule(update, core, []any{"*/finalize"}, ""), namespace, "finalize", true},
		{"any operation", rule([]any{"*"}, []any{"*"}, []any{"*"}, ""), widget, "", true},
		{"create only", rule([]any{"CREATE"}, []any{"*"}, []any{"*"}, ""), widget, "", false},
		{"Namespaced scope leaves a namespace out", rule(update, core, []any{"namespaces"}, "Namespaced"), namespace, "", false},
		{"Namespaced scope covers a namespaced object", rule(update, []any{"*"}, []any{"*"}, "Namespaced"), widget, "", true},
		{"Cluster scope leaves a namespaced object out", rule(update, []any{"*"}, []any{"*"}, "Cluster"), widget, "", false},
		{"Cluster scope covers a namespace", rule(update, core, []any{"namespaces"}, "Cluster"), namespace, "", true},
	} {
		blocked, _ := Blocks(toDeletedService(tc.rule, nil), tc.obj, tc.subresource)
		assert.Equal(t, tc.blocks, blocked, tc.name)
	}
}

func TestSelectorsLeaveOutWhatTheyDoNotSelect(t *testing.T) {
	all := rule(update, []any{"*"}, []any{"*"}, "")
	team := func(t string) map[string]any {
		return map[string]any{"matchLabels": map[string]any{"team": t}}
	}
	in := func(o model.StuckObject, labels, nsLabels map[string]string) model.StuckObject {
		o.Labels, o.NamespaceLabels = labels, nsLabels
		return o
	}
	node := model.StuckObject{Ref: model.ResourceRef{GVR: schema.GroupVersionResource{Version: "v1", Resource: "nodes"}, Name: "n1"}}
	for _, tc := range []struct {
		name      string
		selectors map[string]any
		obj       model.StuckObject
		blocks    bool
	}{
		{"namespace not selected", map[string]any{"namespaceSelector": team("a")}, in(widget, nil, map[string]string{"team": "b"}), false},
		{"namespace selected", map[string]any{"namespaceSelector": team("a")}, in(widget, nil, map[string]string{"team": "a"}), true},
		{"namespace labels unknown", map[string]any{"namespaceSelector": team("a")}, in(widget, nil, nil), true},
		{"a namespace is matched on its own labels", map[string]any{"namespaceSelector": team("a")}, in(namespace, map[string]string{"team": "b"}, nil), false},
		{"a cluster-scoped object ignores namespaceSelector", map[string]any{"namespaceSelector": team("a")}, node, true},
		{"object not selected", map[string]any{"objectSelector": team("a")}, in(widget, map[string]string{"team": "b"}, map[string]string{}), false},
		{"object selected", map[string]any{"objectSelector": team("a")}, in(widget, map[string]string{"team": "a"}, map[string]string{}), true},
		{"empty selector selects everything", map[string]any{"objectSelector": map[string]any{}}, widget, true},
		{"a selector that cannot be read selects everything", map[string]any{"objectSelector": map[string]any{"matchExpressions": []any{map[string]any{"key": "team", "operator": "Bogus"}}}}, widget, true},
	} {
		blocked, _ := Blocks(toDeletedService(all, tc.selectors), tc.obj, "")
		assert.Equal(t, tc.blocks, blocked, tc.name)
	}
}
