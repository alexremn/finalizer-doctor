// Package discover resolves CLI targets and scans the cluster for stuck objects.
package discover

import (
	"context"
	"fmt"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/alexremn/finalizer-doctor/internal/cluster"
	"github.com/alexremn/finalizer-doctor/internal/model"
)

// Target is a partially-resolved reference parsed from the CLI. The resource is
// a discovery-time string (singular/plural/short); snapshot.Build resolves it to
// a GVR via discovery. "ns" is normalized to "namespaces".
type Target struct {
	Group     string
	Resource  string
	Namespace string
	Name      string
}

// ParseTarget parses "<resource>[.<group>]/<name>", with "ns" as an alias for
// "namespaces". defaultNS supplies the namespace for namespaced resources.
func ParseTarget(in, defaultNS string) (Target, error) {
	slash := strings.IndexByte(in, '/')
	if slash <= 0 || slash == len(in)-1 {
		return Target{}, fmt.Errorf("invalid target %q: want <resource>[.<group>]/<name>", in)
	}
	left, name := in[:slash], in[slash+1:]
	if name == "" {
		return Target{}, fmt.Errorf("invalid target %q: empty name", in)
	}

	res, group := left, ""
	if dot := strings.IndexByte(left, '.'); dot >= 0 {
		res, group = left[:dot], left[dot+1:]
	}
	if res == "ns" {
		res = "namespaces"
	}

	t := Target{Group: group, Resource: res, Name: name}
	if res != "namespaces" { // namespaces are cluster-scoped
		t.Namespace = defaultNS
	}
	return t, nil
}

// Scanned is what a cluster-wide scan found, and what it could not look at.
type Scanned struct {
	Refs         []model.ResourceRef
	Undiscovered []string // group-versions whose discovery failed
	Unlisted     []string // resources that could not be listed, e.g. for lack of RBAC
}

// Scan lists every preferred, listable resource and returns refs for objects
// that are stuck (see IsStuck) and whose deletion started by deletedBefore.
func Scan(ctx context.Context, c cluster.Client, deletedBefore time.Time) (Scanned, error) {
	lists, skipped, err := cluster.PreferredResources(ctx, c)
	if err != nil {
		return Scanned{}, fmt.Errorf("discovery failed: %w", err)
	}
	s := Scanned{Undiscovered: skipped}
	for _, rl := range lists {
		gv, err := schema.ParseGroupVersion(rl.GroupVersion)
		if err != nil {
			continue
		}
		for _, r := range rl.APIResources {
			if !canList(r.Verbs) || strings.Contains(r.Name, "/") {
				continue
			}
			gvr := gv.WithResource(r.Name)
			objs, err := c.List(ctx, gvr, "")
			if err != nil {
				s.Unlisted = append(s.Unlisted, gvr.GroupResource().String())
				continue // do not fail the whole scan
			}
			for i := range objs.Items {
				o := objs.Items[i]
				if IsStuck(&o) && !o.GetDeletionTimestamp().After(deletedBefore) {
					s.Refs = append(s.Refs, model.ResourceRef{GVR: gvr, Namespace: o.GetNamespace(), Name: o.GetName()})
				}
			}
		}
	}
	return s, nil
}

// IsStuck reports whether o is being deleted and is held by a finalizer, in
// metadata.finalizers or spec.finalizers (where namespaces keep `kubernetes`).
func IsStuck(o *unstructured.Unstructured) bool {
	spec, _, _ := unstructured.NestedStringSlice(o.Object, "spec", "finalizers")
	return o.GetDeletionTimestamp() != nil && len(o.GetFinalizers())+len(spec) > 0
}

func canList(verbs []string) bool {
	for _, v := range verbs {
		if v == "list" {
			return true
		}
	}
	return false
}

// NamespaceObjects lists every namespaced, listable resource in the namespace and
// returns minimal StuckObjects (ref + kind + ownerRefs) as orphan candidates.
// A failed list on any group is skipped, never fatal.
func NamespaceObjects(ctx context.Context, c cluster.Client, namespace string) ([]model.StuckObject, error) {
	lists, _, err := cluster.PreferredResources(ctx, c)
	if err != nil {
		return nil, fmt.Errorf("discovery failed: %w", err)
	}
	var out []model.StuckObject
	for _, rl := range lists {
		gv, err := schema.ParseGroupVersion(rl.GroupVersion)
		if err != nil {
			continue
		}
		for _, r := range rl.APIResources {
			if !r.Namespaced || !canList(r.Verbs) || strings.Contains(r.Name, "/") {
				continue
			}
			gvr := gv.WithResource(r.Name)
			objs, err := c.List(ctx, gvr, namespace)
			if err != nil {
				continue
			}
			for i := range objs.Items {
				out = append(out, OrphanCandidate(gvr, &objs.Items[i]))
			}
		}
	}
	return out, nil
}

// OrphanCandidate reduces o to what orphan detection and the namespace drill-down need.
func OrphanCandidate(gvr schema.GroupVersionResource, o *unstructured.Unstructured) model.StuckObject {
	so := model.StuckObject{
		Ref:                model.ResourceRef{GVR: gvr, Namespace: o.GetNamespace(), Name: o.GetName()},
		Kind:               o.GetKind(),
		APIVersion:         o.GetAPIVersion(),
		OwnerRefs:          ownerRefsOf(o),
		MetadataFinalizers: o.GetFinalizers(),
	}
	if dt := o.GetDeletionTimestamp(); dt != nil {
		t := dt.Time
		so.DeletionTimestamp = &t
	}
	return so
}

func ownerRefsOf(o *unstructured.Unstructured) []model.OwnerRef {
	refs := o.GetOwnerReferences()
	if len(refs) == 0 {
		return nil
	}
	out := make([]model.OwnerRef, 0, len(refs))
	for _, r := range refs {
		out = append(out, model.OwnerRef{APIVersion: r.APIVersion, Kind: r.Kind, Name: r.Name, UID: string(r.UID)})
	}
	return out
}
