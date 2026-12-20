// Package webhook detects admission webhooks that would reject the mutating
// request finalizer-doctor is about to send (safety-model.md §6, verdict-engine
// §9.1). A failurePolicy=Fail webhook backed by a dead service is a refusal gate.
package webhook

import (
	"fmt"
	"slices"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/alexremn/finalizer-doctor/internal/model"
)

const serviceNameLabel = "kubernetes.io/service-name"

// Blocks reports whether a failurePolicy=Fail webhook with a dead backing service
// would intercept an UPDATE/PATCH of obj (or of its subresource, such as
// "finalize"), and a human-readable reason. matchConditions are not evaluated. It is
// conservative against false refusals: if a backing service's readiness cannot be
// determined, it does not treat the webhook as a blocker (apply.Execute still asks
// the API server before it changes anything).
func Blocks(snap model.Snapshot, obj model.StuckObject, subresource string) (bool, string) {
	configs := make([]unstructured.Unstructured, 0, len(snap.RawValidating)+len(snap.RawMutating))
	configs = append(configs, snap.RawValidating...)
	configs = append(configs, snap.RawMutating...)

	for _, cfg := range configs {
		whs, _, _ := unstructured.NestedSlice(cfg.Object, "webhooks")
		for _, w := range whs {
			m, ok := w.(map[string]any)
			if !ok {
				continue
			}
			if fp, _, _ := unstructured.NestedString(m, "failurePolicy"); fp == "Ignore" {
				continue // default is Fail; only an explicit Ignore is non-blocking
			}
			if !rulesMatch(m, obj.Ref, subresource) || !selected(m, obj) {
				continue
			}
			ns, name, ok := serviceRef(m)
			if !ok {
				continue // URL-backed webhook: backing readiness not assessable here
			}
			whName, _, _ := unstructured.NestedString(m, "name")
			if snap.Readable(model.SourceServices) && !snap.HasService(ns, name) {
				return true, fmt.Sprintf("webhook %q (failurePolicy=Fail) would reject the request: its service %s/%s does not exist", whName, ns, name)
			}
			if serviceDeadByEndpoints(snap, ns, name) {
				return true, fmt.Sprintf("webhook %q (failurePolicy=Fail) backed by dead service %s/%s would reject the request", whName, ns, name)
			}
		}
	}
	return false, ""
}

func rulesMatch(webhook map[string]any, ref model.ResourceRef, subresource string) bool {
	rules, _, _ := unstructured.NestedSlice(webhook, "rules")
	for _, r := range rules {
		rm, ok := r.(map[string]any)
		if !ok {
			continue
		}
		if !sliceMatches(rm, "operations", "UPDATE") || !sliceMatches(rm, "apiGroups", ref.GVR.Group) || !inScope(rm, ref) {
			continue
		}
		resources, _, _ := unstructured.NestedStringSlice(rm, "resources")
		if slices.ContainsFunc(resources, func(p string) bool { return resourceMatches(p, ref.GVR.Resource, subresource) }) {
			return true
		}
	}
	return false
}

// resourceMatches follows the API server: "*" is every resource but no
// subresource, "*/*" everything, "pods/*" and "*/status" what they say.
func resourceMatches(pattern, resource, subresource string) bool {
	if pattern == "*/*" {
		return true
	}
	if subresource == "" {
		return pattern == "*" || pattern == resource
	}
	res, sub, ok := strings.Cut(pattern, "/")
	return ok && (res == "*" || res == resource) && (sub == "*" || sub == subresource)
}

func inScope(rule map[string]any, ref model.ResourceRef) bool {
	scope, _, _ := unstructured.NestedString(rule, "scope")
	return scope == "" || scope == "*" || (scope == "Cluster") == (ref.Namespace == "")
}

// selected applies the webhook's namespaceSelector and objectSelector. Labels
// that could not be read, or a selector that cannot be parsed, select.
func selected(webhook map[string]any, obj model.StuckObject) bool {
	switch {
	case obj.Ref.GVR.Resource == "namespaces": // a namespace is matched on its own labels
		if !selects(webhook, "namespaceSelector", obj.Labels) {
			return false
		}
	case obj.Ref.Namespace != "" && obj.NamespaceLabels != nil:
		if !selects(webhook, "namespaceSelector", obj.NamespaceLabels) {
			return false
		}
	}
	return selects(webhook, "objectSelector", obj.Labels)
}

func selects(webhook map[string]any, field string, set map[string]string) bool {
	raw, found, _ := unstructured.NestedMap(webhook, field)
	if !found {
		return true
	}
	var ls metav1.LabelSelector
	if runtime.DefaultUnstructuredConverter.FromUnstructured(raw, &ls) != nil {
		return true
	}
	sel, err := metav1.LabelSelectorAsSelector(&ls)
	return err != nil || sel.Matches(labels.Set(set))
}

// sliceMatches reports whether the named string slice contains "*" or want.
func sliceMatches(rule map[string]any, field, want string) bool {
	vals, _, _ := unstructured.NestedStringSlice(rule, field)
	for _, v := range vals {
		if v == "*" || v == want {
			return true
		}
	}
	return false
}

func serviceRef(webhook map[string]any) (namespace, name string, ok bool) {
	name, _, _ = unstructured.NestedString(webhook, "clientConfig", "service", "name")
	namespace, _, _ = unstructured.NestedString(webhook, "clientConfig", "service", "namespace")
	return namespace, name, name != "" && namespace != ""
}

// serviceDeadByEndpoints returns true only when EndpointSlices for the service
// exist but none have a ready endpoint. Absence of slices is treated as
// indeterminate (not a blocker) to avoid false refusals.
func serviceDeadByEndpoints(snap model.Snapshot, ns, name string) bool {
	if !snap.Readable(model.SourceEndpointSlices) {
		return false
	}
	var sawSlice, sawReady bool
	for _, es := range snap.RawEndpointSlices {
		if es.GetNamespace() != ns || es.GetLabels()[serviceNameLabel] != name {
			continue
		}
		sawSlice = true
		if endpointSliceHasReady(es) {
			sawReady = true
		}
	}
	return sawSlice && !sawReady
}

func endpointSliceHasReady(es unstructured.Unstructured) bool {
	eps, _, _ := unstructured.NestedSlice(es.Object, "endpoints")
	for _, e := range eps {
		em, ok := e.(map[string]any)
		if !ok {
			continue
		}
		if ready, found, _ := unstructured.NestedBool(em, "conditions", "ready"); found && ready {
			return true
		}
	}
	return false
}
