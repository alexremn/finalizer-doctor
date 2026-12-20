package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/alexremn/finalizer-doctor/internal/cluster/clustertest"
	"github.com/alexremn/finalizer-doctor/internal/discover"
)

var (
	now        = time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	widgetsGVR = schema.GroupVersionResource{Group: "example.com", Version: "v1", Resource: "widgets"}
	secretsGVR = schema.GroupVersionResource{Version: "v1", Resource: "secrets"}
)

// widgetDeleted is a stuck widget whose deletion started ago before now.
func widgetDeleted(ns, name string, ago time.Duration) unstructured.Unstructured {
	cr := stuckCR()
	cr.SetNamespace(ns)
	cr.SetName(name)
	cr.SetDeletionTimestamp(&metav1.Time{Time: now.Add(-ago)})
	return cr
}

// scanned lists the given widgets, and secrets (empty), to a cluster-wide scan.
func scanned(widgets ...unstructured.Unstructured) *clustertest.Fake {
	byName := map[string]unstructured.Unstructured{}
	for _, w := range widgets {
		byName[w.GetName()] = w
	}
	return &clustertest.Fake{
		APIServiceObjs: []unstructured.Unstructured{deadAPIService()},
		Preferred: []*metav1.APIResourceList{
			{GroupVersion: "example.com/v1", APIResources: []metav1.APIResource{{Name: "widgets", Namespaced: true, Verbs: metav1.Verbs{"list"}}}},
			{GroupVersion: "v1", APIResources: []metav1.APIResource{{Name: "secrets", Namespaced: true, Verbs: metav1.Verbs{"list"}}}},
		},
		Lists: map[string]*unstructured.UnstructuredList{clustertest.ListKey(widgetsGVR, ""): {Items: widgets}},
		GetFn: func(_ context.Context, _ schema.GroupVersionResource, _, name string) (*unstructured.Unstructured, error) {
			w := byName[name]
			return w.DeepCopy(), nil
		},
	}
}

func TestAllNamesEveryObjectAndHowLongItHasBeenDeleting(t *testing.T) {
	f := scanned(widgetDeleted("team-a", "w1", 5*time.Hour), widgetDeleted("team-b", "w2", 72*time.Hour))
	out, code := run(t, f, Options{All: true, Now: now})
	assert.Equal(t, 2, code)
	assert.Contains(t, out, "widgets.example.com/w1 -n team-a (deleting for 5h)\n")
	assert.Contains(t, out, "widgets.example.com/w2 -n team-b (deleting for 3d)\n")
}

func TestJSONNamesEachTargetAndHowToApply(t *testing.T) {
	f := scanned(widgetDeleted("team-a", "w1", time.Hour))
	out, code := run(t, f, Options{All: true, Output: "json", Now: now})
	require.Equal(t, 2, code)
	var doc struct {
		Targets []struct {
			Target            string    `json:"target"`
			DeletionTimestamp time.Time `json:"deletionTimestamp"`
			State             string    `json:"state"`
			Confirm           string    `json:"confirm"`
			ApplyCommand      string    `json:"applyCommand"`
			Verdicts          []struct {
				Finalizer string `json:"finalizer"`
				State     string `json:"state"`
			} `json:"verdicts"`
		} `json:"targets"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &doc), out)
	require.Len(t, doc.Targets, 1)
	tg := doc.Targets[0]
	assert.Equal(t, "widgets.example.com/w1 -n team-a", tg.Target)
	assert.True(t, now.Add(-time.Hour).Equal(tg.DeletionTimestamp))
	assert.Equal(t, "DEAD", tg.State)
	assert.Regexp(t, `^[0-9a-f]{12}$`, tg.Confirm)
	assert.Equal(t, "kubectl finalizer-doctor widgets.example.com/w1 -n team-a --apply --confirm="+tg.Confirm, tg.ApplyCommand)
	require.Len(t, tg.Verdicts, 1)
	assert.Equal(t, "DEAD", tg.Verdicts[0].State)
}

func TestAllThatCouldNotListEverythingIsNotAllClear(t *testing.T) {
	forbidden := map[string]error{"List " + clustertest.ListKey(secretsGVR, ""): assert.AnError}

	f := scanned()
	f.Errs = forbidden
	var warn bytes.Buffer
	out, code := run(t, f, Options{All: true, Now: now, Warn: &warn})
	assert.Equal(t, 1, code, "nothing found, but not everything was looked at")
	assert.Contains(t, out, "no stuck resources found in what could be listed")
	assert.Contains(t, warn.String(), "could not list secrets")

	f = scanned(widgetDeleted("team-a", "w1", time.Hour))
	f.Errs = forbidden
	warn.Reset()
	_, code = run(t, f, Options{All: true, Now: now, Warn: &warn})
	assert.Equal(t, 2, code)
	assert.Contains(t, warn.String(), "could not list secrets")
}

func TestAllSkipsDeletionsYoungerThanMinAge(t *testing.T) {
	f := scanned(widgetDeleted("team-a", "w1", 10*time.Second))
	out, code := run(t, f, Options{All: true, Now: now, MinAge: 5 * time.Minute})
	assert.Equal(t, 0, code)
	assert.Equal(t, "no stuck resources found\n", out)

	_, code = run(t, f, Options{All: true, Now: now})
	assert.Equal(t, 2, code)

	var c int
	assert.Equal(t, "5m0s", newRootCmd(&c).Flags().Lookup("min-age").DefValue)
}

func TestNamespaceDefaultsToTheKubeconfigContext(t *testing.T) {
	dir := t.TempDir()
	kubeconfig := `apiVersion: v1
kind: Config
clusters: [{name: c, cluster: {server: "https://127.0.0.1:1"}}]
users: [{name: u, user: {token: t}}]
contexts:
- {name: with-ns, context: {cluster: c, user: u, namespace: team-x}}
- {name: without, context: {cluster: c, user: u}}
current-context: with-ns
`
	path := filepath.Join(dir, "config")
	require.NoError(t, os.WriteFile(path, []byte(kubeconfig), 0o600))
	for ctx, want := range map[string]string{"": "team-x", "without": "default"} {
		_, ns, err := restConfig(path, ctx, time.Second, "", nil)
		require.NoError(t, err)
		assert.Equal(t, want, ns, "context %q", ctx)
	}
}

func TestImpersonationIsPassedToTheAPIServer(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	require.NoError(t, os.WriteFile(path, []byte(`apiVersion: v1
kind: Config
clusters: [{name: c, cluster: {server: "https://127.0.0.1:1"}}]
users: [{name: u, user: {token: t}}]
contexts: [{name: x, context: {cluster: c, user: u}}]
current-context: x
`), 0o600))
	cfg, _, err := restConfig(path, "", time.Second, "jane", []string{"ops", "sre"})
	require.NoError(t, err)
	assert.Equal(t, "jane", cfg.Impersonate.UserName)
	assert.Equal(t, []string{"ops", "sre"}, cfg.Impersonate.Groups)

	_, _, err = restConfig(path, "", time.Second, "", []string{"ops"})
	var inv *InvalidInvocation
	assert.ErrorAs(t, err, &inv, "--as-group without --as")
}

func TestShortFlagsAndCompletion(t *testing.T) {
	var code int
	root := newRootCmd(&code)
	assert.Equal(t, "o", root.Flags().Lookup("output").Shorthand)
	for _, f := range []string{"as", "as-group"} {
		assert.NotNil(t, root.Flags().Lookup(f), f)
	}
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs([]string{"__complete", "ns/x", "--output", ""})
	require.NoError(t, root.Execute())
	assert.Contains(t, out.String(), "human\njson\n")
}

func TestClusterScopedTargetIgnoresTheNamespace(t *testing.T) {
	f := &clustertest.Fake{Preferred: []*metav1.APIResourceList{{
		GroupVersion: "v1",
		APIResources: []metav1.APIResource{{Name: "persistentvolumes", ShortNames: []string{"pv"}, Kind: "PersistentVolume"}},
	}}}
	ref, err := resolveGVR(context.Background(), f, discover.Target{Resource: "pv", Namespace: "team-a", Name: "pv1"}, "")
	require.NoError(t, err)
	assert.Empty(t, ref.Namespace)
}

// When discovery does not list the resource (its API server is down), its scope
// is unknown: only an explicit -n may put it in a namespace.
func TestContextNamespaceIsNotGuessedOntoAnUndiscoveredResource(t *testing.T) {
	ref, err := resolveGVR(context.Background(), &clustertest.Fake{}, discover.Target{Group: "example.com", Resource: "clusterwidgets", Name: "x"}, "team-x")
	require.NoError(t, err)
	assert.Empty(t, ref.Namespace)

	f := &clustertest.Fake{Preferred: []*metav1.APIResourceList{{GroupVersion: "example.com/v1", APIResources: []metav1.APIResource{{Name: "widgets", Namespaced: true}}}}}
	ref, err = resolveGVR(context.Background(), f, discover.Target{Group: "example.com", Resource: "widgets", Name: "x"}, "team-x")
	require.NoError(t, err)
	assert.Equal(t, "team-x", ref.Namespace, "a namespaced kind gets the context's namespace")
}

func TestIncompleteScanInJSONSaysWhatWasNotListed(t *testing.T) {
	f := scanned()
	f.Errs = map[string]error{"List " + clustertest.ListKey(secretsGVR, ""): assert.AnError}
	out, code := run(t, f, Options{All: true, Output: "json", Now: now})
	assert.Equal(t, 1, code)
	var doc struct {
		Targets  []any    `json:"targets"`
		Unlisted []string `json:"unlisted"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &doc), out)
	assert.Empty(t, doc.Targets)
	assert.Equal(t, []string{"secrets"}, doc.Unlisted)
}

func TestNamespaceWhoseContentsCannotBeListedSaysSo(t *testing.T) {
	f := &clustertest.Fake{GetFn: getOnly(stuckNamespace()), Errs: map[string]error{"ServerPreferredResources": assert.AnError}}
	var warn bytes.Buffer
	_, _ = run(t, f, Options{Target: "ns/demo", Now: now, Warn: &warn})
	assert.Contains(t, warn.String(), "could not list the objects in namespace demo")
}
