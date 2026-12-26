# Terms, explained for someone from operations

| Term | Explanation |
|---|---|
| package | A folder of Go files that belong together. Other folders see only the names that start with a capital letter. |
| `internal/` | Code below it cannot be imported by other projects. So it may change freely. |
| module, `go.mod` | The project and its list of dependencies with versions, like a lock file. |
| indirect dependency | Needed by a dependency, not by this project itself. |
| `gofmt` | The one official code format. No discussion about style. |
| `go vet` | Built-in check for likely mistakes. |
| linter, `golangci-lint` | Runs many such checks, like `shellcheck` or `hadolint`. |
| `govulncheck` | Compares dependencies with a list of known security holes, and reports only those whose code is really called. |
| coverage | Share of the code that ran during the tests. Says what is surely untested, not what is correct. |
| race | Two parts of a program use the same data at the same time without a lock. Fails rarely and at random. |
| goroutine | A task that runs next to others in the same process. Like a very cheap thread. |
| context, `ctx` | Handed from function to function to say "stop now", for example when the pod is terminated. |
| wrapping an error, `%w` | Adds an explanation to an error, but keeps the original recognisable for the code. |
| sentinel error | A named error such as `ErrVerify`, so that code can react to it without reading the text. |
| cognitive complexity | Counts nested and branching logic in a function. High means hard to follow, not wrong. |
| reconcile | One pass of the operator: look at the actual state, compare with the desired one, do the next step. |
| cache (controller) | A local copy of cluster objects, kept up to date by a watch. Can be seconds old. |
| finalizer | A note on an object that says "do not delete me until I am removed". If the operator is gone, the object stays in `Terminating`. |
| owner reference | "Belongs to". If the owner is deleted, Kubernetes deletes the object too. |
| condition | An entry in `status` such as `Ready=False, reason ProfileNotFound`. |
| CEL rule | A small check inside the CRD, run by the API server at `kubectl apply`. |
| envtest | A real API server and etcd for tests, without nodes. |
| contract test | Runs both sides of an agreement together, here the operator's Job arguments with the real converter. |
| mutation | Break the code on purpose and see whether a test notices. |
