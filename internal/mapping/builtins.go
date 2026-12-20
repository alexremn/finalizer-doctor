// Package mapping resolves opaque finalizer strings to owner candidates.
package mapping

type builtinEntry struct {
	Owner      string
	Kind       string
	RarelyDead bool   // core control-plane owner: bias toward SLOW/UNKNOWN
	Advice     string // what the finalizer waits for, and what to look at
}

// builtinTable maps well-known finalizers (verdict-engine.md §5a).
var builtinTable = map[string]builtinEntry{
	"kubernetes": {Owner: "namespace controller (kube-controller-manager)", Kind: "Builtin", RarelyDead: true},
	"kubernetes.io/pv-protection": {Owner: "pv-protection-controller (KCM)", Kind: "Builtin", RarelyDead: true,
		Advice: "it is removed once no claim is bound to this volume: delete or release the PersistentVolumeClaim bound to it"},
	"kubernetes.io/pvc-protection": {Owner: "pvc-protection-controller (KCM)", Kind: "Builtin", RarelyDead: true,
		Advice: "find the pods that still mount this claim and delete them; the finalizer is removed once no pod uses it"},
	"foregroundDeletion": {Owner: "garbage collector (KCM)", Kind: "Builtin", RarelyDead: true,
		Advice: "the garbage collector deletes the dependents (blockOwnerDeletion) first: look for dependents that are themselves stuck"},
	"orphan": {Owner: "garbage collector (KCM)", Kind: "Builtin", RarelyDead: true,
		Advice: "the garbage collector removes this object's ownerReferences from its dependents first; if it stays, check the kube-controller-manager logs"},
	"service.kubernetes.io/load-balancer-cleanup": {Owner: "service controller / cloud-provider", Kind: "Builtin", RarelyDead: true,
		Advice: "the cloud provider is deleting the load balancer: check the cloud-controller-manager logs and the load balancer in your cloud account"},
	"batch.kubernetes.io/job-tracking": {Owner: "job controller (KCM)", Kind: "Builtin", RarelyDead: true,
		Advice: "the job controller removes it once it has counted this pod: check that the Job still exists and the kube-controller-manager logs"},
}

// Advice says what a built-in finalizer waits for, or "" for any other.
func Advice(finalizer string) string {
	return builtinTable[finalizer].Advice
}

func builtin(finalizer string) (builtinEntry, bool) {
	e, ok := builtinTable[finalizer]
	return e, ok
}
