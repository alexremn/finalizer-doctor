# finalizer-doctor

[![release](https://img.shields.io/github/v/release/alexremn/finalizer-doctor?sort=semver&color=blue)](https://github.com/alexremn/finalizer-doctor/releases)
[![CI](https://github.com/alexremn/finalizer-doctor/actions/workflows/ci.yml/badge.svg)](https://github.com/alexremn/finalizer-doctor/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/alexremn/finalizer-doctor.svg)](https://pkg.go.dev/github.com/alexremn/finalizer-doctor)
[![License](https://img.shields.io/github/license/alexremn/finalizer-doctor)](LICENSE)

A safe stuck-`Terminating` doctor for Kubernetes. It pinpoints the exact finalizer
and the dead controller / APIService blocking deletion, cleans truly-orphaned
resources first, and clears finalizers only as a gated last resort.

`kubectl finalizer-doctor` (alias: `kubectl fid`).

![finalizer-doctor diagnosing a namespace stuck on a dead APIService, then clearing it after the name is typed](docs/demo.gif)

> ## ⚠️ This is a last resort — read this first
>
> Clearing a finalizer is **irreversible** and can orphan real infrastructure.
> finalizer-doctor exists to make that decision *safely*, not to make it *easy*:
>
> - **Dry-run by default.** It changes nothing unless you pass `--apply`.
> - **It refuses to guess.** A finalizer is only "safe to clear" when there is
>   *hard proof* the owning controller is gone. Anything it cannot read, or any
>   sign the controller is merely slow, blocks the verdict.
> - **It re-verifies before every irreversible action** and binds the `--apply`
>   confirmation to the exact state it showed you.
>
> If you just want the namespace gone and don't care what breaks, this is not the
> tool for you — a three-line snippet will do that, dangerously.

## Why

Namespaces (and other objects) hang in `Terminating` because a finalizer's
controller crashed or was uninstalled. The usual fixes — editing out finalizers,
`--grace-period=0 --force`, blindly emptying `spec.finalizers` — orphan real
infrastructure because nobody distinguishes *"controller gone, safe to clear"*
from *"controller just slow."* finalizer-doctor makes that distinction explicit
and evidence-based.

## Install

### Homebrew

```bash
brew install alexremn/tap/finalizer-doctor
```

This installs both `kubectl-finalizer_doctor` and `kubectl-fid` on your `PATH`, so
`kubectl finalizer-doctor` and `kubectl fid` work immediately.

### Standalone binaries

Download the archive for your platform from the
[releases page](https://github.com/alexremn/finalizer-doctor/releases) and place
both `kubectl-finalizer_doctor` and `kubectl-fid` on your `PATH`. `kubectl` will
then expose them as `kubectl finalizer-doctor` and `kubectl fid`.

Releases after v0.1.9 carry SLSA build provenance. Check an archive with:

```bash
gh attestation verify finalizer-doctor_<os>_<arch>.tar.gz --repo alexremn/finalizer-doctor
```

### krew

```bash
kubectl krew install finalizer-doctor
```

## Usage

```bash
# Diagnose a stuck namespace (dry-run, human output)
kubectl finalizer-doctor ns/my-namespace

# Any finalizer-blocked resource (-n defaults to the context's namespace)
kubectl finalizer-doctor widgets.example.com/foo -n team-a

# Machine-readable output for CI
kubectl finalizer-doctor ns/my-namespace --output json

# Scan the whole cluster for stuck objects (read-only); objects that started
# deleting less than --min-age ago (default 5m) are still being deleted normally
kubectl finalizer-doctor --all

# Apply (mutates) — requires the proof-bound digest the dry-run printed
kubectl finalizer-doctor ns/my-namespace --apply --confirm=<digest>
```

`--context`, `--kubeconfig`, `--as` and `--as-group` work as in kubectl.

A stuck namespace lists the stuck objects inside it: it cannot finish deleting
before they do, so diagnose those first. Built-in finalizers (PVC and PV
protection, foreground deletion, load-balancer cleanup and others) are never
cleared; the output says what each one waits for. After `--apply`, the object
is read again and the output says whether it is gone.

### An operator that was uninstalled

When an operator is uninstalled before its custom resources, their finalizers
stay behind with nobody to remove them. finalizer-doctor cannot tell which
workload ran that operator, so it reports `UNKNOWN`. If you know, name it:

```bash
kubectl finalizer-doctor certificates.cert-manager.io/web -n team-a \
  --owner cert-manager.io/certificate-cleanup=cert-manager/cert-manager
```

The finalizer is then `DEAD` only if no Deployment, StatefulSet or DaemonSet by
that name exists in that namespace, and `SLOW` if one does. If the namespace
itself does not exist, it stays `UNKNOWN`: that is more likely a typo. This rests on your
claim: name the wrong workload and a live controller's finalizer can be cleared.
`--owner` applies only to finalizers the tool cannot attribute itself, and the
`--confirm` digest binds the claim.

### Shell completion

kubectl 1.26 and later completes plugin commands through a
`kubectl_complete-<plugin>` program on your `PATH`. Homebrew installs both, and
the release archives contain them. With krew, put this in a file named
`kubectl_complete-finalizer_doctor` on your `PATH` and make it executable:

```sh
#!/bin/sh
exec kubectl-finalizer_doctor __complete "$@"
```

`--apply` cannot be combined with `--all` or `--output json`.

The output names each stuck object and how long it has been deleting. With
`--output json` it is one entry per object under `targets`, with the object
(`target`), `deletionTimestamp`, the combined `state`, the `verdicts` and the
`plan`, and, when it can be cleared, the `confirm` digest and the full
`applyCommand`, which repeats `--context`, `--kubeconfig`, `--as` and `--owner`.
With `--all`, `unlisted` names the resources that could not be listed.

### Exit codes

| Code | Meaning |
|------|---------|
| `0` | nothing stuck (incl. a dry-run on a target that is not terminating), or apply cleared cleanly |
| `1` | operational error or invalid invocation (e.g. target not found, bad flag value, `--apply` with `--all`), or `--all` found nothing but could not list every resource |
| `2` | stuck object(s) found (report-mode signal for CI) |
| `3` | refused (SLOW/UNKNOWN, gate not satisfied, blocker, re-verify changed, `--apply` on a target that is not terminating) |

`--all` skips API groups whose discovery fails (typically a dead aggregated
APIService) and resources it may not list, and names both in warnings on stderr.

## Safety model

The guardrails between a verdict and a mutation:

- **Dry-run by default** — nothing changes without `--apply`.
- **Evidence-based verdict** — a finalizer is only `DEAD` ("safe to clear") on hard
  proof the owner is gone; a live signal, an unreadable liveness source, or time
  alone never yields `DEAD`. Hard proof is an aggregated APIService whose backing
  Service no longer exists. One that is only down (scaled to zero, starting,
  failing its health check) is `SLOW`: it may come back with its data.
- **Proof-bound confirmation** — `--apply` requires the `--confirm` digest that the
  dry-run prints. It binds the token to the exact target, finalizer set, verdict,
  `resourceVersion` and objects to delete. In a terminal you can leave `--confirm`
  out: the plan is shown and you type the resource name.
- **Per-action re-verify** — the verdict is re-checked immediately before every
  irreversible action; a recovered controller aborts the run.
- **Ordered remediation** — refuse if a `failurePolicy=Fail` webhook whose Service
  is gone or has no ready endpoint would reject the change (its rules, scope and
  selectors are matched as the API server matches them; `matchConditions` are not
  evaluated), clean true orphans first (objects owned by the
  target and by nothing else, all listed in the dry-run), then clear the finalizer.
- **All or nothing** — before anything changes, your permission for every step is
  checked, and the API server must accept every step of a plan with several steps
  in a server-side dry run. If somebody else writes the object in between, the
  step is re-verified and tried again, up to three times.
- **Targeted patch** — removes only the dead finalizer, with a `resourceVersion`
  precondition; a namespace's `spec.finalizers` are removed through the
  `/finalize` subresource, `kubernetes` last. The namespace `spec` and `metadata`
  finalizers are gated jointly.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md). Security reports: [SECURITY.md](SECURITY.md).

## License

[Apache-2.0](LICENSE).
