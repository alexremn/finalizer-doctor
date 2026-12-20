package snapshot

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/alexremn/finalizer-doctor/internal/cluster/clustertest"
	"github.com/alexremn/finalizer-doctor/internal/model"
)

func TestBuildMarksUnreadableSource(t *testing.T) {
	gvr := schema.GroupVersionResource{Version: "v1", Resource: "namespaces"}

	tgt := unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{"name": "foo", "resourceVersion": "7"},
		"spec":     map[string]any{"finalizers": []any{"kubernetes"}},
	}}
	ts := metav1.NewTime(time.Unix(1000, 0))
	tgt.SetDeletionTimestamp(&ts)
	tgt.SetFinalizers(nil)

	ref := model.ResourceRef{GVR: gvr, Name: "foo"}

	f := &clustertest.Fake{
		Gets: map[string]*unstructured.Unstructured{
			clustertest.GetKey(gvr, ref.Namespace, ref.Name): &tgt,
		},
		Errs: map[string]error{"Services": assert.AnError},
	}

	snap, err := Build(context.Background(), f, []model.ResourceRef{ref}, time.Unix(100, 0))
	require.NoError(t, err)
	require.Len(t, snap.Targets, 1)
	assert.Equal(t, []string{"kubernetes"}, snap.Targets[0].SpecFinalizers)
	assert.Equal(t, "7", snap.Targets[0].ResourceVersion)
	assert.False(t, snap.Readable(model.SourceServices), "errored source must be Unreadable")
	assert.True(t, snap.Readable(model.SourceAPIServices))
}

func TestBuildReadsTheLabelsOfEachTargetsNamespace(t *testing.T) {
	gvr := schema.GroupVersionResource{Group: "example.com", Version: "v1", Resource: "widgets"}
	labelled := unstructured.Unstructured{Object: map[string]any{}}
	labelled.SetLabels(map[string]string{"team": "a"})
	f := &clustertest.Fake{GetFn: func(_ context.Context, g schema.GroupVersionResource, _, name string) (*unstructured.Unstructured, error) {
		switch {
		case g.Resource != "namespaces":
			return &unstructured.Unstructured{Object: map[string]any{}}, nil
		case name == "labelled":
			return labelled.DeepCopy(), nil
		case name == "plain":
			return &unstructured.Unstructured{Object: map[string]any{}}, nil
		}
		return nil, assert.AnError
	}}
	refs := []model.ResourceRef{{GVR: gvr, Namespace: "labelled", Name: "w"}, {GVR: gvr, Namespace: "plain", Name: "w"}, {GVR: gvr, Namespace: "hidden", Name: "w"}}

	snap, err := Build(context.Background(), f, refs, time.Now())

	require.NoError(t, err)
	require.Len(t, snap.Targets, 3)
	assert.Equal(t, map[string]string{"team": "a"}, snap.Targets[0].NamespaceLabels)
	assert.Equal(t, map[string]string{}, snap.Targets[1].NamespaceLabels, "no labels")
	assert.Nil(t, snap.Targets[2].NamespaceLabels, "unreadable")
}
