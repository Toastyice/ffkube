# Where good sources disagree, and what this project does

Reason behind most choices: a small project with no outside users of
the Go code. Advice for large teams or public libraries costs more than it
gives here.

## Go

| Topic | Sources | Here |
|---|---|---|
| Wrapping errors with `%w` | [Go blog](https://go.dev/blog/go1.13-errors): wrapping makes the cause part of your API, so do it only on purpose. [Uber](https://github.com/uber-go/guide/blob/master/style.md): `%w` by default. [Google](https://google.github.io/styleguide/go/best-practices#error-handling): `%w` at the end, except that a sentinel goes first. | `%w` freely, since nobody outside imports this code. Sentinel first. |
| Assertion libraries | [Go wiki](https://go.dev/wiki/TestComments) and Google: none. Uber's examples use testify. Kubebuilder generates Ginkgo and Gomega. | Standard `testing` only. One style, no extra dependency, and the reader learns only one thing. |
| Doc comments | Wiki and Google: on every exported name. | Only where the name is not enough. The rule serves public packages; here `internal/` has no outside readers. |
| Function length | Wiki: no limit. Many linters: 40 to 60 lines. | No limit. Cognitive complexity over 20 is a reason to look, not to split. |
| `init()` | Uber: avoid. controller-runtime documents metrics registration in `init()`. | Only for metrics and scheme registration. |
| Globals that change | Uber: avoid, inject instead. | Followed for new code. |
| Interfaces "for testing" | Older articles: one per dependency. Wiki and Google: the consumer defines them, only when needed. | None so far. |
| `/pkg`, `golang-standards/project-layout` | Popular, but not official. [go.dev](https://go.dev/doc/modules/layout): `cmd/` and `internal/`. | go.dev. |
| Log messages | [Kubernetes](https://github.com/kubernetes/community/blob/master/contributors/devel/sig-instrumentation/logging.md): start with a capital. Go errors: lowercase. | Lowercase for both. Pure taste, but consistent. |
| Coverage target | [Google](https://testing.googleblog.com/2020/08/code-coverage-best-practices.html): 60% acceptable, 75% commendable, 90% exemplary, but no number fits everything. | No gate. Look at what is not covered. |

Outdated advice that is still common: `tc := tc` in loops (not needed since
1.22), `pkg/errors` (use `%w`), `tools.go` (use the `tool` line in `go.mod`,
1.24), `GOMAXPROCS` libraries (since 1.25 Go respects the CPU limit; the
operator sets only a CPU *request* on conversions, so they use all cores on
purpose), `golint` (abandoned).

## Kubernetes

| Topic | Sources | Here |
|---|---|---|
| `status.phase` | [API conventions](https://github.com/kubernetes/community/blob/master/contributors/devel/sig-architecture/api-conventions.md#typical-status-properties): deprecated, use conditions. Pod and most batch tools still show a phase. | `Transcode` keeps `phase`: one file is in exactly one state and it reads well in `kubectl get`. `MediaLibrary` uses a `Ready` condition. Do not add a second phase. |
| Durations | API conventions: integer with unit in the name (`timeoutSeconds`). Flux, cert-manager and others: `metav1.Duration`. | `metav1.Duration` ("168h"), like Flux. |
| One kind per controller | [controller-runtime FAQ](https://github.com/kubernetes-sigs/controller-runtime/blob/main/FAQ.md). | `QueueReconciler` watches five kinds on purpose: handing out nodes needs one decision at a time. |
| Test client | FAQ and [Kubebuilder](https://book.kubebuilder.io/reference/envtest): envtest, not the fake client. | A real API server, scheduler and Job controller. The fake client only for errors, old answers and counting requests. |
| Conversion webhooks, OLM bundles, a CRD for the operator's settings, metrics behind authentication | [Operator SDK](https://sdk.operatorframework.io/docs/best-practices/) and Kubebuilder. | Not used. For operators that others install. |
| CRD linting with kube-api-linter | Used by Kubernetes itself. | Not used: needs a self-built golangci-lint and has no releases. |
