# Changelog

Versions follow [Semantic Versioning](https://semver.org). Before 1.0, a new minor
version (0.x) may contain breaking changes; they are listed here with what to do.

A release is a Git tag such as `v0.1.0`. It is also the tag of both images and,
without the `v`, the version of the Helm chart.

## 0.1.0-rc.1

A test release of the first version, in use on one cluster. Try it with copies of your files
first. Not tested yet: a NAS that restarts or a disk that is full during a conversion.

It can do this:

- Converts videos to H.265, AV1, H.264 or VP9, one Kubernetes Job per file and at most one
  per node
- Verifies each result before the original moves to the trash
- Report mode, which only shows what would happen
- Typed x265 options in the profile, such as `aqMode`, `psyRd` and `deblock`
- AV1 with the encoder SVT-AV1 and its own typed options, in the block `svtav1`
- H.264 with the encoder x264 for old devices, in the block `x264`; `profile` and `level`
  limit a video to what a device can play
- VP9 with the encoder libvpx, in the block `vp9`, for devices that play VP9 but not AV1
- Converts HDR10 videos if the profile has `hdr: Keep`, and checks that the HDR data is kept
- Recognises interlaced videos, and refuses or deinterlaces them, if the profile has
  `interlaced`; `deinterlace` can also double the frame rate, restore the 24 pictures
  per second of films, and choose the ffmpeg filter
- Writes MKV or MP4 files; `subtitles.whenUnsupported: Fail` refuses a file whose
  subtitles would be lost
- Converts audio to Opus, AAC, AC-3, E-AC-3 or FLAC, with a separate bitrate for surround
  sound and an optional mix to stereo or 5.1. `audio.convertLossy` does this for tracks that
  are already compressed, such as DTS; `audio.addStereo` keeps surround sound and adds a
  stereo track
- CPU and memory per profile with `resources`; large files wait for a large node
  without holding up the others
- Refuses durations that the operator cannot read, such as `7d`; use `168h`
- Long queues: with 10,000 waiting files the operator needs about 130 MB and asks the API
  server for almost nothing. A Job and its log are removed an hour after a success or report
- Statistics per library: files converted and moved, size before and after, and the space
  saved, in `kubectl get medialibraries` and as metrics
- Grafana dashboard with the queue, failures, saved space and the speed of each worker
- Optional VMAF score, metrics, Helm chart
