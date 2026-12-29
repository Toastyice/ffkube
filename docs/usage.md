# Usage

- [Everyday commands](#everyday-commands)
- [See what would happen first](#see-what-would-happen-first)
- [Folders](#folders)
- [Publish a season as a whole](#publish-a-season-as-a-whole)
- [Which files are picked up](#which-files-are-picked-up)
- [Only at certain times](#only-at-certain-times)
- [Only some nodes for a library](#only-some-nodes-for-a-library)
- [Trash](#trash)
- [Statistics and metrics](#statistics-and-metrics)
- [Try the converter alone](#try-the-converter-alone)

## Everyday commands

```sh
kubectl get transcodes                                   # the queue
kubectl get transcodes -o wide                           # with stage, speed, codecs and messages
kubectl get medialibraries                               # are folders readable?
kubectl logs job/NAME                                    # ffmpeg output, up to an hour after a success
kubectl annotate transcode NAME ffkube.io/retry=1 # try a failed file again
kubectl patch transcode NAME --type=merge -p '{"spec":{"suspend":true}}'      # stop one file
kubectl patch medialibrary NAME --type=merge -p '{"spec":{"suspend":true}}'   # start nothing new
```

The queue shows folder and file name, shortened if long (the full path is `spec.source`), progress, frames per second and the estimated time until the
encoding ends. `kubectl describe transcode NAME` also shows warnings, with the
messages of ffmpeg.

A failed file stays listed until you retry it or delete the `Transcode`.
Deleting a library stops its running conversions. Deleting a `Transcode` stops
it too, but the next scan queues the file again; suspend it to cancel for good.

## One file, once

An `FFmpegJob` converts a single file with a [profile](profiles.md), or with [your own ffmpeg
arguments](#your-own-ffmpeg-arguments), without a library. Use it to try a
profile on one film, or from a script:

```yaml
apiVersion: ffkube.io/v1alpha1
kind: FFmpegJob
metadata:
  name: film-av1
  namespace: ffkube
spec:
  inputs:
    file: movies/film.mkv     # paths are relative to the media share
  outputPath: converted
  profileRef:
    name: example-av1
```

```sh
kubectl get ffmpegjobs                              # progress, result, or what it waits for
kubectl annotate ffmpegjob NAME ffkube.io/retry=1   # try a failed one again
kubectl delete ffmpegjob NAME                       # stop it
```

- **The original stays where it is.** ffmpeg reads it through a read-only mount. The result is checked like
  that of a library, and never overwrites a file.
- It takes the next free place on a node, before all waiting files of libraries, and ignores their `schedule`.
  A running conversion is not interrupted.
- The result has the name of the input, with the extension of the profile's container. A file that a
  `skip` rule matches is copied unchanged.
- Start it when the file is complete. Unlike a library, it does not wait until a file stops changing.
- It stays after a success until you delete it. If it is in Git, it does not run again.
- To change anything but `suspend` and `resources`, delete it and create it again.
- **Everyone who may create an `FFmpegJob` can convert or copy any video or music file on the media shares**, also from
  folders without a library, to a folder of their choice. So give this right only to people who may see all of them.
- Finished files wait in `.ffkube-staging` at the top of the share. If `outputPath` is on another
  filesystem, set `stagingPath` to a folder there.
- The [metrics, dashboard and alert](#statistics-and-metrics) count it apart from the libraries.

### Your own ffmpeg arguments

For what no profile can do, such as a clip, still pictures or another subtitle track, give `args` in place of `profileRef`.
This is off until you set `conversion.allowArgs: true` in the chart, or `--allow-args` for the operator.

```yaml
apiVersion: ffkube.io/v1alpha1
kind: FFmpegJob
metadata:
  name: film-with-subtitles
  namespace: ffkube
spec:
  inputs:                     # names of your choice
    film: movies/film.mkv
    subs: movies/film.de.srt
  outputPath: converted
  args: [-i, $(inputs.film), -i, $(inputs.subs), -map, "0", -map, "1", -c, copy, film.mkv]
  resources:                  # optional, as in a profile
    scratch: 20Gi
```

- `args` is what follows the word `ffmpeg`. No shell reads it, so there are no quotes, pipes or `*`.
- `$(inputs.NAME)` stands for the path of an input, also inside a filter such as `subtitles=$(inputs.subs)`.
- ffmpeg runs in an empty folder. **All files that it leaves there** are the result and go to `outputPath`, so
  give them plain names such as `film.mkv` or `still-%03d.png`. If one of the names is taken there, none is published.
- **Nobody checks the result.** ffkube notices if ffmpeg fails, writes nothing or cannot read an input to the end, but not
  if a track is missing. `kubectl get` shows the speed, but no percentage.
- If ffmpeg refuses the arguments, it is not tried again. A job without an end, such as with `-stream_loop -1`, runs until
  it needs more than `scratch` or for `conversion.jobDeadline`.
- Without `scratch`, the results can have twice the size of the inputs plus 1 GiB. Pictures and uncompressed video
  often need more.

What the arguments cannot do, whatever they are:

| | Because |
|---|---|
| reach the internet or your network | ffmpeg may not open any socket. The converter gives up this right before it starts ffmpeg, and stops if it cannot. The chart also adds a NetworkPolicy, which only some cluster networks enforce |
| change or delete a file on the share | ffmpeg sees the share read-only. A second container, which gets none of the arguments and never starts ffmpeg, publishes the result |
| use Kubernetes | the pod has no credentials |
| fill the node | `scratch`, the memory limit and the deadline end it |

They **can read every file on the share**, not only videos and music, also through a playlist that names other files, and copy it to the output. So
allow `args` only if everyone who may create an `FFmpegJob` may see the whole share.

## See what would happen first

Set `mode: Report` in a `MediaLibrary`. Each file is then only inspected, by a
pod that can read the share but not write to it:

```sh
kubectl get transcodes -o wide         # codec now, codec after, and a message
kubectl describe transcode NAME        # also the tracks that would be removed
```

The phase is `Reported`, and the message says whether the file would be converted,
moved unchanged or refused, and why. After changing the profile, ask again with
`kubectl annotate transcodes -l ffkube.io/library=NAME ffkube.io/retry=1`.

With `mode: Convert`, the default, the next scans queue all reported files.
Conversions that already run when you switch to `Report` are finished.

A report reads only the start of a file. It does not find damage further inside,
and does not know how much space a conversion would save.

## Folders

A library has one input folder. To convert from two, create two libraries: they
may have the same `outputPath`, but each needs its own input, staging and trash.

All four folders of a library are on one share. If you have several shares, name the claims of the others in
the chart, such as `media.moreClaims: [nas2]`, and choose one in the library with `claim: nas2`. With
Kustomize, set `--more-claims=nas2` in `config/default/deployment.yaml` and mount the claim at `/claims/nas2`.

- The claims must be in the namespace of ffkube, and changing the list restarts the operator. Running
  conversions go on.
- The operator starts only while all shares can be mounted. Later, a share that does not answer holds up
  only its own libraries.
- Two claims for the same folder of a NAS look like two shares, so ffkube cannot notice that two libraries use the
  same files. Do not do that.

If the share ignores the difference between upper and lower case, `In` and `in` are the same folder for it, but not
for ffkube. Write a folder the same way everywhere.

Folders below the input folder are kept in the output and the trash. Once the
last file of such a folder is converted, the empty folder is removed from the
input. A folder that still holds anything, such as a subtitle file, stays.

## Publish a season as a whole

By default each file appears in the output as soon as it is converted. A program such as Sonarr may then find a
single episode in the folder of a season pack, and take it for the whole season. This publishes a folder only once
everything in it is converted:

```yaml
spec:
  publish: Folder     # default: File
```

- A folder is one directly below `inputPath`, with everything in it. Files without a folder are published at once.
- A converted file is `Held` until then, and its message says which file it waits for. Its original stays in the input
  folder, and its result takes up space in the staging folder.
- Then one small pod publishes all of them within moments. It does not wait for a free node, and it ignores `schedule`.
- **A file that failed does not hold up the others.** They are published without it. After a successful retry, it follows
  by itself. But if only one file was converted and another one failed, that one waits, because alone it would look like
  the whole season. Retry the failed file, or remove it and its `Transcode`.
- A suspended file does hold up its folder. To go on without it, move it out of the folder and delete its `Transcode`.
- Files that are empty or younger than `minAge` hold up their folder, because they will be converted later. Files that
  `exclude` or `minSize` leaves out do not.
- ffkube cannot know of files that have not arrived yet. If a download arrives file by file, with long pauses, choose a
  longer `settleTime`, or let the download program move the complete folder.
- If you go back to `File`, the next scan publishes all files that are held, except suspended ones.
- It is made for seasons. Folders with several thousand files are not supported.

## Which files are picked up

A library takes files with the listed `extensions`, once they have stayed unchanged for `settleTime`. Names
that start with a dot are always ignored. More can be left out:

```yaml
spec:
  extensions: [mkv, mp4]
  exclude: [Extras, "*-sample.*", "Old/**"]
  minSize: 50Mi
  minAge: 24h
```

- `exclude`: a pattern without a slash is the name of a file or folder anywhere. One with a slash is a
  path from the input folder, where `**` stands for any number of folders. `*` is any text within a
  name, `?` one character. Upper and lower case are the same. Nothing in an excluded folder is read.
- `minSize`: smaller files are ignored.
- `minAge`: a file is ignored until its modification time is this long ago. Many programs keep the old
  time when they copy or download a file, and then it is not held back.

These files stay in the input folder. Files that wait in the queue leave it when a new setting excludes
them; running conversions finish. `kubectl get medialibraries` shows how many were left out. To move
files to the output without converting them, use
[skip](profiles.md#files-that-need-no-conversion) in the profile.

## Only at certain times

By default a conversion starts whenever a node is free. A library can limit that, such as to nights and weekends:

```yaml
spec:
  schedule:
    timeZone: Europe/Berlin
    windows:
      - { start: "22:00", end: "06:00" }
      - { days: [Saturday, Sunday], start: "00:00", end: "24:00" }
```

- A window whose `end` is earlier than its `start` ends on the next day. `days` are the days on which it starts.
- The hour that is skipped in spring does not exist, so a window that lies completely inside it is left out that day.
- Only the start is limited. **A conversion that runs is finished**, which can be hours after the window ends.
- Files are still found and queued at any time, and reports run at any time.
- `kubectl get medialibraries` shows when conversions start again.

## Only some nodes for a library

A library with many files can take every node. `maxConversions` leaves some for the others:

```yaml
spec:
  maxConversions: 2     # default: no limit
```

- At most two files of this library are converted at the same time. Nodes that are free then go to other libraries, also
  to those with a lower `priority`. If no other library has files, these nodes stay idle.
- A lower number stops nothing that runs already.
- Reports and `FFmpegJob`s do not count and are not limited.
- `kubectl get medialibraries` shows when the limit is reached.

It counts conversions, not CPU. For a quieter node, use `resources` [in the profile](profiles.md#cpu-and-memory).

## Trash

The original moves to `trash.path` once the result has passed all checks. Files older than
`trash.retention` are removed after the next successful conversion, so **originals are
deleted for good after 7 days** unless you choose another time, such as `retention: 720h`. There is
no unit for days. The space of a conversion is only free after that.

**Use the trash and staging folders for nothing else.** Everything below a folder in the trash that is
named like a day, such as `2026-12-26`, is deleted when that day is old enough, no matter who put it there.

If you delete a library or a Transcode in the seconds in which a result is published, nobody may be left to finish
it. If a file is then missing in the output, the original is in the trash, and the result is in the staging folder, in
a file named `output`. Files there that wait to be published are never deleted.

To get an original back, move it from the trash to any folder outside of the library. In
the input folder it would be converted again.

## Statistics and metrics

The column `Saved` of `kubectl get medialibraries` shows how much smaller all converted
files of a library became, and `status.statistics` has the numbers behind it. They are
updated with every scan, and last until the library is deleted. Files that became larger
are included; files that were only moved are counted separately. The space is free once
the originals have left the trash.

Metrics on port 8080: the same totals as `ffkube_library_files`,
`ffkube_library_source_bytes` and `ffkube_library_output_bytes`; and since the operator
started `ffkube_transcodes`, `ffkube_transcodes_finished_total`,
`ffkube_saved_bytes_total` (without files that became larger), `ffkube_transcode_frames_total` and
`ffkube_transcode_seconds_total`. `FFmpegJob`s have their
own: `ffkube_ffmpegjobs` by phase, and `ffkube_ffmpegjobs_finished_total` since the operator started. In
`ffkube_transcode_frames_total` and `ffkube_transcode_seconds_total` their `library` is empty.
Speed of each worker in frames per second:
`sum by (worker) (increase(ffkube_transcode_frames_total[7d])) / sum by (worker) (increase(ffkube_transcode_seconds_total[7d]))`.

### Grafana dashboard

It shows the queue, failed files, the space saved per library, the speed of each
worker, and the `FFmpegJob`s. The choice of a library does not affect the last ones. Prometheus, or something compatible such as VictoriaMetrics, must collect the
metrics of the operator. Then choose one way:

- By hand: import [ffkube.json](../config/dashboard/ffkube.json) in Grafana.
- With Helm: `--set dashboard.create=true` adds it as a ConfigMap with the label
  `grafana_dashboard: "1"`, which the sidecar of Grafana's Helm chart looks for.
- With Kustomize or Flux: apply `config/dashboard`, which adds the same ConfigMap.

Choose the data source at the top of the dashboard. It must have the type Prometheus.

### Alert for failed files

[config/alerts](../config/alerts/ffkube.yaml) has a rule that fires as long as a library has failed files.
A second one does the same for `FFmpegJob`s. It ends when you [retry or delete](#everyday-commands) them. A further failure in the same library does
not start a new alert, so look at the whole list.

- With the Prometheus Operator or the operator of VictoriaMetrics: `kubectl apply -f config/alerts/ffkube.yaml`.
  Some installations, such as kube-prometheus-stack, only read rules with a certain label, often `release: NAME`.
- With Prometheus alone: copy the content of `spec` to a rule file.
- With alerts in Grafana: create a rule with the query from `expr`.

Alertmanager then sends it, for example to the app [ntfy](https://ntfy.sh) or by email:

```yaml
route:
  receiver: ntfy                # or email
  group_by: [alertname, library]
  repeat_interval: 1d           # remind once a day
receivers:
  - name: ntfy
    webhook_configs:
      - url: https://ntfy.sh/YOUR-TOPIC?template=alertmanager
  - name: email
    email_configs:
      - to: me@example.com
        from: alerts@example.com
        smarthost: smtp.example.com:587
        auth_username: alerts@example.com
        auth_password_file: /etc/alertmanager/smtp-password
```

On ntfy.sh, everyone who knows the topic can read it, and the message contains the name of the library. Choose a
topic that nobody can guess, or run your own server.

## Try the converter alone

Show the plan and the ffmpeg command without changing anything:

```sh
bin/ffkube-converter --profile profiles/anime-h265.yaml --dry-run "in/Show/S01E01.mkv"
```

Convert, but leave the original where it is:

```sh
bin/ffkube-converter --profile profiles/anime-h265.yaml --keep-original \
  --input in --output out --staging .staging --trash .trash \
  --scratch /some/local/disk "in/Show/S01E01.mkv"
```

With `--keep-original`, a second run for the same file ends with an error, because the result exists already. Delete the
result first.

Without `--keep-original`, the original moves to `.trash/<date>/`. Add
`--trash-retention 168h` to empty old trash after each success.

- The four folders must be on the same filesystem and must not overlap.
- Programs such as Sonarr must not scan the staging or trash folder.
- `--scratch` needs room for one encoded file. `--scratch-limit 100000000000` stops the
  conversion if the result needs more than that many bytes; the original stays where it is.
- After an interruption, run the same command again. A finished encode is
  published without encoding again.

The result is printed as JSON. Exit codes: 0 done, 1 may be retried, 2 crashed,
10 this file cannot be converted, 64 wrong usage.
