package probe

import (
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/alexremn/finalizer-doctor/internal/model"
)

// probeAPIService reports a hard dead signal only when every APIService of the
// owner's group is aggregated (spec.service set) and proven gone. Local
// APIServices (spec.service nil) are served by kube-apiserver and never inferred
// dead (verdict-engine.md §3).
func probeAPIService(owner model.OwnerCandidate, snap model.Snapshot) *model.Evidence {
	if owner.Group == "" {
		return nil
	}
	if !snap.Readable(model.SourceAPIServices) {
		return &model.Evidence{Signal: apiServiceSignal, Source: model.SourceAPIServices, Observed: "could not read APIServices", Class: model.ClassUnreadable}
	}
	var dead *model.Evidence
	for _, as := range snap.RawAPIServices {
		g, _, _ := unstructured.NestedString(as.Object, "spec", "group")
		if g != owner.Group {
			continue
		}
		if !isAggregated(as) {
			return nil
		}
		e := UnavailableAPIService(as, snap)
		if e == nil {
			return &model.Evidence{Signal: apiServiceSignal, Source: model.SourceAPIServices, Observed: as.GetName() + " Available=True", Class: model.ClassLive}
		}
		if e.Class != model.ClassDeadHard {
			return e
		}
		dead = e
	}
	return dead
}

const apiServiceSignal = "APIService availability"

// UnavailableAPIService judges one aggregated APIService that is not
// Available=True; it returns nil for an available or a local one. Being down is
// not being gone: a server that is scaled to zero, starting or failing its health
// check can come back with everything it stored. Only a missing backing Service is
// hard proof.
func UnavailableAPIService(as unstructured.Unstructured, snap model.Snapshot) *model.Evidence {
	status, reason := availableCondition(as)
	if !isAggregated(as) || status == "True" {
		return nil
	}
	ns, _, _ := unstructured.NestedString(as.Object, "spec", "service", "namespace")
	name, _, _ := unstructured.NestedString(as.Object, "spec", "service", "name")
	e := &model.Evidence{Signal: apiServiceSignal, Source: model.SourceAPIServices}
	observed := fmt.Sprintf("%s Available=%s (%s)", as.GetName(), status, reason)
	switch {
	case !snap.Readable(model.SourceServices):
		e.Source, e.Class = model.SourceServices, model.ClassUnreadable
		e.Observed = observed + "; could not read Services to tell whether it is gone"
	case status == "False" && !snap.HasService(ns, name):
		e.Class, e.Weight = model.ClassDeadHard, 40
		e.Observed = fmt.Sprintf("%s; its Service %s/%s does not exist", observed, ns, name)
	default:
		e.Class = model.ClassLive
		e.Observed = fmt.Sprintf("%s; not proven gone (Service %s/%s), it may come back", observed, ns, name)
	}
	return e
}

func isAggregated(as unstructured.Unstructured) bool {
	_, hasService, _ := unstructured.NestedMap(as.Object, "spec", "service")
	return hasService
}

func availableCondition(as unstructured.Unstructured) (status, reason string) {
	conds, _, _ := unstructured.NestedSlice(as.Object, "status", "conditions")
	for _, c := range conds {
		m, ok := c.(map[string]any)
		if !ok {
			continue
		}
		if t, _, _ := unstructured.NestedString(m, "type"); strings.EqualFold(t, "Available") {
			status, _, _ = unstructured.NestedString(m, "status")
			reason, _, _ = unstructured.NestedString(m, "reason")
			return status, reason
		}
	}
	return "Unknown", "not reported yet"
}
