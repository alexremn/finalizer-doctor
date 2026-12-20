package probe

import (
	"strings"

	"github.com/alexremn/finalizer-doctor/internal/model"
)

// NamedWorkload is the evidence for a controller the operator named with
// --owner (as "namespace/name"): found lists the kinds that exist by that name,
// and unreadable is set when one of them could not be read. Absence is hard
// evidence only because the operator says that workload ran the controller.
func NamedWorkload(workload string, found []string, unreadable bool) []model.Evidence {
	e := model.Evidence{Signal: "named owner", Source: model.SourceWorkloads}
	switch {
	case len(found) > 0:
		e.Class, e.Observed = model.ClassLive, strings.Join(found, " and ")+" "+workload+" exists"
	case unreadable:
		e.Class, e.Observed = model.ClassUnreadable, "could not read the Deployments, StatefulSets or DaemonSets named "+workload
	default:
		e.Class, e.Observed = model.ClassDeadHard, "no Deployment, StatefulSet or DaemonSet "+workload+" exists; this rests on your --owner claim that it ran the controller"
	}
	return []model.Evidence{e}
}
