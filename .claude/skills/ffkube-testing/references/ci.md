# Pipeline

GitHub Actions, on every push to `main` and every pull request.

| Job in `.github/workflows/ci.yml` | Does |
|---|---|
| `lint` | format, vet, golangci-lint, tidy, generated files, `govulncheck` |
| `converter` | all tests except the operator's, with real ffmpeg |
| `operator` | cluster tests and chart |
| `images` | builds both images and starts the programs |
| `ffmpeg-sources` | collects the sources of ffmpeg, only after a change of its version |

- `converter`, `operator` and `images` run on amd64 and arm64, the tests with `-race`.
- Everything blocks except `govulncheck`, which only warns: a new hole is not the fault
  of the current change. The fix is usually a rebuild with the newest Go patch release,
  see `ffkube-go`.
- The version of golangci-lint is fixed, because new releases bring new findings. Its rules
  are in `.golangci.yml`.
- Actions are named by commit, with the version as a comment. Keep that. A job
  gets only the `permissions` that it needs.
- Check a change with `go run github.com/rhysd/actionlint/cmd/actionlint@latest`.
- A machine for arm64 is slower. A test that fails only there usually depends on
  timing or on the exact bytes of an encoder.

## Release

`release.yml` runs on a tag such as `v0.1.0`. **Never push a tag unless the maintainer has
asked for a release.** The order matters:

1. All of CI.
2. `prepare`: the text from `CHANGELOG.md`, and the sources of ffmpeg.
3. `images`: each architecture on its own machine, pushed without a tag.
4. `publish`: package the chart, create the release page as a draft with the sources, tag the
   images, check that anyone can download them, push the chart, show the page.

What can fail comes before what others can see. Never publish the chart unless both images
can be downloaded: it would install, and then nothing would start. The license of ffmpeg asks for the
sources, so no image may be public without them. The workflow cannot be tried without
a release: run the shell lines of a changed step locally, with a script in place of `gh`.

## Not worth adding here

- A coverage threshold. It leads to tests that execute code and check nothing.
- Fuzzing in the pipeline. The input comes through ffprobe, which does the risky
  parsing. If `Tracks.add` or `convert.Report` get more complicated, a short
  local run with `go test -fuzz` is enough.
