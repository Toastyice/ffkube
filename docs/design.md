# Design

How ffkube works, and why. For use, see [installation](install.md) and [usage](usage.md).

## Goals

- One Kubernetes Job per file, and by default one conversion per node.
- Never remove an original before its replacement is verified.
- Configuration in Git, a visible queue in `kubectl`, no database.

Not planned: a flow editor, scripting, plugins, user accounts, a web UI, and
splitting one file across nodes. Splitting finishes a single file sooner, but adds
merging and seams. With a queue of files, one whole file per node already keeps
all nodes busy.

## Overview

```
in/ ──scan──> operator ──creates──> Transcode ──creates──> Job (1 per node)
                                                            │
     probe → plan → encode to node disk → verify → original to trash → publish to out/
```

| Resource | Meaning | Created by |
|---|---|---|
| `TranscodeProfile` | how to convert | you |
| `MediaLibrary` | which folders, which profile | you |
| `Transcode` | one file, with progress and result | the operator |
| `FFmpegJob` | one conversion, once, without a library | you |

There are two programs in two images. The **operator** scans folders, manages the
queue and creates Jobs; it mounts the share read-only. The **converter** runs in
the Jobs with ffmpeg. It needs write access to the share, but gets no
Kubernetes credentials, because it opens files from unknown sources.

## Finding files

The operator scans at intervals. File-change events do not reliably cross NFS when
another machine writes the file. A file is queued once its size and
modification time have been stable for `settleTime`.

The name of a `Transcode` is a hash of library, path, size and modification
time, so that a repeated scan cannot queue the same file twice. Successful ones
expire. **Failed ones do not**, or the next scan would try the same broken file
again, forever.

## Conversions per node

The limit is 1, unless `--per-node` or the label `ffkube.io/max-conversions` of a node says otherwise.

1. The operator creates a Job only when a ready, schedulable node has a place free. The
   queue therefore stays in `Transcode` objects, not in a pile of pending pods.
2. Each conversion on a node has its own slot: 0, 1 and so on. The pod has the slot as a label,
   and a required anti-affinity rule against others with the same one. A node affinity rule allows
   only nodes whose limit is above the slot. So the scheduler refuses one too many even if the operator
   has a bug. The scheduler has no rule that counts pods, which is why there are slots.

The queue chooses the node with the fewest conversions, and the pod prefers that one. It is only a wish, because the
scheduler also knows what other pods use.

If a node with three slots is drained, its third conversion could wait for ever for another node with so many. If
a slot is free nowhere, but another one is, the operator removes the waiting Job. The file goes back into the
queue and gets a new slot. Its attempts are counted from the start.
The same happens to a waiting Job if `--per-node` has changed, because the rules in a Job cannot be changed.

A Job of version 0.2.0 or older has no slot. It refuses every other conversion on its node, and the queue
treats the node as full until it ends.

Each conversion gets as many threads as if it were alone. In a test with 6 cores and two x265 encodes in 1080p, 6
threads each took 13.9 and 14.1 seconds, and 3 threads each 14.6 both times, with 10% less memory. Fewer threads would
also slow down the last file on a node that is otherwise idle.

All libraries share the nodes. The highest priority goes first, then the oldest
file. A running conversion is never interrupted for another one. A library that has reached its
`maxConversions` is passed over, and the next one gets the node. The queue counts Jobs that are not finished, also those
that wait for a pod, and reads them from the API server, because its cache could miss the newest.

Thousands of files can wait. The operator therefore reads the entries from its own
cache and asks the API server only about a file that it is about to start or change:
with 10,000 waiting files that is about 12 requests a minute instead of 20,000, and at
most 134 MB of memory instead of 204 MB. An hour after a success or a report the Job is
removed with its pod and log, because it is several times as large as the entry, which
has the result. A failed Job stays with its log.

A profile can ask for more CPU and memory than some nodes have. The queue then
compares each file with the free nodes and counts on the smallest one that is large
enough. So a file that waits for the only large node does not hold up the
others. If a node is large enough, but other conversions use too much of it, it gets no new
ones until the file fits. Otherwise small files would always be quicker to take the room. Only one
node waits like this for all files that it is large enough for. The queue knows the size of a node and what
conversions request, but not what other pods use; the scheduler decides that. A file that is too large for every node gets no Job, and its
status says why.

Kubernetes can also refuse a Job, because of a quota, a policy or a webhook. The status of
the file then shows the reason, the next file is tried, and the refused one again
after 5 minutes. After a refusal the library tries its next file 10 seconds later, because a
quota refuses them all, and thousands of requests would not help.

If a node is drained, its file starts again elsewhere, and this does not count as a
failure. If a node dies, its file waits until Kubernetes confirms that the pod
is gone. That is slower, but there are never two writers.

## Statistics

The totals of a library are in its status, because entries are removed after a week and
metrics start again at 0 with the operator. Each file must count once, but the totals
and the entry are two objects that cannot change together. So the operator saves the new
totals along with a list of the entries that are new in them, then marks these entries
with `ffkube.io/counted`, and drops them from the list at the next scan. If it stops in
between, the list says what is counted already. An entry is not removed before it is
marked, unless a user deletes it.

## When may the original be moved?

ffmpeg's exit code is not enough. With an input that was cut off at 60%, ffmpeg
ended with exit code 0 and a short output. With a full disk, its progress still
said `end`. So the converter works in this order:

1. Read the source completely, and refuse it if content is missing at the end.
2. Choose tracks by index. A pattern might match nothing.
3. Encode to the node's disk.
4. Compare the tracks, codecs, languages and real durations of the result with the source.
   For FFV1, also compare every decoded pixel.
5. Copy the result to the staging folder, on the same share as the output.
6. Write a small state file next to it.
7. Move the original to the trash. This is a rename, so it is quick.
8. Give the staged file its final name. It appears complete, in one step, and never
   replaces an existing file.
9. Remove the staged file, but keep the small state file for a week. If Kubernetes stops
   the pod before it could report the success, the next one finds the state and does
   not complain about the missing original.

**Why publishing comes last:** another program may take a finished file out of the
output folder within moments. If the converter published first and then crashed,
the retry would find neither the output nor a sign of success, and would encode
again. With the state file, a retry continues where the last run stopped.

With `publish: Folder`, a conversion stops after step 6, and its Transcode is `Held`. When a scan finds that nothing is
missing in a folder, the operator creates one Job for all its files. That Job first does step 7 for each file, and only
then step 8 for all, so that the names appear within moments. It can be stopped anywhere and repeated. It takes no
slot, because it only renames files, and waiting for a slot could take as long as another conversion.

Trash is grouped by day, because moving a file keeps its old modification time.
Old days are removed after a successful conversion.

Files such as `ep.avi` and `ep.mp4` would both become `ep.mkv`. Only one of them is converted
at a time. The other waits, and is then refused before encoding, because the name is taken.

## When the share has a problem

With the mount option `hard`, a call to a NAS that is gone never returns. This protects files, and
a conversion goes on by itself when the NAS is back. Nothing can end such a call, so the operator
scans in the background. If a scan finds nothing new for a minute, all libraries report
`ShareNotAnswering` until it has ended. The converter asks the share every 30 seconds, and
the Transcode says so if there is no answer for a minute.

After a read error, `ffprobe` and `ffmpeg` end with exit code 0, as if the file was shorter. So a source
that looks damaged is read a second time before it is refused, and a result that is too
short because of a read error is tried again.

## Rules worth knowing

| Situation | What happens |
|---|---|
| No audio track has a wanted language | keep all audio and warn, or fail, as the profile says |
| Lossless audio | decided per track by codec and profile, so lossy tracks are not encoded again |
| Same codec, but hardly smaller | keep the original video (`minSavingPercent`) |
| Text subtitles that the container cannot store | converted to SRT for MKV, to plain MP4 subtitles for MP4 |
| Other subtitles that it cannot store | removed with a warning, or refused, as the profile says |
| Audio that it cannot store | refused before encoding, because a video without its sound is useless |
| Music, podcasts, audiobooks | need a container for audio; a file with a video is refused there, because the video would be lost |
| HDR10 | refused, or converted with `hdr: Keep`; colours and brightness data must then be the same |
| HDR10, HDR10+, HLG with `hdr: ToneMap` | converted to SDR (BT.709); the result must be labelled so and have no brightness data of HDR |
| Interlaced | converted as it is, with a warning if marked so; refused or deinterlaced if the profile has `interlaced` |
| HDR10+ and HLG without `ToneMap`, Dolby Vision | refused, because converting them would lose data or ruin the colours; `video.copy` takes them if the container can store everything |
| `video.copy` | the result must have the same frames, times, header data and checksum. H.264 and H.265 are brought into one form first, because containers mark the pictures differently |

Files often store HDR data only in the video itself, not in the header. So the
converter also looks at the first frames, both of the source and of the result.
ffmpeg drops the extra data of HDR10+ without a warning.

Tone mapping uses the curve `mobius` with white at 203 nits, as ITU-R BT.2408 says. Measured with grey patches of
100, 203 and 1000 nits, the result has 72, 85 and 100% brightness; for HLG the same. `hable`, which most examples on the
internet use, gives 53, 68 and 100% with the same white, so faces get too dark. ffmpeg would also copy the brightness data
of the HDR video into the result, so ffkube deletes it.

If the profile asks for it, interlacing is decided from the pictures. The label only
counts if they show nothing clear. ffmpeg also takes fine patterns for interlaced video. A
high threshold avoids that, but then misses scenes with little motion. So the converter
uses a low one and looks at which half-picture comes first: in real interlaced video it is
always the same one, in a false alarm it keeps changing.

On an NTSC DVD with a film, one of every five half-pictures is a repeat. `RestoreFilm` needs to see that in
most samples, and a rate of 29.97. Without this check it would remove real pictures.

MP4 needs more care than MKV. ffmpeg drops languages that have no code of three letters,
labels MP2 audio as MP3, and names H.265 in a way that Apple devices refuse. The
plan corrects or refuses these before encoding starts. MP4 also stores chapter
names and the time code as extra tracks, which the check of the result accepts.

Black bars are found in 100 frames, because decoding a whole film for it takes long. That can miss a scene. So the
command that encodes also runs `cropdetect` on every full frame, before the crop, which costs next to nothing. It writes
to a file as soon as the picture is larger than expected. Then the result is thrown away and the file encoded
again with the area of the whole film. The original only moves after a run without such a finding.

Noise is removed with `hqdn3d`. In a test with generated noise, `nlmeans`, `fftdnoiz` and `vaguedenoiser` came closer to the clean
picture, but in 640x360 they reached 9, 40 and 29 frames per second, and `hqdn3d` more than 100. Full HD has nine
times as many pixels, so with `nlmeans` a film would take days. It runs after scaling, which removes some noise already.

Each encoder gets its own block in the profile: `x265:`, `svtav1:`, `x264:` or `vp9:`. Quality numbers mean
different things in different encoders, so a shared `crf` field would invite mistakes.
A profile has no field for extra ffmpeg arguments, because it would bypass the checks before an original
is moved. Only an `FFmpegJob` takes arguments, because it never touches the original.

Options that only one encoder has, such as `aqMode`, are typed fields in its block.
ffmpeg only warns about an x265 option it does not know, and x265 silently ignores
some that do not fit the preset. The CRD refuses both, before a conversion starts.

x265 creates no thread pool in a container unless its size is set, because it may
not read the processor layout there. In a small test with 6 cores that was 21
frames per second instead of 35. The converter therefore always sets it.

SVT-AV1 has a level of parallelism instead of a number of threads, and would choose it from
the cores of the node. The converter sets it from the cores that the container may use. In
a small test, higher levels needed up to 1.8 times the memory, and all gave the same video.
The encoder writes no settings into the video, so the tests check that each option changes
the result. `fastDecode` is refused with preset 9, where it changed nothing.

VP9 is encoded with libvpx in one pass, with a constant quality: `-crf` and the bitrate 0.
With a bitrate, `crf` is only the best quality allowed: with 200k, a test file had 80 kB
instead of about 10 MB. This ffmpeg uses 0 if nothing is said, and the converter says it
anyway. The usual advice for VP9 is two passes. In one pass, libvpx ignored the look-ahead,
alternate reference frames and noise reduction: each setting gave the same video, at every speed.
So the profile has no fields for them. The converter turns the look-ahead off, because the
encoder otherwise keeps 25 frames in memory that it never uses: 578 MB became 363 MB for 1080p
with 10 bits. A test fails if a new libvpx starts to use the look-ahead.

libvpx is slow unless it is told how to use several cores. In a 1080p test with 6 cores,
one thread took 17 seconds, six threads still 17, and six threads with row multithreading
(`-row-mt`) 6. ffmpeg would take the number of threads from the cores of the node, so the
converter sets it from the cores that the container may use, at most 16, as the encoder
warns about more. Row multithreading changes the video slightly once there is more than one
thread; size and quality stayed within 0.5%. The number of threads beyond that changes
nothing. Tiles split the picture into columns that can be encoded and decoded side by side.
The converter sets the most that VP9 allows for the width of the result: 2 tiles for 480p,
4 for 1080p, 8 for 4K. That is also what the encoder chooses by itself. In small tests the
number of tiles changed the size by up to 14%, in both directions and without a clear trend.

`speed` goes from 1 to 4. Lower numbers gave a slightly better picture and a larger file at
the same `crf`. With 0, encoding took twice as long as with 1 for nearly the same
file. 5 was slower than 4, gave a worse picture, and did not use row multithreading.
`tuneContent: Screen` and the `aqMode` for 360° video or live streams are not offered: the
first changed nothing, the others are made for something else.

HDR10 data is not stored in a VP9 video itself, only in the file around it. Both MKV and MP4
kept it in tests, from sources with the data in the header or only in the frames. 10-bit VP9 is
profile 2 of the format, which ffmpeg selects by itself. In MP4, ffmpeg labels the video `vp09`.

ffmpeg counts the distance of keyframes in frames. The profile has seconds, because
deinterlacing can change the frame rate.

x264 takes one and a half threads for each core, and would count the cores of the node.
The converter gives it that number for the cores that the container may use.

The rules of the `x264` block come from tests with ffmpeg 9.1 and x264 core 165:

- `crf` above 51 gave the same video as 51. With 8 bits, 0 is lossless, in a profile that
  few players know. So 1 to 51 is allowed, also with 10 bits, where 0 would work.
- `aqStrength` alone changed nothing with preset `ultrafast` or tune `psnr`, which turn the
  mode off. A strength of 0 turned a mode off again.
- `psyRd` changed nothing with the presets `ultrafast`, `superfast` and `veryfast`, and
  with tune `psnr` or `ssim`. With `faster`, only `trellis` had an effect; the whole block
  is refused there, to keep the rule simple. x264 sets `trellis` to 0 if it gets only
  `rd`, also if the tune had set it. So both are required.
- x264 failed to start with `profile` and 10 bits. Options of the block win over
  `profile`: with `baseline` and `bframes: 3` the video was not baseline.
- `profile: high` would change nothing, because it is the most that x264 uses for 8 bits
  by itself. So it does not exist. Preset `ultrafast` makes baseline videos anyway.
- Values out of range, such as 17 refs, were silently changed to the nearest allowed one.
- With 10 bits, the data of HDR10 arrived in MKV and MP4, from the header and from frames.

If a video does not fit the `level`, x264 only prints a message and writes the level into
the file anyway. A device may then fail to play it. So the plan checks the three limits
that x264 checks: the size of a picture, the pictures per second, and how many pictures
a player must remember. It refuses a video that breaks one of the first two, and lowers
`refs` for the third. ffmpeg does that already for the refs of a preset, but not for
`refs` of the profile. The numbers are those of the standard, and x264 printed the same
ones for every level that a profile can name. Levels above 4.2 are left out: they are
for 4K, which devices without H.265 rarely play.

For a file whose frame rate changes, ffmpeg tells x264 a higher rate than the average that
the plan knows. x264 may then still print that message, which appears as a warning.

Opus knows one arrangement of speakers for each number of channels. DTS and TrueHD often
use another, 5.1 with side instead of rear speakers, and the encoder then stops. The plan
names the new arrangement, which keeps every channel. It also limits the volume when
channels are mixed. ffmpeg does that only for some codecs, and up to 2.4 times full
volume came out of a loud 5.1 track.

Files with only audio need care with everything around the sound, because ffmpeg loses much of it without a message:

- Ogg files have their tags in the track, all others in the file. ffmpeg copies them only to the same place, so music
  from Ogg would arrive in MP3 without a title. The converter copies both to the file.
- M4A stores only the tags that ffmpeg knows. The converter compares the names of the tags in the source and the result, and
  a warning lists what is missing.
- ffmpeg cannot write a picture into an Opus file. It can read one from the tag `METADATA_BLOCK_PICTURE`, so the converter
  makes this tag. The size of each picture must be the same in the result.
- For some files, ffprobe guesses the length from the bitrate. For an AAC file of 20 seconds it said 193. Such a guess is
  ignored, or healthy files would count as cut off.

For `audio.loudness`, ffkube measures first, with the filter `ebur128`, and then sets one volume for the whole track.
The filter `loudnorm` is not used, because it can change the volume during the film. Peaks stay 2 dB below the point of
distortion, because the codecs add some: up to 1.6 dB in a test. ffmpeg's limiter delays the sound by 5 ms unless it gets
`latency=1`.

### Arguments of a user

ffkube does not search the arguments of an `FFmpegJob` for anything dangerous. ffmpeg has dozens of network protocols, and
an address can be in an option, a filter, a list or a playlist. `-protocol_whitelist` is no protection
either, because the arguments can set it again. So the limits are outside of ffmpeg:

- The converter installs a seccomp filter for itself and then starts ffmpeg, which inherits it and cannot remove it.
  It refuses `socket`, `io_uring_setup`, which could open sockets unseen, and the system calls of other
  architectures. If the filter cannot be installed, ffmpeg does not start. The progress still works, because its socket
  is opened before. Kubernetes cannot do this with a setting that works everywhere: a NetworkPolicy has no
  effect in clusters whose network does not support it, and a seccomp profile must be a file on each node.
- ffmpeg runs in an init container that mounts the share read-only. Then a second container, which never starts ffmpeg,
  copies the files to staging and publishes them. It follows no links, or ffmpeg could make it read something else.
- ffmpeg reports the size of its first file only, and nothing for pictures. So the converter measures the folder every
  second, to stop before Kubernetes removes the pod and starts again.

Each input is mounted with the whole share and not alone with `subPath`. Kubernetes creates a missing `subPath` as a folder,
so a file that disappears at the wrong moment would become a folder on the share.

## Code

`internal/plan` turns facts about a file and a profile into ffmpeg arguments. It
touches no files, so every rule can be tested in milliseconds. Each encoder has its
own file there, and `container.go` says what each file format can store. The
converter is tested with real ffmpeg and generated clips, and the operator with a
real API server, scheduler and Job controller.
