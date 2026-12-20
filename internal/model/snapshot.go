package model

import (
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// ReadStatus records whether an evidence source was read successfully.
type ReadStatus string

// Read outcomes for an evidence source.
const (
	ReadOK         ReadStatus = "ok"
	ReadUnreadable ReadStatus = "unreadable"
)

// Condition mirrors metav1.Condition fields the engine cares about.
type Condition struct {
	Type    string
	Status  string // "True" | "False" | "Unknown"
	Reason  string
	Message string
}

// OwnerRef is an ownerReference, identified by APIVersion+Kind+Name (not GVR,
// since ownerReferences carry Kind, not a resource name).
type OwnerRef struct {
	APIVersion string
	Kind       string
	Name       string
	UID        string
}

// StuckObject is one resource caught mid-deletion (or a candidate orphan).
type StuckObject struct {
	Ref  ResourceRef
	UID  string
	Kind string
	// DeletionTimestamp is a plain *time.Time converted from metav1.Time at the
	// discover/snapshot boundary; do not import metav1 into this package.
	DeletionTimestamp   *time.Time
	MetadataFinalizers  []string // JSON path metadata.finalizers
	SpecFinalizers      []string // JSON path spec.finalizers (namespaces)
	OwnerRefs           []OwnerRef
	NamespaceConditions []Condition // populated for namespace targets
	ResourceVersion     string
	APIVersion          string
	Labels              map[string]string
	// NamespaceLabels are the labels of the namespace a namespaced object is in;
	// nil when they could not be read.
	NamespaceLabels map[string]string
}

// AllFinalizers returns metadata + spec finalizers combined.
func (o StuckObject) AllFinalizers() []string {
	return append(append([]string{}, o.MetadataFinalizers...), o.SpecFinalizers...)
}

// Snapshot is an immutable, point-in-time read of the cluster.
type Snapshot struct {
	Now               time.Time
	Targets           []StuckObject
	RawAPIServices    []unstructured.Unstructured
	RawCRDs           []unstructured.Unstructured
	RawValidating     []unstructured.Unstructured
	RawMutating       []unstructured.Unstructured
	RawStatefulSets   []unstructured.Unstructured
	RawDaemonSets     []unstructured.Unstructured
	RawEndpointSlices []unstructured.Unstructured
	RawServices       []unstructured.Unstructured
	SourceStatus      map[Source]ReadStatus
}

// Readable reports whether the given source was read successfully. Unknown
// sources are treated as not-readable, so missing reads veto a DEAD verdict.
func (s Snapshot) Readable(src Source) bool {
	return s.SourceStatus[src] == ReadOK
}

// HasService reports whether the Service exists. Check Readable(SourceServices)
// first: an unread list has no Services in it.
func (s Snapshot) HasService(namespace, name string) bool {
	for _, svc := range s.RawServices {
		if svc.GetNamespace() == namespace && svc.GetName() == name {
			return true
		}
	}
	return false
}
