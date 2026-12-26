# Looked at and accepted

State: 26 December 2026, commit 09107b4. Do not report these again unless the
circumstances changed. Remove an entry when it no longer applies.

## Linters that were tried and left out

| Linter | Result | Why it is off |
|---|---|---|
| `errcheck` on `Close`, `RemoveAll`, `Fprint` | 10 | Closing a file that was only read. Where it matters, `copyFile` and `writeSynced` do check. Preset `std-error-handling`. |
| `gosec` | 42 | Warns about variable paths, starting programs and file modes, which is what this program is for. |
| `nilerr` | 5 | Reconcilers turn a user's mistake into a status and return no error. That is intended. |
| `revive` | 49 | Mostly missing doc comments on names that only this project sees. |
| `modernize` | 36 | `ptr.To` to `new`, and shorter `ObjectMeta`. Taste. `go fix -diff ./...` shows them. |
| `goconst`, `funlen`, `gocyclo` | 27 | Repeated words and length say little here. `gocognit` is used instead. |

## Code

- Long or complex on purpose: `profile.validate` (list of checks), `newJob`
  (one literal), `Convert` and `job.finish` (steps whose order protects the
  originals; splitting them would hide it).
- Coverage: `controller` 92%, `convert` 89%, `media` 94%, `plan` 99%, `profile` 98%. In `convert` the rest is mostly
  `return err` after a failed write or rename.
- `cmd/ffkube-operator` and `cmd/ffkube-converter` with 0%: measured wrongly, see the testing skill.
- `status.phase` on `Transcode`, `metav1.Duration`, a queue controller that
  watches five kinds, metrics registered in `init`: see `references/choices.md`
  in `ffkube-go`.
- `go test ./...` without `KUBEBUILDER_ASSETS` skips the cluster tests.
  `make test` and CI set it.
- An explicit 0 in a profile: refused by the CRD, "not set" for the converter.
- 8 direct dependencies, no known vulnerabilities, no finding of the linter.
- No readiness probe: one replica, no Service in front of it.
- `github.com/prometheus/client_golang` and `k8s.io/*` are behind the newest
  release, because they follow `controller-runtime`.
