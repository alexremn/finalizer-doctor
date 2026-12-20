package cli

import (
	"context"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"

	"github.com/alexremn/finalizer-doctor/internal/cluster"
	"github.com/alexremn/finalizer-doctor/internal/cluster/clustertest"
)

var widgetOpts = Options{Target: "widgets.example.com/w1", Namespace: "team-a"}

// unavailableAPI is an aggregated APIService backed by kube-system/<group>.
func unavailableAPI(group, reason string) unstructured.Unstructured {
	as := unstructured.Unstructured{Object: map[string]any{
		"spec":   map[string]any{"group": group, "service": map[string]any{"name": group, "namespace": "kube-system"}},
		"status": map[string]any{"conditions": []any{map[string]any{"type": "Available", "status": "False", "reason": reason}}},
	}}
	as.SetName("v1." + group)
	return as
}

func service(name string) unstructured.Unstructured {
	s := unstructured.Unstructured{Object: map[string]any{}}
	s.SetNamespace("kube-system")
	s.SetName(name)
	return s
}

func stuckNamespace() unstructured.Unstructured {
	ns := unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{"name": "demo", "resourceVersion": "1"},
		"spec":     map[string]any{"finalizers": []any{"kubernetes"}},
		"status":   map[string]any{"conditions": []any{map[string]any{"type": "NamespaceDeletionDiscoveryFailure", "status": "True"}}},
	}}
	ns.SetDeletionTimestamp(asMetaTime())
	return ns
}

func getOnly(u unstructured.Unstructured) func(context.Context, schema.GroupVersionResource, string, string) (*unstructured.Unstructured, error) {
	return func(context.Context, schema.GroupVersionResource, string, string) (*unstructured.Unstructured, error) {
		return u.DeepCopy(), nil
	}
}

// run returns the output and exit code of one invocation that must not error.
func run(t *testing.T, f cluster.Client, o Options) (string, int) {
	t.Helper()
	out, code, err := Run(context.Background(), f, o)
	require.NoError(t, err)
	return out, code
}

func TestAPIServerWhoseServiceStillExistsIsNeverDead(t *testing.T) {
	// Scaled to zero, starting up or failing its health check: it may come back,
	// together with everything it stored.
	for _, reason := range []string{"MissingEndpoints", "FailedDiscoveryCheck", "ServiceNotFound"} {
		ns := &clustertest.Fake{GetFn: getOnly(stuckNamespace()), APIServiceObjs: []unstructured.Unstructured{unavailableAPI("a.io", reason)}, ServiceObjs: []unstructured.Unstructured{service("a.io")}}
		out, _ := run(t, ns, Options{Target: "ns/demo"})
		assert.Contains(t, out, "SLOW", reason)
		assert.NotContains(t, out, "to apply:", reason)

		cr := &clustertest.Fake{GetFn: getOnly(stuckCR()), APIServiceObjs: []unstructured.Unstructured{unavailableAPI("example.com", reason)}, ServiceObjs: []unstructured.Unstructured{service("example.com")}}
		out, _ = run(t, cr, widgetOpts)
		assert.Contains(t, out, "SLOW", reason)
		assert.NotContains(t, out, "to apply:", reason)
	}
}

func TestUnreadableServicesVetoDead(t *testing.T) {
	denied := map[string]error{"Services": assert.AnError}
	for target, f := range map[string]*clustertest.Fake{
		"ns/demo":                {Errs: denied, GetFn: getOnly(stuckNamespace()), APIServiceObjs: []unstructured.Unstructured{unavailableAPI("a.io", "ServiceNotFound")}},
		"widgets.example.com/w1": {Errs: denied, GetFn: getOnly(stuckCR()), APIServiceObjs: []unstructured.Unstructured{deadAPIService()}},
	} {
		out, _ := run(t, f, Options{Target: target})
		assert.Contains(t, out, "verdict:          UNKNOWN", target)
		assert.NotContains(t, out, "to apply:", target)
	}
}

func TestEveryUnavailableAPIServiceMustBeProvenGone(t *testing.T) {
	gone := unavailableAPI("gone.io", "ServiceNotFound")
	withCRD := unavailableAPI("crd.io", "ServiceNotFound")
	mayReturn := unavailableAPI("slow.io", "MissingEndpoints")
	crd := unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"group": "crd.io"}}}
	for want, other := range map[string]unstructured.Unstructured{"UNKNOWN": withCRD, "SLOW": mayReturn} {
		for _, order := range [][]unstructured.Unstructured{{gone, other}, {other, gone}} {
			f := &clustertest.Fake{GetFn: getOnly(stuckNamespace()), APIServiceObjs: order, CRDObjs: []unstructured.Unstructured{crd}, ServiceObjs: []unstructured.Unstructured{service("slow.io")}}
			out, _ := run(t, f, Options{Target: "ns/demo"})
			assert.Contains(t, out, "verdict:          "+want, "%s, with %s listed first", other.GetName(), order[0].GetName())
		}
	}
}

func TestGroupServedByAnotherAvailableVersionIsNotDead(t *testing.T) {
	alive := unavailableAPI("example.com", "Passed")
	require.NoError(t, unstructured.SetNestedSlice(alive.Object, []any{map[string]any{"type": "Available", "status": "True"}}, "status", "conditions"))
	f := &clustertest.Fake{GetFn: getOnly(stuckCR()), APIServiceObjs: []unstructured.Unstructured{deadAPIService(), alive}}
	out, _ := run(t, f, widgetOpts)
	assert.NotContains(t, out, "to apply:")
}

func TestNamespaceVerdictSuggestsDeletingTheStaleAPIServiceFirst(t *testing.T) {
	f := &clustertest.Fake{GetFn: getOnly(stuckNamespace()), APIServiceObjs: []unstructured.Unstructured{unavailableAPI("a.io", "ServiceNotFound")}}
	out, _ := run(t, f, Options{Target: "ns/demo"})
	assert.Contains(t, out, "kubectl delete apiservice v1.a.io")
	out, _ = run(t, f, Options{Target: "ns/demo", Output: "json"})
	assert.Contains(t, out, "kubectl delete apiservice v1.a.io")
}

func TestFinalizerThatOnlyResemblesAGroupIsNotDead(t *testing.T) {
	cr := stuckCR()
	cr.SetFinalizers([]string{"unrelated-team.example.com/hold"})
	f := &clustertest.Fake{GetFn: getOnly(cr), APIServiceObjs: []unstructured.Unstructured{deadAPIService()}}
	out, _ := run(t, f, widgetOpts)
	assert.Contains(t, out, "verdict:          UNKNOWN")
	assert.NotContains(t, out, "to apply:")
}

func TestExactGroupWinsOverAParentGroup(t *testing.T) {
	cr := stuckCR()
	cr.SetFinalizers([]string{"sub.example.com/hold"})
	f := &clustertest.Fake{GetFn: getOnly(cr), APIServiceObjs: []unstructured.Unstructured{deadAPIService(), unavailableAPI("sub.example.com", "ServiceNotFound")}}
	out, _ := run(t, f, widgetOpts)
	assert.Contains(t, out, "APIService group sub.example.com")
	assert.Contains(t, out, "verdict:          DEAD")
}

// familyFake holds the stuck widget w1 (UID "parent") and the given children.
func familyFake(children ...unstructured.Unstructured) *clustertest.Fake {
	parent := widgetCR()
	parent.SetUID("parent")
	byName := map[string]unstructured.Unstructured{"w1": parent}
	for _, c := range children {
		byName[c.GetName()] = c
	}
	cmGVR := schema.GroupVersionResource{Version: "v1", Resource: "configmaps"}
	return &clustertest.Fake{
		APIServiceObjs: []unstructured.Unstructured{deadAPIService()},
		Preferred: []*metav1.APIResourceList{{GroupVersion: "v1", APIResources: []metav1.APIResource{
			{Name: "configmaps", Namespaced: true, Kind: "ConfigMap", Verbs: metav1.Verbs{"list"}}}}},
		Lists: map[string]*unstructured.UnstructuredList{clustertest.ListKey(cmGVR, "team-a"): {Items: children}},
		GetFn: func(_ context.Context, _ schema.GroupVersionResource, _, name string) (*unstructured.Unstructured, error) {
			u := byName[name]
			return u.DeepCopy(), nil
		},
	}
}

func ownedBy(name string, owners ...types.UID) unstructured.Unstructured {
	cm := childConfigMap()
	cm.SetName(name)
	var refs []metav1.OwnerReference
	for _, uid := range owners {
		refs = append(refs, metav1.OwnerReference{APIVersion: "example.com/v1", Kind: "Widget", Name: "w1", UID: uid})
	}
	cm.SetOwnerReferences(refs)
	return cm
}

var confirmRE = regexp.MustCompile(`--confirm=([0-9a-f]{12})\n`)

func digestIn(t *testing.T, out string) string {
	t.Helper()
	m := confirmRE.FindStringSubmatch(out)
	require.NotNil(t, m, out)
	return m[1]
}

func TestDryRunShowsEveryObjectApplyWouldDelete(t *testing.T) {
	out, _ := run(t, familyFake(ownedBy("child", "parent")), widgetOpts)
	assert.Contains(t, out, "team-a/configmaps/child")
	o := widgetOpts
	o.Output = "json"
	out, _ = run(t, familyFake(ownedBy("child", "parent")), o)
	assert.Contains(t, out, `"Name": "child"`)
}

func TestConfirmationCoversTheObjectsToDelete(t *testing.T) {
	shown, _ := run(t, familyFake(ownedBy("child", "parent")), widgetOpts)
	o := widgetOpts
	o.Apply, o.Confirm = true, digestIn(t, shown)

	f := familyFake(ownedBy("child", "parent"), ownedBy("appeared-later", "parent"))
	out, code := run(t, f, o)
	assert.Equal(t, 3, code, out)
	assert.Empty(t, f.Mutations)

	f = familyFake(ownedBy("child", "parent"))
	out, code = run(t, f, o)
	assert.Equal(t, 0, code, out)
	assert.Len(t, f.Mutations, 2)
}

func TestApplyKeepsChildrenItDoesNotSolelyOwn(t *testing.T) {
	children := []unstructured.Unstructured{ownedBy("shared", "parent", "live-owner"), ownedBy("older-namesake", "previous-w1")}
	shown, _ := run(t, familyFake(children...), widgetOpts)
	o := widgetOpts
	o.Apply, o.Confirm = true, digestIn(t, shown)
	f := familyFake(children...)
	_, code := run(t, f, o)
	assert.Equal(t, 0, code)
	require.Len(t, f.Mutations, 1, "only the finalizer clear")
	assert.Contains(t, f.Mutations[0], "PatchFinalizers")
}

func TestApplyStopsWhenAChildGainsAnotherOwner(t *testing.T) {
	shown, _ := run(t, familyFake(ownedBy("child", "parent")), widgetOpts)
	o := widgetOpts
	o.Apply, o.Confirm = true, digestIn(t, shown)
	f := familyFake(ownedBy("child", "parent"))
	get := f.GetFn
	f.GetFn = func(ctx context.Context, gvr schema.GroupVersionResource, ns, name string) (*unstructured.Unstructured, error) {
		if name == "child" { // adopted after the scan listed it
			c := ownedBy("child", "parent", "live-owner")
			return &c, nil
		}
		return get(ctx, gvr, ns, name)
	}
	_, code := run(t, f, o)
	assert.Equal(t, 3, code)
	assert.Empty(t, f.Mutations)
}

func TestWebhookWhoseServiceWasDeletedBlocks(t *testing.T) {
	f := familyFake(ownedBy("child", "parent"))
	f.ValidatingObjs = []unstructured.Unstructured{failWebhookConfig()} // no Service, no EndpointSlice
	out, _ := run(t, f, widgetOpts)
	assert.Contains(t, out, "blocked: ")
	assert.NotContains(t, out, "to apply:")
}

func TestApplyChangesNothingWhenTheServerWouldRejectTheClear(t *testing.T) {
	// For example an admission rule this tool cannot evaluate itself.
	shown, _ := run(t, familyFake(ownedBy("child", "parent")), widgetOpts)
	o := widgetOpts
	o.Apply, o.Confirm = true, digestIn(t, shown)
	f := familyFake(ownedBy("child", "parent"))
	f.Errs = map[string]error{"PatchFinalizers": assert.AnError}
	_, code := run(t, f, o)
	assert.Equal(t, 3, code)
	assert.Empty(t, f.Mutations, "the child must not be deleted if the parent cannot be cleared")
}

func TestTypedNameAuthorizesOnlyThePlanItWasShown(t *testing.T) {
	f := familyFake(ownedBy("child", "parent"))
	o := widgetOpts
	o.Apply = true
	var shown string
	o.Prompt = func(s string) string { shown = s; return "w1" }
	_, code := run(t, f, o)
	assert.Equal(t, 0, code)
	assert.Contains(t, shown, "team-a/configmaps/child")
	assert.Len(t, f.Mutations, 2)

	f = familyFake(ownedBy("child", "parent"))
	o.Prompt = func(string) string { return "something-else" }
	_, code = run(t, f, o)
	assert.Equal(t, 3, code)
	assert.Empty(t, f.Mutations)
}

func TestConfirmInATerminalIsCheckedWithoutAPrompt(t *testing.T) {
	shown, _ := run(t, deadCRFake(), widgetOpts)
	for digest, wantCode := range map[string]int{digestIn(t, shown): 0, "000000000000": 3} {
		o := widgetOpts
		o.Apply, o.Confirm = true, digest
		o.Prompt = func(string) string { t.Error("must not prompt when --confirm is given"); return "w1" }
		_, code := run(t, deadCRFake(), o)
		assert.Equal(t, wantCode, code, digest)
	}
}

func TestRefusalInATerminalShowsTheEvidenceWithoutAPrompt(t *testing.T) {
	cr := stuckCR()
	cr.SetFinalizers([]string{"mystery.io/x"})
	o := widgetOpts
	o.Apply = true
	o.Prompt = func(string) string { t.Error("must not prompt for a target it will refuse"); return "w1" }
	out, code := run(t, &clustertest.Fake{GetFn: getOnly(cr)}, o)
	assert.Equal(t, 3, code)
	assert.Contains(t, out, "verdict:          UNKNOWN")
	assert.Contains(t, out, "refused")
}

// A CRD proves nothing about its controller, whatever else serves the group.
func TestCRDOwnedFinalizerIsNeverDead(t *testing.T) {
	crd := unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"group": "example.com"}}}
	f := &clustertest.Fake{GetFn: getOnly(stuckCR()), APIServiceObjs: []unstructured.Unstructured{deadAPIService()}, CRDObjs: []unstructured.Unstructured{crd}}
	out, _ := run(t, f, widgetOpts)
	assert.Contains(t, out, "verdict:          UNKNOWN")
}

// undeletable rejects deleting one object, as missing RBAC or a webhook would.
type undeletable struct {
	*clustertest.Fake
	name string
}

func (u undeletable) Delete(ctx context.Context, gvr schema.GroupVersionResource, ns, name, rv string, dryRun bool) error {
	if name == u.name {
		return assert.AnError
	}
	return u.Fake.Delete(ctx, gvr, ns, name, rv, dryRun)
}

func TestApplyChangesNothingWhenOneChildCannotBeDeleted(t *testing.T) {
	children := []unstructured.Unstructured{ownedBy("first", "parent"), ownedBy("second", "parent")}
	shown, _ := run(t, familyFake(children...), widgetOpts)
	o := widgetOpts
	o.Apply, o.Confirm = true, digestIn(t, shown)
	f := familyFake(children...)
	_, code := run(t, undeletable{f, "second"}, o)
	assert.Equal(t, 3, code)
	assert.Empty(t, f.Mutations)
}

func TestApplyCarriesOnWhenAChildIsAlreadyGone(t *testing.T) {
	shown, _ := run(t, familyFake(ownedBy("child", "parent")), widgetOpts)
	o := widgetOpts
	o.Apply, o.Confirm = true, digestIn(t, shown)
	f := familyFake(ownedBy("child", "parent"))
	get := f.GetFn
	f.GetFn = func(ctx context.Context, gvr schema.GroupVersionResource, ns, name string) (*unstructured.Unstructured, error) {
		if name == "child" {
			return notFound(ctx, gvr, ns, name)
		}
		return get(ctx, gvr, ns, name)
	}
	out, code := run(t, f, o)
	assert.Equal(t, 0, code, out)
	require.Len(t, f.Mutations, 1)
	assert.Contains(t, f.Mutations[0], "PatchFinalizers")
}

func TestApplyRefusesATargetRecreatedAfterItWasShown(t *testing.T) {
	cr := widgetCR()
	f := &clustertest.Fake{APIServiceObjs: []unstructured.Unstructured{deadAPIService()}}
	f.GetFn = func(context.Context, schema.GroupVersionResource, string, string) (*unstructured.Unstructured, error) {
		return cr.DeepCopy(), nil
	}
	o := widgetOpts
	o.Apply = true
	o.Prompt = func(string) string { cr.SetUID("another-object"); return "w1" }
	_, code := run(t, f, o)
	assert.Equal(t, 3, code)
	assert.Empty(t, f.Mutations)
}
