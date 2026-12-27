<div align="center">

<img src="docs/icon.svg" alt="" width="112">

# ffkube

Converts your video library with ffmpeg on Kubernetes, one Job per file.

</div>

ffkube watches folders on a network share. Each new file is converted to H.265, AV1, H.264 or
VP9 on a free node, checked, and moved to the output folder. The original goes to the trash
only after that. It can also make ProRes for editing or lossless FFV1 for archives, or change only
the container.

- **Uses the whole cluster:** one conversion per node, or several on large ones, with idle CPU only
- **Careful with originals:** compares length, tracks and codecs before anything is
  replaced, and continues safely after a crash or a restarted node
- **Shows first, converts later:** report mode lists what would happen and changes nothing
- **Kubernetes only:** profiles and libraries are YAML that is checked when you apply it, and
  the queue is `kubectl get transcodes`; no database, no web interface
- **More than video:** music and audiobooks with their covers and tags, audio to Opus, AAC, MP3, AC-3 or FLAC, an additional stereo track, the same
  loudness in every file, choice of languages and default tracks, HDR10, HDR to SDR, interlaced video, black bars, noise, MKV, MP4 or MOV
- **Visible results:** space saved per library, metrics and a Grafana dashboard

```
$ kubectl get medialibraries
NAME     PROFILE   PRIORITY   MODE      SUSPENDED   SAVED            READY   MESSAGE
series   hevc      0          Convert               412.6 GB (47%)   True    scanning
```

> [!WARNING]
> **This is an early preview, in use on one cluster.** It moves your originals to a trash
> folder and **deletes them from there after 7 days**, unless you set another time. Start
> with copies, and keep a backup of everything you cannot replace.

## How it works

A `MediaLibrary` converts every new file in a folder. An `FFmpegJob` converts
[one file, once](docs/usage.md#one-file-once). Both wait in the same queue:

<img src="docs/scope.svg" width="760" alt="Libraries, FFmpegJobs with a profile and FFmpegJobs with free arguments share one queue. Results of a profile are verified, and only a library then moves the original to the trash. With free arguments, nothing is checked, the share is read-only and ffmpeg has no network.">

[Design](docs/design.md) has the details.

## Quick start

You need Kubernetes 1.34 or newer with amd64 or arm64 nodes that have 2 GiB of memory free, Helm, and
a share that all nodes can write to. Without a share, [try it on your own computer](config/local/README.md).

**1. Connect the share.** ffkube uses a PersistentVolumeClaim named `media`. For NFS, fill in
your server and path in [media-volume.yaml](config/samples/media-volume.yaml):

```sh
kubectl create namespace ffkube
curl -LO https://raw.githubusercontent.com/Toastyice/ffkube/main/config/samples/media-volume.yaml
# edit media-volume.yaml, then:
kubectl apply -f media-volume.yaml
```

**2. Install.** The two numbers are the account that owns the files on the share:

```sh
helm install ffkube oci://ghcr.io/toastyice/ffkube/charts/ffkube --version 0.2.0 \
  --namespace ffkube --set conversion.runAsUser=1000 --set conversion.runAsGroup=1000
```

**3. Say what to convert, and how.** Save this as `series.yaml`. The paths are folders on the
share; create `test/in` and copy a few videos into it.

```yaml
apiVersion: ffkube.io/v1alpha1
kind: TranscodeProfile
metadata:
  name: hevc
  namespace: ffkube
spec:
  container: mkv
  video:
    pixelFormat: yuv420p10le
    x265:
      preset: medium
      crf: [{ minWidth: 0, value: 21 }]    # lower looks better and makes larger files
---
apiVersion: ffkube.io/v1alpha1
kind: MediaLibrary
metadata:
  name: series
  namespace: ffkube
spec:
  mode: Report                             # only shows what would happen
  profileRef: { name: hevc }
  inputPath: test/in
  outputPath: test/out
  stagingPath: test/.staging
  trash: { path: test/.trash, retention: 168h }
  extensions: [mkv, mp4]
```

```sh
kubectl apply -f series.yaml
kubectl -n ffkube get transcodes -o wide -w
```

**4. Convert.** If the list looks right, change `mode` to `Convert` and apply the file again.
The results appear in `test/out`.

This profile keeps all audio and subtitle tracks and copies them as they are.

## Documentation

| | |
|---|---|
| [Installation](docs/install.md) | Helm, Flux and Kustomize, choice of nodes, CPU and memory, uninstall |
| [Profiles](docs/profiles.md) | encoders, audio, music, subtitles, HDR, interlaced video, black bars, noise |
| [Usage](docs/usage.md) | commands, converting a single file, folders, trash, statistics, Grafana |
| [Design](docs/design.md) | how it works, and how originals are protected |
| [Development](docs/development.md) | build, tests, releases |
| [All options of a profile](profiles/example-all-options.yaml) | with a comment for each |

`kubectl explain transcodeprofile.spec` and `kubectl explain medialibrary.spec` describe
every field.

## Not supported

- GPU encoding; it uses the CPU only
- keeping HLG, HDR10+ and Dolby Vision in a conversion; such files are refused and stay where they are,
  unless the profile only copies the video or moves such files unchanged. HLG and HDR10+ can become SDR
- arm64 nodes with version 0.1.0-rc.3 or older
- splitting one file across several nodes, scripts and a web interface

## License

[MIT](LICENSE). Both images contain the licenses of the Go modules in
`/licenses`. The converter image also contains ffmpeg, a separate program under
the [GPL](NOTICE-ffmpeg.txt).
