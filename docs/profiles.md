# Profiles

A `TranscodeProfile` says how to convert. A `MediaLibrary` names the profile that it uses.

[example-all-options.yaml](../profiles/example-all-options.yaml) shows every option of a
profile, with a comment for each. The other encoders have examples of their own:
[AV1](../profiles/example-av1.yaml), [H.264](../profiles/example-h264.yaml) and
[VP9](../profiles/example-vp9.yaml).

- [Encoders](#encoders): [H.265](#h265), [AV1](#av1), [H.264](#h264), [VP9](#vp9)
- [Audio](#audio)
- [MKV or MP4](#mkv-or-mp4)
- [HDR](#hdr)
- [Interlaced video](#interlaced-video)
- [Checks and quality](#checks-and-quality)
- [CPU and memory](#cpu-and-memory)

## Encoders

| Block | Format | For |
|---|---|---|
| `x265` | H.265 (HEVC) | small files that most devices of the last ten years play |
| `svtav1` | AV1 | the smallest files, for new devices |
| `x264` | H.264 (AVC) | old devices |
| `vp9` | VP9 | devices that play VP9 but not AV1 |

A profile has exactly one of these blocks. The `crf` sets the quality: lower looks better
and makes larger files. Its numbers mean different things for each encoder.

### H.265

Options that only x265 has are in its own block. Without them, `preset` and `tune`
decide:

```yaml
  video:
    pixelFormat: yuv420p10le
    x265:
      preset: slow
      crf: [{ minWidth: 0, value: 20 }]
      aqMode: AutoVarianceDark       # more bits for dark scenes
      aqStrength: "0.8"              # fractions need quotes
      psyRd: "1.5"
      psyRdoq: "2"                   # preset slow or slower
      deblock: { tc: -1, beta: -1 }
      sao: false
      strongIntraSmoothing: false
      bframes: 8
```

`kubectl explain transcodeprofile.spec.video.x265` describes each one. Kubernetes
refuses unknown options, values out of range, and combinations that x265 would
ignore or not start with.

### AV1

Use the block `svtav1`:

```yaml
  video:
    pixelFormat: yuv420p10le
    svtav1:
      preset: 5                            # 1 to 9: lower makes smaller files and takes longer
      crf: [{ minWidth: 0, value: 30 }]    # 1 (best) to 63
```

AV1 files are often smaller than H.265 at the same quality, but older TVs, phones and
players cannot show them, and a media server then has to convert while you watch. Try it with
a copy of a few files and your own devices first. The `crf` numbers of the
encoders mean different things; compare results by looking at them, or with `vmaf`.
`filmGrain` lowers that score, because the new grain is not the old one, even if it looks alike.

### H.264

Use the block `x264`:

```yaml
  container: mp4
  video:
    pixelFormat: yuv420p
    maxWidth: 1920
    x264:
      preset: slow
      crf: [{ minWidth: 0, value: 20 }]    # 1 (best) to 51
      profile: main                        # baseline or main, for old devices
      level: "4.1"                         # the highest that the device plays, in quotes
```

H.264 is for devices that cannot play H.265 or AV1, such as old TVs, phones and
consoles. Its files are larger than H.265 or AV1 at the same quality, so use it only
if you need it. `profile` and `level` are in the manual of a device, often as
"High@L4.1": leave `profile` out for "High". A video that is too large or has too many
pictures per second for the level is refused and stays where it is; `maxWidth` can
make it fit. Without `level`, the encoder writes the level that each video needs.
`kubectl explain transcodeprofile.spec.video.x264` describes the other options.

With `pixelFormat: yuv420p10le`, x264 makes H.264 with 10 bits. Almost no TV, phone
or graphics card can play that; players on a computer can. The same is true for HDR10
with `hdr: Keep`, which needs 10 bits.

### VP9

Use the block `vp9`:

```yaml
  video:
    pixelFormat: yuv420p
    vp9:
      speed: 2                             # 1 to 4: lower takes longer and gives a better picture
      crf: [{ minWidth: 0, value: 31 }]    # 0 (best) to 63
```

VP9 is for devices that play VP9 but not AV1. For everything else, AV1 is usually the
better choice: VP9 is older, and its encoder took two to six times as long as SVT-AV1 in
small tests. ffkube encodes VP9 in one pass, in which the encoder does not use all of its
tools. 10-bit VP9 (`yuv420p10le`) is a separate profile of the format, and not every device
that plays 8-bit VP9 plays it. `hdr: Keep` needs 10 bits, as with the other encoders.
Prefer `container: mkv`. MP4 works, and ffmpeg reads the result without problems, but no
players were tested, and not all of them expect VP9 in MP4. Try a few files with your own
devices first.

## Audio

Audio is copied unless the profile says otherwise:

```yaml
  audio:
    convertLossless: { codec: opus, bitrate: 128k, surroundBitrate: 320k }
    convertLossy: { from: [dts, mp2], codec: aac, bitrate: 192k, maxChannels: 2 }
```

`convertLossless` is for TrueHD, DTS-HD MA, FLAC and PCM, `convertLossy` for the listed codecs.
A bitrate is for the whole track; `surroundBitrate` is for more than two channels.
Atmos and DTS:X lose their height information in every conversion, also to FLAC.

| `codec` | Good for |
|---|---|
| `opus` | the best sound for its size; not all TVs and receivers play it |
| `aac` | playing almost everywhere |
| `ac3`, `eac3` | receivers and soundbars; at most 5.1, so 7.1 is mixed down |
| `flac` | keeping lossless sound, for example instead of PCM; has no bitrate |

`maxChannels: 2` mixes to stereo, `6` to 5.1. The result is quieter than the original, so
that loud scenes are not distorted.

To keep surround sound and also have a track for phones, browsers and headphones:

```yaml
  audio:
    addStereo: { codec: aac, bitrate: 160k }
```

Each language that has only surround sound gets one stereo track more, named `Stereo`. The
surround track stays the default. A commentary or audio description does not count as the
stereo track of its language, and gets none itself; they are recognised by their flag or title.

## MKV or MP4

The result is an MKV file, or an MP4 file with `container: mp4`. MP4 plays on more
devices, but it cannot store everything:

| In the original | In MP4 |
|---|---|
| Picture subtitles (Blu-ray, DVD) | removed, with a warning, or the file is refused with `whenUnsupported: Fail` |
| Styled subtitles (ASS) | plain text, with a warning. If lines overlap, only the newest is shown |
| Fonts | removed |
| TrueHD, DTS-HD, PCM | converted if the profile has `audio.convertLossless`; else the file is refused and stays where it is |
| MP2, Vorbis, WMA | converted if `audio.convertLossy` lists them; else the file is refused |

```yaml
  subtitles:
    whenUnsupported: Fail    # do not convert a file that would lose subtitles
```

This looks only at the languages in `keepLanguages`. Styled subtitles still become plain
text, because their words are kept.

The original with all its tracks stays in the trash until the retention ends. Files
that `skip` selects are moved unchanged, so an MKV file stays one.

## HDR

HDR10 videos are refused unless the profile keeps them, which needs 10-bit output:

```yaml
  video:
    pixelFormat: yuv420p10le
    hdr: Keep
```

The result must then have the same colour tags and brightness data, or the original
stays. HDR10+, HLG and Dolby Vision are not supported yet. A refused file fails with that
message and stays where it is, unless the profile only moves it. VMAF was made for
normal videos, so its score says little about HDR.

## Interlaced video

Interlaced videos, such as TV recordings and many DVDs, are converted like any other,
with a warning if the file is marked as interlaced. Scaling mixes the two half-pictures
of each frame for good. For a library that may have such files, turn the check on:

```yaml
  video:
    interlaced: Deinterlace    # or Refuse
```

`Deinterlace` makes one full picture of each frame, so 50 half-pictures per second become
25 pictures. Labels in files are often wrong, so the converter then looks at about 400
frames of each file, which takes a few seconds. A film that is only marked as interlaced
is converted normally.

TV has 50 or 60 half-pictures per second, each from another moment. What becomes of them
can be chosen:

```yaml
  video:
    interlaced: Deinterlace
    deinterlace:
      output: DoubleRate
```

| `output` | Pictures per second | For |
|---|---|---|
| `SameRate` (default) | 25 or 30 | most things |
| `DoubleRate` | 50 or 60 | sport and live TV: as smooth as the original, but encoding takes twice as long |
| `RestoreFilm` | 24 | films on NTSC DVDs: finds the original film pictures again |

`RestoreFilm` refuses an interlaced video that was not made from film, because it would lose
every fifth picture. A video that is not interlaced is converted normally by all three.

`filter: yadif` in the same block chooses another ffmpeg filter: `bwdif` (default),
`yadif`, `w3fdif` or `estdif`. In a small test they were almost equally good, but `estdif`
needed more than ten times the CPU time.

## Checks and quality

The original only moves to the trash after the result has passed its checks. The
[design](design.md) describes them. Two can be adjusted:

```yaml
  verify:
    maxDurationDrift: 2s     # how much shorter or longer the result may be
    minSavingPercent: 5      # keeps an H.265 video if converting it again saves less
```

To see how close the new video looks to the original, add this to a profile:

```yaml
  verify:
    vmaf: { everyNthFrame: 5 }   # 1 measures every frame and takes longest
```

The status then has `vmaf`, the average from 0 to 100, and `vmafLow`, which all
but the worst 1% of frames reach. The score never changes what happens to a
file. VMAF was made for films, so for anime use it to compare settings. If a video
is scaled down, it is compared with the scaled-down original.

## CPU and memory

A profile can have its own values, for example because 4K needs more memory. What it leaves
out comes from the operator, see [installation](install.md#nodes-cpu-and-memory):

```yaml
spec:
  resources:
    requests: { cpu: 2, memory: 6Gi }     # kept free; decides which nodes are large enough
    limits: { cpu: 6, memory: 12Gi }      # without a CPU limit it uses all idle cores
```

A file that needs a larger node waits for one, and other files go ahead on the
smaller nodes. If no node is large enough, `kubectl get transcodes -o wide` says
so. Changes apply to conversions that start later. As a starting point, x265 with preset
`slow` and 6 threads used 1 GiB for 1080p and more than 3 GiB for 4K in a short test. AV1 with 6 threads used
1.3 GiB for 1080p with preset 5, and 2.8 GiB for 4K with preset 7. Lower presets may need more.
x264 with preset `slow` and 6 cores used 0.7 GiB for 1080p; 4K was not measured.
VP9 with 6 threads used 0.4 GiB for 1080p; 4K was not measured.
