---
name: ffkube-testing
description: How to write, choose, run and debug tests in the ffkube project, including the cluster tests with a real API server, the ffmpeg tests, race detector, coverage and the test, lint and security jobs in .github/workflows. Use it whenever a behaviour of this project is added or fixed (every fix needs a test here), when a test or the pipeline fails, is slow or flaky, when asked "is this tested?" or "do we need more tests?", and before changing newJob or the flags of ffkube-converter. For a full quality report use ffkube-quality-review. Not for tests of other projects.
---

# Testing ffkube

A mistake here can delete someone's originals, and not everyone who
reviews it reads Go fluently. So the tests are the main evidence that a change works.

## Choose the lowest level that can fail for the right reason

| What changed | Test | Needs | Time |
|---|---|---|---|
| Which tracks, codec, size, skip rule | `internal/plan/plan_test.go`, table with an invented `media.Info` | nothing | ms |
| Profile rules | `internal/profile/profile_test.go` | nothing | ms |
| ffprobe output, language codes | `internal/media/probe_test.go` | nothing | ms |
| Encoding, verification, moving, resuming | `internal/convert/convert_test.go`, real ffmpeg with generated clips | ffmpeg, libx265 | 2 to 3 min for all, seconds with `-run` |
| Failure in the middle | same, with `e.fakeFFmpeg("shell script")` | sh | ms |
| Queue order, free nodes, paths, names | `internal/controller/unit_test.go`, plain functions | nothing | ms |
| Anything that depends on Kubernetes | `internal/controller/cluster_test.go` | cluster programs | 1 min for all |
| Time, such as a schedule | `internal/controller/schedule_test.go`, table with `now` | nothing | ms |
| A Job that Kubernetes refuses | `internal/controller/refused_test.go` | nothing; one test: cluster programs | ms |
| A share that hangs | `share_test.go` in `controller` and `convert`, with `synctest` | nothing | ms |
| Which crf | `internal/plan/crf_test.go` for the search, `internal/convert/crf_test.go` with real ffmpeg | nothing / ffmpeg | ms / s |
| `newJob`, flags or exit codes | contract test, see below | go | 2 s |
| `charts/` | `internal/controller/chart_test.go`; skipped without `HELM`, use `make test` | helm | 3 s |
| Files in `config/` and `profiles/` | manifest test, see below | cluster programs | 6 s |

If a rule can only be tested through the cluster, first try to move it into a
plain function that takes lists and returns a decision, like `candidates` or
`freeNodes`.

## Rules

- **See the test fail first.** For a fix, run the new test without the fix. For
  new code, break the code on purpose once. A test that never failed may test
  nothing. Say in the report that this was done.
- **Check results, not calls.** Compare what is on disk, in the status or in the
  plan. Do not check that some function was called.
- **After a failure, also check that nothing was harmed**: `e.untouched()` for
  the source. This is the most important assertion in this project.
- **Interruptions are a feature.** A new step in `internal/convert/files.go` gets
  a case in `TestResume` that stops right after it.
- Never compare error *texts* that come from Go, ffmpeg or Kubernetes. Use
  `errors.Is`. Own messages may be compared if the user reads them.
- Standard `testing` only, no testify, Ginkgo or mocks. Tables need a `name`
  if the input does not explain itself. The message shows got and want.
- `t.Parallel()`, `t.TempDir()`, `t.Context()`. No fixed ports: listen on port
  0. (18080 and 18081 in `cluster_test.go` are the exception, so two checkouts
  cannot run that test at the same moment.)
- Time is an argument (`now time.Time`), as in `settled` and `PruneTrash`. For
  code that waits on timers without files, processes or network, use
  [`testing/synctest`](https://go.dev/blog/testing-time).
- The fake client only for what a real API server cannot be made to do: return a
  chosen error, answer with old data, or count requests (`refused_test.go`,
  `long_queue_test.go`). It has no defaults, validation, Job controller or garbage
  collection, so it never shows that something works.
- A new profile rule gets a valid and an invalid case in `TestProfileRulesAgree`, which
  asks the converter and the API server. Also try `0`, `0s` and an empty list: there
  the two once differed without anyone noticing.

## Cluster tests

They use the real API server, scheduler, Job controller and garbage collector,
and the shipped CRDs and permissions. Nodes are simulated: the test plays
kubelet with `c.end(pod, exitCode, report)` and `c.removeTerminating()`.

- **Without `KUBEBUILDER_ASSETS` they are skipped and the result is still
  "ok".** Use `make test`, or:

  ```sh
  make test-tools
  KUBEBUILDER_ASSETS=$(make -s print-assets) go test -count=1 -run TestSuspend -v ./internal/controller
  ```

- Start with `startCluster(t, "short-name")`. It gives the test its own
  namespace, workers and operator, so all tests can run in parallel.
- Wait with `c.eventually("what is expected", func() (bool, string) {...})`. The
  string is printed on timeout, so return the state that was really seen.
  `time.Sleep` is right only for proving that something does *not* happen; then
  sleep a multiple of `minScanInterval`.
- `t.Log("a sentence")` before each step turns a long test into a readable
  scenario. A new, independent behaviour gets its own test instead of another
  step at the end of `TestQueue`.

## Trial with real pods

No automatic test runs real pods with real ffmpeg together. After larger changes
to `newJob`, the image or the progress report, follow `config/local/README.md`
on a local one-node cluster. This once showed a progress display that froze at
the last subtitle, which all tests had missed.

## Agreements between files

- `internal/controller/contract_test.go` builds `ffkube-converter` and runs it with
  the arguments of `newJob`. Without it, a renamed flag would pass every other
  test and let every conversion fail in the cluster. Extend it when a flag is
  added. Exit codes and the progress port are constants in
  `internal/convert/report.go`, used by both programs. It does not ask an API server:
  after any change in `newJob` also run a cluster test, such as `-run TestSuspend`.
  Exit codes in the wrong order once passed here, and Kubernetes refused every Job.
- `internal/controller/manifests_test.go` applies the profiles and samples with
  strict field checking, and finds typos and samples that no longer match the CRD.
- `profiles/example-all-options.yaml` must have every option.
  `TestExamplesHaveEveryOption` fails if a new one is missing.

## ffmpeg version

The tests must use the ffmpeg of the image: `make ffmpeg`, then
`export PATH="$(make -s print-ffmpeg):$PATH"`; `make test` does both. To upgrade,
change the tag and digest in the `Dockerfile`, run all tests in
`internal/convert`, and compare the speed in a container with a CPU limit. New
versions may print new messages for normal files, which would show up as a
warning on every conversion; see `harmless` in `internal/convert/ffmpeg.go`.

## Race detector

Finds two goroutines that use the same variable without protection. It only
sees what the tests execute, and needs a C compiler. `make test-race` runs all, or by part:

```sh
go test -race -count=1 ./internal/media ./internal/plan ./internal/profile ./internal/convert
KUBEBUILDER_ASSETS=$(make -s print-assets) go test -race -count=1 -parallel 2 -timeout 20m ./internal/controller
```

Run it after changes that involve goroutines, shared fields or the
reconcilers. It needs several times the memory
([docs](https://go.dev/doc/articles/race_detector)), so run the two commands
one after the other. A reported race is always a bug, even if the test passes
the second time.

## Coverage

Coverage shows what surely is *not* tested. It does not show that the rest is
right: the converter's flags had 0% and nobody noticed, while the file handling
with 89% is tested far better than the number says.

- There is no target. Do not write tests to raise a number. Read the list of
  uncovered lines and ask for each: could this lose a file, block the queue or
  hide a problem? If not, for example a bare `return err` after a write, leave it.
- Orientation from Google: 60% acceptable, 75% commendable, 90% exemplary.
  `plan` should stay above 95%, because it is pure logic and easy to test.
- `cmd/ffkube-operator` shows 0% although `TestProgramWithShippedDeployment`
  starts it, because it runs as a separate program. The same is true for
  `cmd/ffkube-converter` and the contract test.

```sh
go test -coverprofile=$TMPDIR/c.out ./internal/plan && go tool cover -func=$TMPDIR/c.out
```

## A test fails only sometimes

First find out whether the machine was overloaded: run the test alone with
`-count=5` (cluster tests: a shell loop with `-count=1`, because their namespace
exists only once per control plane), then the package with `-parallel 1`. If it still fails sometimes,
treat it as a real bug in the operator until shown otherwise; users have slow
API servers too. Never fix it by a longer timeout without knowing the cause, and
never by a retry in CI.

## Pipeline

`references/ci.md` lists the jobs, which of them block, and how a release runs. Read it
before editing anything in `.github/workflows`.
