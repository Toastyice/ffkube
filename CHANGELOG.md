# Changelog

Versions follow [Semantic Versioning](https://semver.org). Before 1.0, a new minor
version (0.x) may contain breaking changes; they are listed here with what to do.

A release is a Git tag such as `v0.1.0`. It is also the tag of both images and,
without the `v`, the version of the Helm chart.

## 0.4.0

Not tested yet: `publish: Folder` in a real cluster with a real NAS. The automatic tests cover it with a real API
server and simulated nodes.

Profiles and libraries for 0.3.0 work without a change. Without the new setting, each file is still published as soon
as it is converted. Conversions that run during the upgrade are finished.

If you install the CRDs yourself (`crds.install: false`), install the new ones before the operator.

- New, off by default: `publish: Folder` in a library publishes all files of a folder together, once each is converted.
  Other programs that watch the output then never see an incomplete folder. See
  [Publish a folder as a whole](https://github.com/Toastyice/ffkube/blob/v0.4.0/docs/usage.md#publish-a-folder-as-a-whole)

## 0.3.0

Not tested yet: several conversions per node in a real cluster. The automatic tests cover it with a real scheduler
and simulated nodes.

Profiles and libraries for 0.2.0 work without a change, and the CRDs are the same. Without a new setting, a node still
runs one conversion at a time. Those that run during the upgrade are finished.

- New, off by default: large nodes can run several conversions at the same time, with the label
  `ffkube.io/max-conversions` on a node or `conversion.perNode` for all. Each one needs its own memory. See
  [Several conversions on one node](https://github.com/Toastyice/ffkube/blob/v0.3.0/docs/install.md#several-conversions-on-one-node)
- Changed: a conversion reserves 2 GiB of memory by default instead of 3 GiB. The limit is still 8 GiB. For 4K, set
  more in the profile, or `conversion.memory: 3Gi` for the old value

## 0.2.0

Not tested yet: the new features below in a real cluster with a real NAS. The automatic tests cover them, on amd64 and
arm64.

Profiles and libraries for 0.1.0 work without a change. If you install the CRDs yourself (`crds.install: false`),
install the new one, `ffmpegjobs.ffkube.io`, before the operator. Without it, the operator converts nothing.

- New: an `FFmpegJob` converts one file, once, with a profile and without a library. The original stays where it
  is. It goes ahead of waiting library files. See [One file, once](https://github.com/Toastyice/ffkube/blob/v0.2.0/docs/usage.md#one-file-once)
- New, off by default: an `FFmpegJob` can run ffmpeg with your own arguments, without access to the network and without
  write access to the share. See [Your own ffmpeg arguments](https://github.com/Toastyice/ffkube/blob/v0.2.0/docs/usage.md#your-own-ffmpeg-arguments)
- New: a profile chooses the audio and subtitle track that starts by itself, with `defaultLanguages`. See
  [Default tracks](https://github.com/Toastyice/ffkube/blob/v0.2.0/docs/profiles.md#default-tracks)
- New, off by default: `blackBars: Crop` in a profile cuts off black bars, and checks in every frame that
  nothing else is lost. See [Black bars](https://github.com/Toastyice/ffkube/blob/v0.2.0/docs/profiles.md#black-bars)
- New, off by default: `hdr: ToneMap` in a profile turns HDR10, HDR10+ and HLG into normal videos, for screens without
  HDR. See [HDR to SDR](https://github.com/Toastyice/ffkube/blob/v0.2.0/docs/profiles.md#hdr-to-sdr)
- New, off by default: `audio.loudness` in a profile brings converted tracks to the same loudness in every file. See
  [Loudness](https://github.com/Toastyice/ffkube/blob/v0.2.0/docs/profiles.md#loudness)
- New, off by default: `maxConversions` in a library limits how many of its files are converted at the same time. See
  [Only some nodes for a library](https://github.com/Toastyice/ffkube/blob/v0.2.0/docs/usage.md#only-some-nodes-for-a-library)
- New, off by default: `denoise` in a profile removes noise, which makes files smaller. See [Noise](https://github.com/Toastyice/ffkube/blob/v0.2.0/docs/profiles.md#noise)
- New: files without a video, such as music, podcasts and audiobooks, with the containers `opus`, `m4a`, `mp3` and `flac`. Tags,
  covers and chapters are kept as far as the format can store them. See
  [Music, podcasts and audiobooks](https://github.com/Toastyice/ffkube/blob/v0.2.0/docs/profiles.md#music-podcasts-and-audiobooks)
- New: audio tracks can become `mp3`
- Fixed: files that do not say how long they are could count as cut off, because ffprobe only guessed the length
- Fixed: a WAV file that was cut off, for example by a copy that stopped, was converted as if it was complete. Now it is
  refused
- New metrics, dashboard panels and an example alert for `FFmpegJob`s
- `ffkube-converter` has the option `--id` for several requests with the same source, and needs no `--trash`
  with `--keep-original`

## 0.1.0

The first version that is not a test release. It is still young, so try it with copies of your files first. Not
tested yet: the new features below in a real cluster with a real NAS, and arm64 on a real node. The automatic tests cover
them, on both architectures.

Profiles and libraries for 0.1.0-rc.3 work without a change. If you come from rc.1 or rc.2, read "Before you
upgrade" [in the section of rc.3](https://github.com/Toastyice/ffkube/blob/main/CHANGELOG.md#010-rc3).

- Every release has the complete source code of the ffmpeg in its image, as its license asks
- `targetVMAF` in a profile chooses the `crf` for each file, by encoding short samples and measuring how
  close they look to the original. Read [its limits](https://github.com/Toastyice/ffkube/blob/v0.1.0/docs/profiles.md#a-crf-for-each-file) first, above all for anime
- Libraries can be on different shares, with `media.moreClaims` in the chart and `claim` in the library
- Libraries can start conversions only at certain times, such as at night, with `schedule`
- An example of an alert for failed files, and how to send it to ntfy or by email
- Images for arm64, with the same versions of ffmpeg and its encoders
- Fixed: if Kubernetes refused the Job of one file, for example because of a policy or a quota, the
  whole queue stopped and only the log said why. Now the next file starts, and the message
  of the refused one shows the reason. It is tried again after 5 minutes
- Fixed: if the NAS restarted while a file was read, a healthy file could count as damaged or
  as wrongly converted, and was not tried again. The original was never touched
- Fixed: if a conversion was interrupted just before publishing, and a backup tool had added a hard link to
  the result in the staging folder, the result was deleted and reported as a success. The original
  could then be the only copy, in the trash
- Fixed: a crash of the converter counted as wrong usage. It was not tried again, and the message did not say
  what had happened. The exit code of `ffkube-converter` for wrong usage is now 64 instead of 2
- Fixed: `kubectl apply` accepted `maxDurationDrift: 0s`, which then stopped the library. In a local
  profile file, an empty list in `skip`, such as `codecs: []`, skipped every file and is now refused
- Fixed: with very long paths, the result of a good conversion could not be read, and the statistics missed it.
  Now the paths that do not fit are left out, and only the log has them
- Fixed: if the share was full, the unfinished copy stayed in the staging folder and kept it full
- The message of a library also counts empty files. Before, they were skipped without a word
- Fixed: the metric `ffkube_transcodes` was incomplete for a moment at every update
- Fixed: if the first packet of a track has no time, the track seemed to start at 0
- If the operator cannot reach the conversions, asking for their progress holds up the other updates less
- A share that does not answer is now noticed after one to two minutes. The library is not `Ready`, with the
  reason `ShareNotAnswering`, and running conversions say that they wait. Before, all libraries
  silently stopped looking for files

## 0.1.0-rc.3

A test release with more ways to say which files need no conversion. Profiles with `skip` must be
changed. Not tested yet: real files with TrueHD Atmos or DTS:X.

**Before you upgrade:** `skip` in a profile is now a list. The operator cannot read *any* profile while
one with the old form is stored, and Flux cannot replace it. So:

1. Change the form in your files:

   ```yaml
   # before                # now
   skip:                   skip:
     codecs: [hevc]          - codecs: [hevc]
     maxSize: 500Mi            maxSize: 500Mi
   ```

2. Delete the profiles that have `skip`: `kubectl -n ffkube delete transcodeprofile NAME`. Nothing new
   starts without them; running conversions finish.
3. Upgrade ffkube, then apply the changed profiles.

If you upgraded first, delete these profiles and apply the changed ones.

- `skip` has up to 10 rules, and new options: `maxBitrate`, `minWidth`, `maxWidth`, `maxDuration`,
  `pixelFormats`, `containers`, `hdr`, `audioCodecs`, `audio` (Atmos and DTS:X) and `interlaced`.
  `codecs` and `maxSize` are no longer required
- Dolby Vision, HDR10+ and HLG can be moved to the output unchanged with `skip`, instead of being refused
- Libraries can leave files out with `exclude`, `minSize` and `minAge`
- Fixed: an FFV1 conversion was accepted although ffmpeg had repaired damaged pictures of the
  original and only gave a warning. Such a file is now refused

## 0.1.0-rc.2

A test release with three new ways to convert. Profiles for 0.1.0-rc.1 work without a change.
Not tested yet: files of full length and 4K with the new ones, programs for editing, TVs and
phones.

- ProRes for editing, in the block `prores` with the profiles Proxy, LT, Standard and HQ. Its
  files are many times larger than the source, so the profile must say how much local disk
  a result may use, in `resources.scratch`
- Lossless FFV1 for archives, in the block `video.ffv1`. Every result is decoded again and
  compared with the original, pixel by pixel. Needs `resources.scratch`
- `video.copy: {}` changes only the container and leaves the video as it is. The copy must
  have the same frames, times and checksum. Files that would lose something are refused
- `minSavingPercent` no longer keeps an original video that cannot be copied without a loss,
  and checks the copy as strictly as `video.copy`
- A recording that starts in the middle of a scene keeps its first frames when its video is
  copied
- MOV files for programs that edit videos, with `container: mov`, and uncompressed audio with
  the codec `pcm`
- `resources.scratch` in a profile sets the local disk for a result. A conversion of any kind
  that gets too large for its disk now stops with a message, instead of being removed by
  Kubernetes and tried again
- Fixed: `convertLossless` to `flac` cut audio with 32 bits or floating point to 24 bits. Such
  tracks are now copied with a warning, or the file is refused
- Fixed: if `minSavingPercent` kept the original video, some H.265 recordings (`.ts`) were
  damaged in MP4 without a message
- Fixed: a finished HDR10 conversion was thrown away if the original did not name its colour
  range
- MKV refuses a few rare kinds of PCM that ffmpeg cannot store there, instead of trying again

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
