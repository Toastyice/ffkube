# Development

Needs Go 1.27. The converter needs `ffmpeg` (with libx265, libsvtav1, libx264 and libvpx) and `ffprobe` on the
`PATH`; `make ffmpeg` downloads the version that the image uses.

```sh
make build     # both programs, into bin/
make images    # both container images, needs Docker
make test      # downloads ffmpeg and Kubernetes test programs on first use
```

There are two images. `operator` watches folders and starts Jobs. `converter`
runs in the Jobs and contains ffmpeg. The ffmpeg version is set in the
`Dockerfile` and nowhere else.

If `/tmp` is small, set `TMPDIR` and `GOTMPDIR` to a folder with more space.

## Tests

`make test` runs everything: conversions with real ffmpeg and short generated clips, and
the operator against a real API server, scheduler and Job controller, without Docker. It
needs Linux on amd64 or arm64 and takes a few minutes. After a change in `api/`, run `make generate`
and commit the result.

CI also runs the tests with the race detector (`make test-race`, needs a C compiler) and
[golangci-lint](https://golangci-lint.run/docs/welcome/install/local/) v2.16.0. Run `golangci-lint run`
before a push to see the same findings.

A mistake here can cost someone their originals. So every fix comes with a test that fails
without it.

## Claude Code

`.claude/skills/` has the rules of this project for [Claude Code](https://code.claude.com/docs/en/skills), which
wrote most of it: how the Go code, the Kubernetes side and the tests are done, and why. They are
worth reading without it too. A change that makes one of them wrong also corrects it.

## Layout

| Path | Content |
|---|---|
| `profiles/` | Conversion rules for anime and gameplay, and an example with every option |
| `api/v1alpha1/` | Kubernetes API types |
| `internal/plan/` | Rules to ffmpeg arguments |
| `internal/media/` | Reading files with ffprobe |
| `internal/convert/` | Encoding, verification, safe publishing |
| `internal/controller/` | Scanning, queue, Jobs |
| `config/` | Deployment files and samples |

## Release

A Git tag such as `v0.1.0` builds both images and the chart and publishes them on
`ghcr.io`. Before that, move the entries of `CHANGELOG.md` from "Unreleased" to a section
with the version, such as `## 0.1.0`; it becomes the text of the release.

The release page stays a draft until the images and the chart are there. The chart is only published if both images
can be downloaded without a login. If a step fails, repair the
cause and use "Re-run failed jobs" on GitHub.

A release also has the complete source code of the ffmpeg in the converter image, because the
GPL asks for it. `make ffmpeg-sources` collects it: about 700 MB, with every checksum compared. CI does
this after a change of the ffmpeg version, so a source that has disappeared is noticed then.
