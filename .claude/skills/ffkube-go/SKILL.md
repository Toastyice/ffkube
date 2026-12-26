---
name: ffkube-go
description: Rules for writing or changing Go code in the ffkube project (module github.com/Toastyice/ffkube; cmd/, internal/convert, internal/media, internal/plan, internal/profile, internal/controller, api/). Use it before writing, refactoring or fixing any .go file here, adding a flag, an error, a goroutine, an ffmpeg or ffprobe call, a package or a dependency, or upgrading Go or a module, even if the request only describes the behaviour ("make the converter skip samples") and never says Go. For reconcilers, CRDs and manifests also load ffkube-kubernetes; for tests, ffkube-testing. Not for other Go projects.
---

# Go in ffkube

The people who run this know Kubernetes better than Go. So the code must stay
small, predictable and explainable: prefer the obvious version over the clever one,
and one way of doing a thing over two.

Go 1.27, standard library first. Go is in `~/sdk/go*/bin` and may not be on
`PATH`. If `/tmp` is small, set `TMPDIR` and `GOTMPDIR` to a folder below
`~/.cache` before building or testing.

## Where code goes

| Package | Job | Must not |
|---|---|---|
| `api/v1alpha1` | Kubernetes types and their constants | import other project packages |
| `internal/plan` | decides *what* to do with a file: pure input to output | touch files, processes, time or network |
| `internal/media` | reads facts with ffprobe | decide anything |
| `internal/profile` | loads, defaults and validates profiles | |
| `internal/convert` | does the work: encode, verify, move files safely | import `client-go`, `controller-runtime` or `internal/controller` |
| `internal/controller` | the operator | encode or move media files |
| `cmd/*` | flags, wiring, exit code | contain rules worth testing |

- A new conversion rule goes into `plan`, because there it can be tested in
  milliseconds without a video. If a rule needs a new fact, `media` reads it
  and `plan` receives it.
- `convert` stays free of Kubernetes clients, so that `ffkube-converter` also
  works on a laptop and the container that parses untrusted files stays small.
  This must print nothing:
  `go list -deps ./cmd/ffkube-converter | grep -E '^(k8s.io/client-go|sigs.k8s.io/controller-runtime)'`
- Do not add `pkg/`, `utils`, `common` or `helpers`. Everything stays below
  `internal/`, which keeps it free to change
  ([module layout](https://go.dev/doc/modules/layout)). Split a package when
  it has two jobs, not when it has many lines.
- Do not add an interface for a single implementation. Tests here replace the
  program (`Converter.FFmpeg`), the HTTP transport (`Options.HTTP`) or the
  whole cluster instead
  ([Go wiki](https://go.dev/wiki/CodeReviewComments#interfaces)).

## Errors decide what happens to a file

The exit code and the `Permanent` list decide whether Kubernetes tries a file
again. A wrong class either repeats hours of encoding for nothing or gives up
because the NAS restarted.

- **A new failure needs a class.** If a retry can never help, wrap one of the
  sentinel errors (`ErrBadInput`, `plan.ErrUnsupported`, ...), or add one *and*
  add it to `Permanent()` in `internal/convert/convert.go`. Leave I/O errors
  unmarked; they are retried.
- Wrap with `%w` if a caller may need to recognise the cause, sentinel first.
  Compare with `errors.Is` or `errors.As`, never with `==` or message text.
  Texts change without notice, as the JSON error texts did in Go 1.27
  ([release notes](https://go.dev/doc/go1.27)).

  ```go
  return fmt.Errorf("%w: file is empty", ErrBadInput) // good: will not be retried
  return fmt.Errorf("bad input: file is empty")       // bad: retried for hours
  ```

- **Keep 2 free as an exit code.** Go itself uses it for a crash. A crash is tried again
  and says so; wrong usage is 64 and is not.
- Say what was attempted, in lowercase, without "failed to":
  `fmt.Errorf("stage output: %w", err)`. These texts end up in
  `kubectl get transcodes -o wide`, so the last part must make sense to someone
  who has not read the code.
- Return an error or log it, not both, or one problem looks like two.
- Dropping an error is allowed if it cannot matter, but it must be visible:
  `_ = syncDir(dir)`, or a short comment. `strconv` results that default to 0,
  as in `media.Probe`, are fine.
- **Check cancellation before judging a file.** A killed ffmpeg looks like a
  damaged video. See `probeError` in `internal/media/probe.go`: first
  `ctx.Err()`, then the exit status.

## Processes, contexts, goroutines

- Pass `ctx` as the first argument to everything that waits, and use
  `exec.CommandContext`. Do not store it in a struct
  ([why](https://go.dev/blog/context-and-structs)); test helpers are the
  exception.
- Media files come from the internet. Give ffmpeg and ffprobe an argument
  slice, never a shell string; name files as `"file:" + path`, so that a name
  starting with `-` or `http:` is harmless; keep `-protocol_whitelist file`.
  Limit how much of an answer is read (`io.LimitReader`).
- Read all of stdout and stderr before `cmd.Wait()`, as `runFFmpeg` does.
  Otherwise the process can block on a full pipe, or output is lost.
- Whoever starts a goroutine also waits for it. Use `wg.Go(...)`, then
  `wg.Wait()`. One that lives as long as the process, like the progress server,
  needs a comment that says so.
- One exception: a call to the media share may never return, if the NAS is gone, and
  nothing can end it. It runs in a goroutine that nobody waits for, with a comment that
  says so; the caller waits with a time limit. Start no second one while the first
  still hangs. See `shareScan` in `internal/controller/share.go` and `ShareWatch` in
  `internal/convert/share.go`.
- Prefer returning values to sharing variables. A value that two goroutines do
  share needs a mutex or `sync/atomic`, and a run of the race detector (see the
  testing skill).

## Files on the share

An original may be the only copy. A pod can be killed between any two lines, and other
programs use the same folders.

- Never overwrite: `O_EXCL` to create, a hard link or `moveNoReplace` to publish.
- Write down what comes next in `state.json` (`job.save`) before doing it, so that
  the next run can tell how far this one came. Each step can be repeated.
- **Prove that a step was done; do not guess from a side effect.** The number of names
  of a file (`Nlink`) was once read as "published", but a backup tool can add a name too.
  The result was deleted. If in doubt, publish twice or stop with an error, but keep the file.

## Style that differs from habit

- `main` only does `os.Exit(run(...))`. `os.Exit` or `log.Fatal` anywhere else
  skips the `defer`s that remove scratch files and release locks.
- Comments say *why*, in one or two plain sentences: the NFS quirk, the crash
  between two steps. Do not repeat the name of the function. Doc comments are
  needed where the name does not tell everything, not on every export.
- Current Go: `min`/`max`, `slices`, `maps`, `cmp.Or`, `for i := range n`,
  `wg.Go`, `strings.CutPrefix`, `new(value)` instead of a new `ptr.To(value)`.
- Keep `ObjectMeta: metav1.ObjectMeta{Name: ...}`. Go 1.27 also allows
  `Pod{Name: ...}` and `go fix` proposes it, but all Kubernetes documentation
  uses the long form.
- One meaning per number or name: if a constant exists, use it, also inside
  strings. Values that the operator and `ffkube-converter` must agree on (exit
  codes, port, flags) belong in `internal/convert`, which both can import.
- In a profile, a number that is 0 means "not set" to the Go code. The CRD refuses an explicit
  0 where it makes no sense. This difference is known and harmless.
- Logs: short lowercase message, then pairs: `log.Info("queued", "file", f)`.
- No package variables that change at run time. Existing exceptions: metrics,
  and `minScanInterval` for tests. New code takes a parameter.
- A function may be long if it is flat: `newJob` is one big literal, `validate`
  is a list of checks. Split where the reader must keep several states in mind.

## Dependencies

Eight direct ones. Each is code that runs with access to the originals, and a
future update to look after. Before adding one, try the standard library or
twenty lines of code. If it is still needed, tell the maintainer what it is
for.

- Update `k8s.io/*` only together with `controller-runtime`: use the minor
  version that its own `go.mod` names
  (`go mod graph | grep '^sigs.k8s.io/controller-runtime@.* k8s.io/api@'`). A
  newer `k8s.io/api` alone can fail to compile or misbehave. Change
  `K8S_VERSION` and the `setup-envtest@` version in the `Makefile` in the same
  step.
- `go get PACKAGE@VERSION`, then `go mod tidy`, then all tests.
- A new Go patch release usually contains security fixes: raise the `go` line
  in `go.mod`. The images in the `Dockerfile` are fixed by checksum; Dependabot proposes
  newer ones as pull requests.
- `govulncheck` says what else needs an update. An indirect module can be
  raised alone: `go get golang.org/x/net@VERSION && go mod tidy`.

## Before saying it is done

```sh
gofmt -l api cmd internal   # must print nothing
go vet ./...
go mod tidy -diff           # must print nothing
make generate               # after changes in api/, then look at the diff in config/crd
make test                   # includes the cluster tests
```

Report which of these ran. For changes in `internal/convert` or
`internal/controller` that involve goroutines, also run the race detector.

`references/choices.md` explains where the well-known style guides disagree or
are outdated, and what was chosen here. Read it before changing one of these
conventions, or if the maintainer asks why something is done this way.
