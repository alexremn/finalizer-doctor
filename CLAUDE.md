# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

A kubectl plugin (`kubectl finalizer-doctor`, alias `kubectl fid`) that diagnoses objects stuck in `Terminating` and clears a finalizer only on hard proof that its owner is dead. Clearing is irreversible, so every ambiguous case must end in a refusal, never in a guess.

## Commands

The `Makefile` targets (`test`, `cover`, `lint`, `build`, `integration`, `e2e`, `tidy`) call the host toolchain. The same checks in Docker:

```bash
# Define this in the same shell call as the command that uses it
fdgo() { docker run --rm -v "$PWD":/src -v finalizer-doctor-gomod:/go/pkg/mod -v finalizer-doctor-gocache:/root/.cache/go-build -w /src golang:1.27 "$@"; }

# Unit tests
fdgo go test -race ./...

# A single test
fdgo go test -race -run '^TestNamespaceKubernetesDeadClassicCase$' -v ./internal/verdict

# Adapter tests against a real kube-apiserver (envtest)
fdgo sh -c 'KUBEBUILDER_ASSETS="$(hack/setup-envtest.sh)" go test -tags integration ./internal/cluster/...'

# Build a macOS binary into ./bin (gitignored)
fdgo env GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build -buildvcs=false -o bin/kubectl-fid ./cmd/finalizer-doctor

# Lint, at the version CI pins (a newer one can report different findings)
docker run --rm -v "$PWD":/src -v finalizer-doctor-gomod:/go/pkg/mod -w /src golangci/golangci-lint:v2.16.0 golangci-lint run
```

`integration` and `e2e` are build tags, so a plain `go test ./...` skips both. The e2e suite (`test/e2e`) builds the plugin and drives it with `kubectl`; it breaks discovery and clears finalizers on purpose, and refuses to run unless the current context starts with `kind-`.

CI (`.github/workflows/ci.yml`) runs on pull requests, by manual dispatch and as the release gate, not on a push to `main`. Besides the above it runs `govulncheck`.

## Architecture

`internal/cli/run.go` wires a one-way pipeline; read it first:

```
discover -> snapshot.Build -> mapping.Map -> probe.For -> verdict -> webhook.Blocks -> plan.Build -> apply.Gate -> apply.Execute
(target)    (all reads)       (owner)        (evidence)   (state)    (refuse)         (order)       (confirm)     (mutate)
```

- `internal/cluster` is the only package that talks to the Kubernetes API, behind the `cluster.Client` interface. `discover`, `snapshot` and `apply` take that interface; `mapping`, `probe`, `verdict`, `webhook`, `orphan`, `plan` and `render` are pure functions over `internal/model` types.
- `model.Snapshot` is one point-in-time read. A failed read is not an error: it marks the source `Unreadable`.
- `internal/cluster/clustertest.Fake` is the in-memory `Client` for unit tests. Its `Mutations` field records mutating calls, so a test can assert that a refusal changed nothing.

### How a verdict is reached

- Per finalizer: `DEAD`, `SLOW` or `UNKNOWN`. The target is clearable only if all its finalizers are `DEAD` (metadata and spec together for a namespace).
- `verdict.Strict` applies the vetoes first: unknown owner, unreadable liveness source, live signal. Only then does hard evidence give `DEAD`. (Score mode was removed in v0.2.0; `--verdict` is deprecated and accepts only `strict`.)
- The namespace `kubernetes` spec finalizer skips mapping, probing and the strategy: `verdict.NamespaceKubernetes` blames the unavailable aggregated APIServices instead, and every one of them must be proven gone.
- The dead signals: an aggregated APIService with `Available=False` whose backing Service does not exist (`probe.UnavailableAPIService`), and, for a finalizer that is otherwise unattributed (CRD or unknown owner), the absence of the workload the operator named with `--owner` (`probe.NamedWorkload`). Unavailable with an existing Service is `SLOW`: the server may come back with its stored data. A finalizer whose domain only ends in the group's name is not attributed to it. Local APIServices are never inferred dead, built-in finalizers are always treated as live, and CRD-owned finalizers get no evidence and stay `UNKNOWN`. These gaps are deliberate.

### Apply invariants

- The dry-run, the digest and apply all use the plan built by `planClear` in `internal/cli/run.go`; apply must never do something the dry-run did not show.
- The `--confirm` digest covers the target, every finalizer with its state and attribution (so an `--owner` claim), the `resourceVersion` and the orphans to delete. When given, it decides alone, also in a terminal. Changing what goes into `apply.Digest` invalidates printed confirmations.
- `apply.Execute` re-runs the whole diagnosis before each action and pins the `resourceVersion` it has just read. An orphan deletion is gated on the parent's verdict but pinned to the orphan's own `resourceVersion`. Only objects whose every owner UID is the target count as orphans.
- Before the gate, `mayPerform` checks the permission for every action (SelfSubjectAccessReview). A plan with several actions is then rehearsed with a server-side dry run, so it cannot stop halfway on an admission rule. A 409 Conflict is retried from a fresh diagnosis, at most three attempts.
- `webhook.Blocks` is asked per action: a metadata clear is an UPDATE of the object, a namespace spec clear an UPDATE of its `finalize` subresource. It matches rules, scope and selectors as the API server does; labels it could not read select.
- Order: delete orphans, clear metadata finalizers, then a namespace's spec finalizers through `/finalize`, `kubernetes` last. Only the named finalizer is removed; others are kept.

### Contracts to keep

- Exit codes `0`/`1`/`2`/`3` are documented in `README.md` and used by scripts: `2` means stuck objects were found, `3` means refused.
- `cluster.PreferredResources` tolerates partial discovery. Use it instead of `Client.ServerPreferredResources`: a dead APIService, the main case this tool handles, makes the raw call return an error.

Code comments cite `verdict-engine.md`, `safety-model.md` and "design §N". Those documents are not in this repository.

## Conventions

- `internal/verdict`, `internal/apply`, `internal/plan` and `internal/webhook` are the trust surface. Changes there need tests and a clear description in the PR. Coverage target: at least 80% overall, about 100% for `internal/verdict`.
- `tools/go.mod` is a separate module that pins `kind`, `govulncheck` and `setup-envtest`; run them with `go tool -modfile=tools/go.mod <tool>`. The golangci-lint version is pinned in `ci.yml` and needs a manual bump.
- `k8s.io/*` modules must be bumped together.

## Releases

Pushing a `v*` tag runs CI, then GoReleaser, which creates a **draft** GitHub release and updates the Homebrew cask. Publishing the draft triggers the krew-index PR. See `RELEASING.md`.
