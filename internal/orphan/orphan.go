// Package orphan detects Kubernetes objects orphaned by a dead controller.
// Detection is best-effort and limited to objects owned by the target via an
// ownerReference (safety-model.md §7); external infra is out of scope.
package orphan

import "github.com/alexremn/finalizer-doctor/internal/model"

// Detect returns candidate objects owned by the target and by nothing else, like
// the Kubernetes garbage collector: an object that has another owner is kept.
// Owners are compared by UID, so a reference to an earlier object of the same name
// does not match. Each returned ref is the candidate's own GVR, for deletion.
func Detect(target model.StuckObject, candidates []model.StuckObject) []model.ResourceRef {
	var out []model.ResourceRef
	for _, c := range candidates {
		if c.Ref == target.Ref {
			continue // never treat the target as its own orphan
		}
		if solelyOwnedBy(target.UID, c.OwnerRefs) {
			out = append(out, c.Ref)
		}
	}
	return out
}

func solelyOwnedBy(uid string, owners []model.OwnerRef) bool {
	for _, o := range owners {
		if o.UID != uid {
			return false
		}
	}
	return uid != "" && len(owners) > 0
}
