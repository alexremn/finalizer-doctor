package cli

import (
	"context"
	"fmt"
	"io"
	"maps"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	authv1 "k8s.io/api/authorization/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/alexremn/finalizer-doctor/internal/apply"
	"github.com/alexremn/finalizer-doctor/internal/cluster"
	"github.com/alexremn/finalizer-doctor/internal/discover"
	"github.com/alexremn/finalizer-doctor/internal/mapping"
	"github.com/alexremn/finalizer-doctor/internal/model"
	"github.com/alexremn/finalizer-doctor/internal/orphan"
	"github.com/alexremn/finalizer-doctor/internal/plan"
	"github.com/alexremn/finalizer-doctor/internal/probe"
	"github.com/alexremn/finalizer-doctor/internal/render"
	"github.com/alexremn/finalizer-doctor/internal/snapshot"
	"github.com/alexremn/finalizer-doctor/internal/verdict"
	"github.com/alexremn/finalizer-doctor/internal/webhook"
)

// InvalidInvocation marks a usage error → exit code 1 (design §11).
type InvalidInvocation struct{ Msg string }

func (e *InvalidInvocation) Error() string { return e.Msg }

var errApplyWithAll = &InvalidInvocation{Msg: "--apply cannot be combined with --all"}

// preflight checks via SelfSubjectAccessReview that the target can be read, and
// returns a clear error if not. Other reads degrade gracefully elsewhere.
func preflight(ctx context.Context, c cluster.Client, ref model.ResourceRef) error {
	get := authv1.ResourceAttributes{Group: ref.GVR.Group, Resource: ref.GVR.Resource, Namespace: ref.Namespace, Name: ref.Name, Verb: "get"}
	return mustAllow(ctx, c, get, "get", resourceDesc(ref))
}

// mayPerform checks the permission for every action of the plan, so that a
// missing one is reported before anything changes.
func mayPerform(ctx context.Context, c cluster.Client, p model.Plan) error {
	for _, a := range p.Actions {
		t := a.Target
		attrs := authv1.ResourceAttributes{Group: t.GVR.Group, Resource: t.GVR.Resource, Namespace: t.Namespace, Name: t.Name}
		desc := resourceDesc(t)
		switch a.Kind {
		case model.ActionCleanOrphan:
			attrs.Verb = "delete"
		case model.ActionClearFinalizer:
			attrs.Verb = "patch"
		case model.ActionFinalizeNamespace:
			attrs.Verb, attrs.Subresource, desc = "update", "finalize", "namespaces/finalize"
		default:
			return fmt.Errorf("unknown action kind %q", a.Kind)
		}
		if err := mustAllow(ctx, c, attrs, attrs.Verb, desc); err != nil {
			return err
		}
	}
	return nil
}

func mustAllow(ctx context.Context, c cluster.Client, attrs authv1.ResourceAttributes, verb, desc string) error {
	ok, err := c.Can(ctx, attrs)
	if err != nil {
		return fmt.Errorf("RBAC pre-flight failed: %w", err)
	}
	if !ok {
		return fmt.Errorf("permission denied: you need %q on %s", verb, desc)
	}
	return nil
}

func resourceDesc(ref model.ResourceRef) string {
	if ref.GVR.Group != "" {
		return ref.GVR.Resource + "." + ref.GVR.Group
	}
	return ref.GVR.Resource
}

// cliTarget renders ref as the `<resource>[.<group>]/<name> [-n <namespace>]`
// arguments ParseTarget accepts, so printed commands are copy-paste runnable.
func cliTarget(ref model.ResourceRef) string {
	t := resourceDesc(ref) + "/" + shellArg(ref.Name)
	if ref.Namespace != "" {
		t += " -n " + shellArg(ref.Namespace)
	}
	return t
}

// applyArgs renders, for the printed apply command, the connection flags and
// the --owner claims, so that apply runs as the dry-run did.
func applyArgs(o Options) string {
	var s string
	for _, a := range o.ConnArgs {
		s += " " + shellArg(a)
	}
	for _, fin := range slices.Sorted(maps.Keys(o.Owners)) {
		s += " --owner " + shellArg(fin+"="+o.Owners[fin])
	}
	return s
}

var plainArg = regexp.MustCompile(`^[A-Za-z0-9._:@%+=,/-]+$`)

// shellArg quotes s for a POSIX shell: some kinds (RBAC roles, for one) allow
// almost any character in a name. A name with a control character is shown
// escaped instead, which pastes as a harmless wrong name.
func shellArg(s string) string {
	if plainArg.MatchString(s) {
		return s
	}
	if strings.ContainsFunc(s, unicode.IsControl) {
		q := strconv.Quote(s)
		s = q[1 : len(q)-1]
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// appendAudit appends one tab-separated line per audit record to path.
func appendAudit(path string, ref model.ResourceRef, records []string) error {
	if len(records) == 0 {
		return nil
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	ts := time.Now().UTC().Format(time.RFC3339)
	for _, r := range records {
		if _, err := fmt.Fprintf(f, "%s\t%s\t%s\n", ts, ref.String(), r); err != nil {
			return err
		}
	}
	return nil
}

// Options holds parsed CLI flags.
type Options struct {
	Target    string
	Namespace string
	All       bool
	Apply     bool
	Confirm   string
	Verdict   string            // only "strict"; the flag is deprecated
	Output    string            // "human" | "json"
	AuditFile string            // optional path to append audit records to
	MinAge    time.Duration     // --all skips objects deleted more recently than this
	Owners    map[string]string // --owner: finalizer -> "namespace/name" of its controller's workload
	ConnArgs  []string          // --kubeconfig, --context, --as...: repeated in the printed apply command

	// ContextNamespace is the kubeconfig context's namespace, for a namespaced
	// target given without -n (Namespace holds only an explicit -n).
	ContextNamespace string
	Warn             io.Writer // non-fatal notes (stderr); nil discards them
	Now              time.Time

	// Prompt shows the operator what apply will do and returns the name they type.
	// nil when there is no terminal: then only --confirm authorizes.
	Prompt func(explanation string) string
}

// targetResult is one stuck object with the verdicts for all its finalizers and,
// when they are all DEAD, what apply would do about it.
type targetResult struct {
	obj      model.StuckObject
	verdicts []model.Verdict
	blocked  string   // why a webhook would reject the clear; "" if none
	inside   []string // for a namespace: the stuck objects in it, as arguments
	orphans  []model.ResourceRef
	plan     model.Plan
}

// Run executes the read pipeline (and, when Apply, the gated mutation). Returns
// rendered output, a process exit code, and an error for operational failures.
func Run(ctx context.Context, c cluster.Client, o Options) (string, int, error) {
	if o.Apply && o.All {
		return "", 1, errApplyWithAll
	}
	now := o.Now
	if now.IsZero() {
		now = time.Now()
	}

	refs, unlisted, err := resolveTargets(ctx, c, o, now)
	if err != nil {
		return "", 1, err
	}
	if len(refs) == 0 {
		out, code := nothingStuck(o, unlisted)
		return out, code, nil
	}

	// RBAC pre-flight for a single target: fail fast with a clear message rather
	// than a confusing mid-run 403. (--all reads degrade gracefully per source.)
	// Then hold the explicit target to the same "stuck" bar --all scans for: a
	// missing target is an error, a live one is never diagnosed or cleared.
	if !o.All {
		if err := preflight(ctx, c, refs[0]); err != nil {
			return "", 1, err
		}
		obj, err := c.Get(ctx, refs[0].GVR, refs[0].Namespace, refs[0].Name)
		if err != nil {
			return "", 1, fmt.Errorf("read target %s: %w", cliTarget(refs[0]), err)
		}
		if !discover.IsStuck(obj) {
			if o.Apply {
				// The operator confirmed clearing a stuck object; this one isn't
				// (wrong name, or recreated since the dry-run): refuse, don't report success.
				return fmt.Sprintf("refused: %s is not terminating on finalizers; nothing to clear\n", cliTarget(refs[0])), 3, nil
			}
			return fmt.Sprintf("not stuck: %s is not terminating on finalizers\n", cliTarget(refs[0])), 0, nil
		}
	}

	snap, results, err := diagnose(ctx, c, refs, now, o.Owners)
	if err != nil {
		return "", 1, err
	}
	if len(results) == 0 {
		// Every target finished deleting (or became unreadable) since it was found.
		out, code := nothingStuck(o, unlisted)
		return out, code, nil
	}
	if unused := unusedClaims(o.Owners, results); len(unused) > 0 {
		return "", 1, &InvalidInvocation{Msg: fmt.Sprintf("--owner %s: no such finalizer on the target, or it is attributed already", strings.Join(unused, ", "))}
	}

	for i := range results {
		results[i].planClear(ctx, c, snap)
		if !o.Apply && results[i].obj.Ref.GVR.Resource == "namespaces" {
			results[i].inside = stuckInside(ctx, c, results[i].obj.Ref.Name, o.Warn)
		}
	}
	if !o.Apply {
		return renderDryRun(o, results, now, unlisted), 2, nil
	}
	return runApply(ctx, c, o, results, now)
}

// planClear fills in what apply would do, so that the dry-run shows, the digest
// covers and apply executes one and the same plan.
func (r *targetResult) planClear(ctx context.Context, c cluster.Client, snap model.Snapshot) {
	if combinedState(r.verdicts) != model.StateDead {
		return
	}
	for _, a := range plan.Build(r.obj, r.verdicts, nil, false).Actions {
		sub := ""
		if a.Kind == model.ActionFinalizeNamespace {
			sub = "finalize"
		}
		if blocked, note := webhook.Blocks(snap, r.obj, sub); blocked {
			r.blocked = note
			return
		}
	}
	r.orphans = detectOrphans(ctx, c, r.obj)
	r.plan = plan.Build(r.obj, r.verdicts, r.orphans, false)
}

// diagnose builds a snapshot for the given refs and verdicts every finalizer.
func diagnose(ctx context.Context, c cluster.Client, refs []model.ResourceRef, now time.Time, owners map[string]string) (model.Snapshot, []targetResult, error) {
	snap, err := snapshot.Build(ctx, c, refs, now)
	if err != nil {
		return model.Snapshot{}, nil, fmt.Errorf("snapshot: %w", err)
	}
	var out []targetResult
	for _, obj := range snap.Targets {
		tr := targetResult{obj: obj}
		isNamespace := obj.Ref.GVR.Resource == "namespaces"
		for _, fin := range obj.AllFinalizers() {
			if isNamespace && fin == verdict.NSKubernetesFinalizer {
				// The namespace `kubernetes` spec finalizer is attributed to a
				// failing dependency, not the (never-dead) namespace controller.
				tr.verdicts = append(tr.verdicts, verdict.NamespaceKubernetes(obj, snap))
				continue
			}
			owner := mapping.Map(fin, snap)
			ev := probe.For(owner, snap)
			if w, ok := owners[fin]; ok && (owner.Kind == "CRD" || owner.Kind == "Unknown") {
				owner = model.OwnerCandidate{Finalizer: fin, Kind: "Workload", MatchReason: "you named " + w + " with --owner"}
				found, unreadable := workloadsNamed(ctx, c, w)
				ev = probe.NamedWorkload(w, found, unreadable)
			}
			v := verdict.Strict{}.Verdict(owner, ev)
			v.Advice = mapping.Advice(fin)
			tr.verdicts = append(tr.verdicts, v)
		}
		out = append(out, tr)
	}
	return snap, out, nil
}

// orphanScanNamespace is the namespace to scan for orphans: a namespace target's
// own name, otherwise the target's namespace.
func orphanScanNamespace(obj model.StuckObject) string {
	if obj.Ref.GVR.Resource == "namespaces" {
		return obj.Ref.Name
	}
	return obj.Ref.Namespace
}

// connArgs repeats the connection flags that were given, for the printed apply
// command. The "--flag=value" form keeps a value starting with "-" a value.
func connArgs(kubeconfig, kcontext, as string, asGroups []string) []string {
	var args []string
	for _, f := range []struct{ name, value string }{{"kubeconfig", kubeconfig}, {"context", kcontext}, {"as", as}} {
		if f.value != "" {
			args = append(args, "--"+f.name+"="+f.value)
		}
	}
	for _, g := range asGroups {
		args = append(args, "--as-group="+g)
	}
	return args
}

var workloadKinds = map[string]string{"deployments": "Deployment", "statefulsets": "StatefulSet", "daemonsets": "DaemonSet"}

// workloadsNamed reads the Deployment, StatefulSet and DaemonSet named
// "namespace/name": which exist, and why the answer is not certain ("" if it
// is). A missing namespace is not certain: it is more likely a typo than proof.
func workloadsNamed(ctx context.Context, c cluster.Client, workload string) ([]string, string) {
	ns, name, _ := strings.Cut(workload, "/")
	_, err := c.Get(ctx, schema.GroupVersionResource{Version: "v1", Resource: "namespaces"}, "", ns)
	switch {
	case apierrors.IsNotFound(err):
		return nil, "namespace " + ns + " does not exist; check the --owner claim"
	case err != nil:
		return nil, "could not read namespace " + ns
	}
	var found []string
	unreadable := ""
	for _, res := range []string{"deployments", "statefulsets", "daemonsets"} {
		_, err := c.Get(ctx, schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: res}, ns, name)
		switch {
		case err == nil:
			found = append(found, workloadKinds[res])
		case !apierrors.IsNotFound(err):
			unreadable = "could not read the Deployments, StatefulSets or DaemonSets named " + workload
		}
	}
	return found, unreadable
}

// unusedClaims returns the --owner finalizers that matched nothing: not on the
// target, or attributed already.
func unusedClaims(owners map[string]string, results []targetResult) []string {
	var unused []string
	for fin := range owners {
		used := false
		for _, r := range results {
			for _, v := range r.verdicts {
				used = used || (v.Finalizer == fin && v.Owner.Kind == "Workload")
			}
		}
		if !used {
			unused = append(unused, fin)
		}
	}
	slices.Sort(unused)
	return unused
}

// stuckInside lists the stuck objects in the namespace, as arguments for this
// tool: a namespace cannot finish deleting before they do.
func stuckInside(ctx context.Context, c cluster.Client, ns string, warn io.Writer) []string {
	objs, err := discover.NamespaceObjects(ctx, c, ns)
	if err != nil {
		if warn != nil {
			_, _ = fmt.Fprintf(warn, "warning: could not list the objects in namespace %s: %v\n", ns, err)
		}
		return nil
	}
	var out []string
	for _, o := range objs {
		if o.DeletionTimestamp != nil && len(o.MetadataFinalizers) > 0 {
			out = append(out, cliTarget(o.Ref))
		}
	}
	return out
}

func detectOrphans(ctx context.Context, c cluster.Client, obj model.StuckObject) []model.ResourceRef {
	ns := orphanScanNamespace(obj)
	if ns == "" {
		return nil
	}
	candidates, err := discover.NamespaceObjects(ctx, c, ns)
	if err != nil {
		return nil // best-effort: a failed candidate scan never blocks the clear
	}
	return orphan.Detect(obj, candidates)
}

// combinedState is DEAD only when every blocking finalizer is DEAD.
func combinedState(verdicts []model.Verdict) model.State {
	if len(verdicts) == 0 {
		return model.StateUnknown
	}
	for _, v := range verdicts {
		if v.State != model.StateDead {
			if v.State == model.StateSlow {
				return model.StateSlow
			}
			return model.StateUnknown
		}
	}
	return model.StateDead
}

// nothingStuck is the output when no target is stuck: exit 1 if the scan could
// not list everything, since then nothing found does not mean nothing stuck.
func nothingStuck(o Options, unlisted []string) (string, int) {
	code := 0
	if len(unlisted) > 0 {
		code = 1
	}
	switch {
	case o.Output == "json":
		return render.JSON(nil, unlisted), code
	case code == 1:
		return "no stuck resources found in what could be listed\n", code
	}
	return "no stuck resources found\n", code
}

func renderDryRun(o Options, results []targetResult, now time.Time, unlisted []string) string {
	targets := make([]render.Target, 0, len(results))
	for _, r := range results {
		t := render.Target{
			Arg: cliTarget(r.obj.Ref), ApplyArgs: applyArgs(o), DeletedAt: r.obj.DeletionTimestamp, State: combinedState(r.verdicts),
			Verdicts: r.verdicts, Plan: r.plan, Blocked: r.blocked, StuckInside: r.inside,
		}
		if t.State == model.StateDead && r.blocked == "" {
			t.Confirm = apply.Digest(r.obj.Ref, r.verdicts, r.obj.ResourceVersion, r.orphans)
		}
		targets = append(targets, t)
	}
	if o.Output == "json" {
		return render.JSON(targets, unlisted)
	}
	return render.Human(targets, now)
}

func runApply(ctx context.Context, c cluster.Client, o Options, results []targetResult, now time.Time) (string, int, error) {
	var out strings.Builder
	ask := o.Prompt != nil && o.Confirm == ""
	for _, r := range results {
		var explanation string
		if ask { // nobody has seen a dry-run yet
			explanation = renderDryRun(o, []targetResult{r}, now, nil)
		}
		if combinedState(r.verdicts) != model.StateDead || r.blocked != "" {
			out.WriteString(explanation)
			if r.blocked != "" {
				fmt.Fprintf(&out, "refused: %s\n", r.blocked)
			} else {
				fmt.Fprintf(&out, "refused: %s is not all-DEAD; investigate (dry-run for evidence)\n", r.obj.Ref)
			}
			return out.String(), 3, nil
		}
		if err := mayPerform(ctx, c, r.plan); err != nil {
			return out.String(), 1, err
		}
		gate := apply.Gate{Interactive: ask, Confirm: o.Confirm}
		if ask {
			gate = gate.WithTypedName(o.Prompt(explanation))
		}
		if err := gate.Authorize(r.obj.Ref, r.verdicts, r.obj.ResourceVersion, r.orphans); err != nil {
			fmt.Fprintf(&out, "refused: %v (wrong name, or the digest is not from a current dry-run)\n", err)
			return out.String(), 3, nil
		}
		target := r.obj.Ref
		// Re-verify gates on the PARENT target's DEAD state (an orphan is not a
		// finalizer-bearing object), but pins the action target's OWN
		// resourceVersion so each mutation has a correct precondition.
		reverify := func(actionRef model.ResourceRef) (apply.ReverifyResult, error) {
			_, rr, err := diagnose(ctx, c, []model.ResourceRef{target}, now, o.Owners)
			if err != nil || len(rr) == 0 {
				return apply.ReverifyResult{State: model.StateUnknown}, err
			}
			if rr[0].obj.UID != r.obj.UID {
				return apply.ReverifyResult{State: model.StateUnknown}, nil // recreated: not the object that was confirmed
			}
			if st := combinedState(rr[0].verdicts); st != model.StateDead {
				return apply.ReverifyResult{State: st}, nil
			}
			cur, err := c.Get(ctx, actionRef.GVR, actionRef.Namespace, actionRef.Name)
			if err != nil {
				return apply.ReverifyResult{State: model.StateUnknown}, err
			}
			if actionRef != target && len(orphan.Detect(r.obj, []model.StuckObject{discover.OrphanCandidate(actionRef.GVR, cur)})) == 0 {
				return apply.ReverifyResult{State: model.StateUnknown}, nil // got another owner since the scan
			}
			spec, _, _ := unstructured.NestedStringSlice(cur.Object, "spec", "finalizers")
			return apply.ReverifyResult{
				State:              model.StateDead,
				ResourceVersion:    cur.GetResourceVersion(),
				MetadataFinalizers: cur.GetFinalizers(),
				SpecFinalizers:     spec,
			}, nil
		}
		res, err := apply.Execute(ctx, c, r.plan, reverify)
		for _, a := range res.Audit {
			fmt.Fprintf(&out, "applied: %s\n", a)
		}
		if o.AuditFile != "" {
			if werr := appendAudit(o.AuditFile, r.obj.Ref, res.Audit); werr != nil {
				fmt.Fprintf(&out, "warning: could not write audit file %q: %v\n", o.AuditFile, werr)
			}
		}
		if err != nil {
			fmt.Fprintf(&out, "aborted after %d action(s): %v\n", res.Completed, err)
			return out.String(), 3, nil
		}
		out.WriteString(result(ctx, c, r.obj.Ref))
	}
	return out.String(), 0, nil
}

// result says whether the object went away after apply.
func result(ctx context.Context, c cluster.Client, ref model.ResourceRef) string {
	cur, err := c.Get(ctx, ref.GVR, ref.Namespace, ref.Name)
	switch {
	case apierrors.IsNotFound(err):
		return fmt.Sprintf("result: %s is gone\n", cliTarget(ref))
	case err != nil:
		return fmt.Sprintf("result: could not read %s again: %v\n", cliTarget(ref), err)
	}
	spec, _, _ := unstructured.NestedStringSlice(cur.Object, "spec", "finalizers")
	if held := slices.Concat(cur.GetFinalizers(), spec); len(held) > 0 {
		return fmt.Sprintf("result: %s is still deleting, held by %s\n", cliTarget(ref), strings.Join(held, ", "))
	}
	return fmt.Sprintf("result: %s has no finalizers left; it should be gone shortly\n", cliTarget(ref))
}

// resolveTargets returns the targets, and with --all the resources that could
// not be listed.
func resolveTargets(ctx context.Context, c cluster.Client, o Options, now time.Time) ([]model.ResourceRef, []string, error) {
	if o.All {
		s, err := discover.Scan(ctx, c, now.Add(-o.MinAge))
		if err != nil {
			return nil, nil, err
		}
		if len(s.Undiscovered) > 0 && o.Warn != nil {
			_, _ = fmt.Fprintf(o.Warn, "warning: API discovery failed for %s; objects there were not scanned\n", strings.Join(s.Undiscovered, ", "))
		}
		if len(s.Unlisted) > 0 && o.Warn != nil {
			_, _ = fmt.Fprintf(o.Warn, "warning: could not list %s; objects there were not checked\n", strings.Join(s.Unlisted, ", "))
		}
		return s.Refs, s.Unlisted, nil
	}
	t, err := discover.ParseTarget(o.Target, o.Namespace)
	if err != nil {
		return nil, nil, err
	}
	ref, err := resolveGVR(ctx, c, t, o.ContextNamespace)
	if err != nil {
		return nil, nil, err
	}
	return []model.ResourceRef{ref}, nil, nil
}

// resolveGVR turns a parsed target into a concrete GVR using discovery, falling
// back to a v1 guess when discovery does not list the resource. A namespaced
// kind given without -n gets contextNS; an undiscovered one, whose scope is
// unknown, does not.
func resolveGVR(ctx context.Context, c cluster.Client, t discover.Target, contextNS string) (model.ResourceRef, error) {
	lists, _, err := cluster.PreferredResources(ctx, c)
	if err == nil {
		for _, rl := range lists {
			gv, e := schema.ParseGroupVersion(rl.GroupVersion)
			if e != nil {
				continue
			}
			if t.Group != "" && gv.Group != t.Group {
				continue
			}
			for _, r := range rl.APIResources {
				if strings.Contains(r.Name, "/") {
					continue
				}
				if matchesResource(r, t.Resource) {
					ns := t.Namespace
					switch {
					case !r.Namespaced:
						ns = "" // a cluster-scoped object has no namespace, whatever -n says
					case ns == "":
						ns = contextNS
					}
					return model.ResourceRef{GVR: gv.WithResource(r.Name), Namespace: ns, Name: t.Name}, nil
				}
			}
		}
	}
	return model.ResourceRef{
		GVR:       schema.GroupVersionResource{Group: t.Group, Version: "v1", Resource: t.Resource},
		Namespace: t.Namespace, Name: t.Name,
	}, nil
}

func matchesResource(r metav1.APIResource, want string) bool {
	if r.Name == want || r.SingularName == want || strings.EqualFold(r.Kind, want) {
		return true
	}
	for _, s := range r.ShortNames {
		if s == want {
			return true
		}
	}
	return false
}
