# Profiles

A `TranscodeProfile` says how to convert. A `MediaLibrary` names the profile that it uses.

[example-all-options.yaml](../profiles/example-all-options.yaml) shows every option of a
profile, with a comment for each. The other encoders have examples of their own:
[AV1](../profiles/example-av1.yaml), [H.264](../profiles/example-h264.yaml),
[VP9](../profiles/example-vp9.yaml), [ProRes](../profiles/example-prores.yaml),
[FFV1](../profiles/example-ffv1.yaml) and [Copy](../profiles/example-copy.yaml).

- [Encoders](#encoders): [H.265](#h265), [AV1](#av1), [H.264](#h264), [VP9](#vp9),
  [ProRes](#prores), [FFV1](#ffv1), [Copy](#copy)
- [Files that need no conversion](#files-that-need-no-conversion)
- [Audio](#audio)
- [Loudness](#loudness)
- [Default tracks](#default-tracks)
- [MKV or MP4](#mkv-or-mp4)
- [HDR](#hdr)
- [Black bars](#black-bars)
- [Noise](#noise)
- [Interlaced video](#interlaced-video)
- [Checks and quality](#checks-and-quality)
- [A crf for each file](#a-crf-for-each-file)
- [CPU and memory](#cpu-and-memory)

## Encoders

| Block | Format | For |
|---|---|---|
| `x265` | H.265 (HEVC) | small files that most devices of the last ten years play |
| `svtav1` | AV1 | the smallest files, for new devices |
| `x264` | H.264 (AVC) | old devices |
| `vp9` | VP9 | devices that play VP9 but not AV1 |
| `prores` | ProRes | editing; the files are many times larger |
| `ffv1` | FFV1 | archives: every pixel stays the same, but the files are very large |
| `copy` | the same as before | another container without a new encoding |

A profile has exactly one of these blocks. In the first four, the `crf` sets the quality: lower
looks better and makes larger files. Its numbers mean different things for each encoder.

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

### ProRes

Use the block `prores`:

```yaml
  container: mov
  video:
    prores:
      profile: Standard        # Proxy, LT, Standard or HQ
    interlaced: Deinterlace
  audio:
    convertLossless: { codec: pcm }
    convertLossy: { from: [aac, ac3, eac3, dts, mp2, mp3, opus, vorbis], codec: pcm }
  resources:
    scratch: 150Gi             # required
```

ProRes is for programs that edit videos. It stores each picture on its own, so such a program can
jump to any of them at once. **Do not use it for a collection to watch, or to save space**: the
result cannot look better than the original, and is many times larger. This is the
most that one hour of video needs, without the sound:

| `profile` | 1080p, 25 pictures per second | Compared with H.264 of 8 Mbit/s |
|---|---|---|
| `Proxy` | 19 GB | 5 times |
| `LT` | 41 GB | 11 times |
| `Standard` | 59 GB | 16 times |
| `HQ` | 88 GB | 24 times |

4K needs four times as much, and 50 pictures per second twice as much. Simple pictures need less.
In a test with difficult pictures, the VMAF score was 91 for `HQ`, 87 for `Standard`, 82 for `LT`
and 65 for `Proxy`; with simpler ones, it was 93 or more for all.

Because of these sizes, `resources.scratch` is required, see [CPU and memory](#cpu-and-memory).
The share needs the space too, and also keeps the original in the trash for a while.

- There is no `pixelFormat`. The result always has 10 bits and 4:2:2, which is twice as much
  colour detail as most videos have. Sources with more, such as 4:4:4, lose the rest.
- Videos stored as RGB, such as some screen recordings, and videos that can have transparent parts
  are refused. So are videos without any colour channel, and those whose pixel format or colour
  matrix ffkube does not know.
- A file that is marked as interlaced is refused, unless the profile has `interlaced:
  Deinterlace`. An interlaced file without that mark is only noticed with `Deinterlace` or
  `Refuse`. With `Ignore` it is converted, and the colours of moving things suffer.
- Colours keep their labels, and videos with the full colour range get the usual, limited one. A
  video without labels stays without them.
- `hdr: Keep` works in MOV and MKV.
- `minSavingPercent` keeps the original video if it is ProRes already and would hardly get
  smaller.

Prefer `container: mov`. MKV works, but not all programs for editing open it; ProRes in MP4 is
refused. ffmpeg reads the results without problems, but no program for editing was tested. Try a
few files with yours first.

### FFV1

Use the block `ffv1`. It has no options:

```yaml
  container: mkv
  video:
    ffv1: {}
  resources:
    scratch: 200Gi     # local disk for one result, required
```

FFV1 is lossless: the result has exactly the pixels of the original. It is made for
archives, and the Library of Congress prefers it in MKV files. Use it for videos that are stored
uncompressed or nearly so, such as captures from tape or DV.

**Do not use it for normal films, series or recordings.** H.264 and H.265 files become many
times larger and look no better, because what they have lost does not come back. Few
TVs and phones play FFV1. In small tests with generated videos:

| Original | Size of the FFV1 video |
|---|---|
| uncompressed, 10 bits (v210) | a third |
| DV | three quarters |
| ProRes 422 HQ | 2 times larger |
| MPEG-2 | 5 to 6 times larger |
| H.264, H.265 | 9 to 44 times larger |

`resources.scratch` must have room for the largest result. A conversion that needs more stops,
and the file stays where it is.

ffkube always proves the result. It decodes the finished file and compares a checksum of all
pixels with one of the original. This is the stage `Comparing`; it takes about as long as the
encoding. Only then does the original move to the trash. The original is refused, and stays
where it is, if

- ffmpeg reports damage in it. It would repair the pictures, and the archive would have the
  repairs without a sign of them. Recordings that begin in the middle of a scene count as damaged
- its size or pixel format changes on the way, as in some TV recordings
- it has frames that players do not show, for example because it was trimmed without encoding
- it has a pixel format that FFV1 would store differently, such as 8-bit RGB

`video.copy` keeps such files as they are. The proof has a limit: H.264 and H.265 have no
checksums, so some damage is decoded without any message. In a test with small damage in H.264,
ffmpeg missed about one in eight. The result then has the same wrong pixels as the original.

`pixelFormat`, `maxWidth`, `denoise`, `blackBars: Crop`, `hdr: ToneMap`, `interlaced` and `vmaf` are not allowed, because nothing may change.
Interlaced videos stay interlaced and keep their label. HDR10 needs `hdr: Keep`, as with the other encoders.
Closed captions inside the video data, as in American TV, are lost. Subtitle tracks are kept.
Audio is copied unless the profile converts it.

### Copy

Use the block `copy` to change only the container, for example from MKV to MP4:

```yaml
  container: mp4
  video:
    copy: {}
```

The video stays exactly as it is. There is no loss of quality, and it needs little CPU and
memory; most of the time goes into reading and writing the file. The rules for audio,
subtitles and attachments work as with an encoder. A file that already has the right
container, and in which the profile would not remove, convert or [mark](#default-tracks) anything, is moved to the
output unchanged.

Do not use it to save space, because the video keeps its size. It also does not help a
device that cannot play the video format itself.

What each container can take:

| Video | `mkv` | `mp4` | `mov` |
|---|---|---|---|
| H.264, H.265, MPEG-2, MPEG-4 | yes | yes | yes |
| AV1, VP9 | yes | yes | no |
| ProRes, DNxHD, Motion JPEG | yes | no | yes |
| VP8, FFV1, Theora, VC-1, WMV 7 and 8, MS-MPEG-4, Flash video | yes | no | no |
| HDR10, HLG | yes | yes | yes |
| HDR10+ in H.265 | yes | yes | yes |
| HDR10+ in VP9 | yes | no | no |
| Dolby Vision profile 8 | yes | yes | no |
| Dolby Vision profile 5 and 7 | yes | no | no |
| Transparent, 3D and 360 degree videos | yes | no | no |

Everything else is refused, and the file stays where it is. For some of these, ffmpeg would
write a file without an error, but with something missing. These are refused too:

- Files that do not say when each frame is shown. Many AVI files and some DVD files (MPG,
  VOB) are like this. They need an encoder.
- Files from a cutting tool with frames that players must skip, into MKV. MP4 and MOV can
  store that.
- H.265 recordings whose settings change on the way, into MP4 and MOV. To find these, every
  H.265 file for MP4 or MOV is read once more, in report mode too.

Before the original moves to the trash, the copy must have the same number of frames, at the
same times, with the same checksum. Sound must not have moved against the picture, and
colours, HDR data, pixel shape and rotation must be the same. Cover pictures are lost, as
with an encoder. No TVs or phones were tested, so try a few files with yours first.
[example-copy.yaml](../profiles/example-copy.yaml) is a complete profile.

## Files that need no conversion

`skip` moves files to the output unchanged. It is a list of up to 10 rules. In a rule, everything must
be true; one matching rule is enough:

```yaml
  skip:
    - { codecs: [hevc, av1], maxBitrate: 4M }
    - { codecs: [hevc, av1], maxWidth: 1000, maxBitrate: 1500k }
    - hdr: [DolbyVision, HDR10Plus, HLG]     # would be refused without hdr: ToneMap
```

| Option | Matches |
|---|---|
| `codecs` | video in one of these codecs |
| `maxSize` | files smaller than this, such as `500Mi` |
| `maxBitrate` | at most `4M` or `1500k` bits per second. This is the size of the whole file by its length, so audio counts too. Better than `maxSize` if files differ in length |
| `minWidth`, `maxWidth` | videos at least or at most this many pixels wide |
| `maxDuration` | files at most this long, such as `3m` for trailers |
| `pixelFormats` | `yuv420p` has 8 bits, `yuv420p10le` has 10 |
| `containers` | files that already are `mkv`, `mp4`, `mov`, `opus`, `m4a`, `mp3` or `flac` |
| `hdr` | `HDR10`, `HDR10Plus`, `HLG` or `DolbyVision` |
| `audioCodecs` | files in which **every** audio track has one of these codecs, or that have no audio. `pcm` is every kind of PCM. `dts` does not include DTS-HD MA, which is `dts-hd` |
| `audio` | files in which at least one track has `Atmos` or `DTSX`, which lose their height information in a conversion |
| `interlaced` | `true`: interlaced videos, `false`: only the others |

> [!WARNING]
> `interlaced` has to check the pictures, because labels in files are often wrong. The converter then
> decodes about 400 frames, which takes some seconds for each file. Add `codecs` or another option to
> the same rule: only files that match the rest of it are checked.

The names of codecs and pixel formats are those of `ffprobe`. A rule does not match if the file does
not say what it asks for, for example its length. With `mode: Report`, the message of each
`Transcode` names the rule that matched.

To leave files where they are instead of moving them, see
[which files are picked up](usage.md#which-files-are-picked-up).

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
| `pcm` | editing: uncompressed and large; not in MP4; has no bitrate |
| `mp3` | very old devices; only stereo and mono |

`pcm` gets as many bits as the original has: 16, 24 or 32, or floating point. Compressed tracks
such as AAC get 24 bits. `flac` stores at most 24 bits here. A track with more is copied with a
warning, or the file is refused if the container cannot store that track.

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

## Loudness

Films are often quiet with a few very loud moments, and one file is louder than the next. This brings converted tracks
to the same loudness, for example a stereo track for phones:

```yaml
  audio:
    addStereo: { codec: aac, bitrate: 160k }
    loudness: { target: -18 }                   # LUFS; a higher number is louder
```

`-23` is usual for TV in Europe, and `-18` is louder, for phones and small speakers. ffkube measures each track from start to end,
and then changes its volume once. Quiet and loud scenes stay as different as they were.

Loud moments would be distorted if the volume went up too far. `peaks` decides about that:

| `peaks` | What happens |
|---|---|
| `Keep` (default) | the track gets as loud as is possible without distortion; a warning says if that is less than `target` |
| `Limit` | the loudest moments are turned down by up to 10 dB, so that speech gets louder and explosions do not |

With `Limit`, a track with many loud moments still ends some LUFS below the target.

- **Only tracks that are converted change**: by `addStereo`, or `convertLossless` and `convertLossy` to `aac`, `opus`, `mp3`, `ac3` or
  `eac3`. Copied tracks keep their volume, also those that already have the codec of `convertLossy`. So do `flac`
  and `pcm`.
- It reads the whole file once more before the conversion, which takes a while from a slow share.
- The loudness of the result is measured, too. If it is wrong, the original stays.
- If the loudness cannot be measured, the file is converted without a change of the volume, with a warning.
- Report mode does not measure anything.

## Music, podcasts and audiobooks

Files without a video need a profile of their own. Its container is `opus`, `m4a`, `mp3` or `flac`, and it has no `video`
block:

```yaml
spec:
  container: opus
  audio:
    convertLossless: { codec: opus, bitrate: 160k }     # FLAC, ALAC, WAV and others
  skip:
    - audioCodecs: [mp3, aac]                           # moved to the output unchanged
```

| `container` | Codec | Good for |
|---|---|---|
| `opus` | `opus` | the best sound for its size |
| `m4a` | `aac` | Apple devices, audiobooks |
| `mp3` | `mp3` | old players and car radios |
| `flac` | `flac` | keeping lossless sound, for example instead of WAV |

A lossy file, such as an MP3, is refused unless `convertLossy` lists its codec or a `skip` rule moves it. Converting it costs a
little quality. A file that already is what the profile makes is moved unchanged, also an audiobook with the name `.m4b`.

| In the original | What happens |
|---|---|
| Title, artist, album, track and other tags | kept. M4A knows only a fixed list; a warning names those that are lost, such as MusicBrainz numbers and ReplayGain |
| Cover pictures | JPEG and PNG are kept byte for byte, others are removed with a warning. Opus files keep only one picture |
| Chapters | kept, but FLAC cannot store them, so there is a warning |
| Several audio tracks | refused; choose one with `audio.keepLanguages` |
| A video | refused, also if it is only a still picture that is not marked as a cover |

- The library must list the `extensions`, such as `[flac, wav, m4a, mp3]`. Other files in the folder, such as `cover.jpg`,
  `.cue` and `.lrc`, stay in the input folder.
- `song.flac` and `song.mp3` in one folder have the same result, `song.opus`. The second one fails and stays where it is.
- `loudness` brings every song to the same loudness, also quiet songs on an album. ReplayGain tags are removed then.
  Without `loudness`, they are kept.
- Some files do not say how long they are: raw AAC, Ogg, WMA, W64, CAF, MP3 without a header, and WAV that a program wrote
  to a pipe. ffkube cannot notice if such a file was cut off. If they are copied slowly to the share, set
  [`minAge`](usage.md#which-files-are-picked-up) in the library.
- **Every file gets a Job of its own**, by default one per node at a time. The conversion of a song takes seconds, and starting the
  Job often as long. Thousands of songs therefore take many hours, so give such a library a low `priority`.

[example-music.yaml](../profiles/example-music.yaml) is a complete profile.

## Default tracks

Players start with the track that is marked as the default, unless they have their own setting for
languages. For Japanese audio with German subtitles, or English ones if there are no German:

```yaml
  audio:
    defaultLanguages: [jpn]
  subtitles:
    defaultLanguages: [ger, eng]
```

The first language that the file has decides. Its first normal track gets the mark, all others of this kind lose it:

- If the language has several normal tracks and one is already the default, that one stays.
- Commentary and audio description are never chosen.
- Subtitles only for signs, songs or foreign parts (*forced*) are not chosen either. Those for
  the hard of hearing are, if there are no others. All of these are recognised by their flag or title, so a track
  without either can be the wrong one.

If the file has none of the languages, or without this option, the marks stay as they are. It does not remove a
track; that is `keepLanguages`. With `copy`, a file that only has the wrong default is written anew. A file that a
`skip` rule matches keeps its marks.

The marks of the result are checked before the original moves.

## MKV or MP4

The result is an MKV file, or an MP4 file with `container: mp4`. MP4 plays on more devices, but it
cannot store everything. `container: mov` is a relative of MP4 for programs that edit videos, see
[below](#mov).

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

### MOV

`container: mov` stores H.265, H.264 and ProRes, but not AV1 and VP9. Subtitles and fonts are
treated as in MP4. These things differ:

- PCM is stored as it is. Opus, FLAC and DTS are not: without a matching `convertLossless` or
  `convertLossy`, the file is refused.
- MOV has an old list of languages, and some are missing, such as Norwegian Bokmål (`nob`). Such a
  track stays, but without its language, and there is a warning.
- The marks "forced" of subtitles and "commentary" of audio get lost without a warning. The titles
  of the tracks stay.

## HDR

HDR videos have brighter highlights and more colours. On a screen without HDR they look grey and pale, unless the
player converts them. A profile decides what happens to them:

| `hdr` | HDR10 | HDR10+ and HLG | Dolby Vision |
|---|---|---|---|
| `Refuse` (default) | refused | refused | refused |
| `Keep` | stays HDR10 | refused | refused |
| `ToneMap` | becomes a normal video | becomes a normal video | refused |

A refused file fails with that message and stays where it is, unless the profile only [copies](#copy) it or
[moves it unchanged](#files-that-need-no-conversion).

### Keep HDR10

This needs 10-bit output:

```yaml
  video:
    pixelFormat: yuv420p10le
    hdr: Keep
```

The result must then have the same colour tags and brightness data, or the original
stays. VMAF was made for normal videos, so its score says little about HDR.

### HDR to SDR

For TVs, phones and players without HDR:

```yaml
  video:
    pixelFormat: yuv420p     # or yuv420p10le, which has smoother skies
    maxWidth: 1920           # optional, and much faster than in 4K
    hdr: ToneMap
```

Dark and middle tones, such as faces, keep their brightness. Only the highlights are pressed together, up to the
brightest point that the file names, or 1000 nits. Normal videos in the same library are converted as usual.

- **The HDR is gone for good** once the original is deleted from the trash. Try it with one film first, or use an
  [`FFmpegJob`](usage.md#one-file-once), which keeps the original.
- It is a fixed curve for the whole film. Very bright or very colourful scenes lose detail, and a version
  that a studio made for normal screens looks better.
- It takes extra time: in a test in Full HD, 6 CPU cores managed about 50 frames per second for this step alone. 4K has four
  times as many pixels. With `maxWidth` the video is scaled down first.
- The result must be labelled as a normal video, without brightness data of HDR, or the original stays.
- `verify.vmaf` and `targetVMAF` work, and compare with the original after the same change of colours.
- `minSavingPercent` does not bring the HDR original back.
- It is not allowed with `copy` and `ffv1`.

## Black bars

Many films have black bars that are part of the video. Players add their own bars where they need them, so
they can be cut off. A wide film then also fills a wide screen:

```yaml
  video:
    blackBars: Crop      # default: Keep
```

ffkube looks at 100 places of the video to find the bars. While it encodes, it then watches the bars in **every
frame**. If something appears there, such as a scene in another format or burned-in subtitles, it encodes the
file again with more of the picture, and says so in a warning. Nothing that is clearly visible gets lost, but
such a file can take twice as long. Report mode cannot know that yet, so it shows the smaller size.

- If in doubt, a bar stays. That includes bars that are dark grey, very noisy, or thinner than 16 pixels on both sides together,
  and videos where less than a third of the width or height would be left. A few black lines can stay at an edge.
- At the edges, a blur of up to 4 pixels does not count as picture, because compression makes one.
- The width in `crf` rules is that of the original with its bars, `maxWidth` counts for the result.
- **Try it with your player if you use picture subtitles** (Blu-ray, DVD) or styled ones (ASS). They were made for the
  picture with bars, and some players may show them in the wrong place. ffkube warns about each of them, but
  keeps them.
- `minSavingPercent` does not bring the original back if bars were cut off.
- The look at the start needs about 10 seconds for a film in Full HD, in report mode too, and more in 4K or from a slow share.
- It is not allowed with `copy` and `ffv1`, which do not change the picture.

## Noise

Old films, dark scenes and recordings of analogue TV have noise. It changes with every frame, so it takes a large part
of the file. This removes it:

```yaml
  video:
    denoise: Light      # or Medium, Strong; default: the noise stays
```

In a test with a generated video, weak noise, `Light` and H.265, the file was 30% smaller and closer to the picture
without noise than before. With `Medium` it was 45% smaller.

- **Fine texture is lost with the noise.** `Light` hardly changes a clean picture. `Strong` makes it visibly softer, and
  moving things can leave a faint trail. Start with `Light`, and look at one file first.
- **The grain of films is often intended.** Without `denoise`, AV1 can keep the look of it in a small file with `filmGrain`.
  The two do not work together.
- It works on every video of the library, also on those without noise.
- It takes hardly any time compared with the encoder.
- `verify.vmaf` and `targetVMAF` compare with the original after its noise was removed. They do not tell how much
  texture was lost.
- `minSavingPercent` does not bring the original back.
- For interlaced videos, set [`interlaced: Deinterlace`](#interlaced-video), too. Otherwise the two half-pictures are mixed.
- It is not allowed with `copy` and `ffv1`.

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

There is one exception to `minSavingPercent`: if the original video cannot be copied into the
container without a loss, see [Copy](#copy), the new video is kept, with a warning.

To see how close the new video looks to the original, add this to a profile:

```yaml
  verify:
    vmaf: { everyNthFrame: 5 }   # 1 measures every frame and takes longest
```

The status then has `vmaf`, the average from 0 to 100, and `vmafLow`, which all
but the worst 1% of frames reach. The score never changes what happens to a
file. VMAF was made for films, so for anime use it to compare settings. If a video
is scaled down, it is compared with the scaled-down original. For videos that stay HDR the score says little,
because VMAF was not made for them.

## A crf for each file

The same `crf` is too good for some files and not good enough for others. With `targetVMAF`, ffkube chooses it
for each file:

```yaml
  video:
    targetVMAF: { score: 95, minCRF: 17, maxCRF: 24 }
    x265:
      crf: [{ minWidth: 0, value: 20 }]    # where the search starts
```

Before the encoding, it converts 8 to 20 samples of 4 seconds from all parts of the video with several `crf` values
between the limits. It takes the highest one whose samples reach the score on average.
`kubectl get transcodes -o wide` shows the result in the column `CRF`.

- **Choose the limits with care.** They protect you where VMAF is wrong. Good ones are a few steps around the `crf`
  that you would use without `targetVMAF`.
- **VMAF is too kind to anime.** In a test with one hand-drawn film, x265 and `tune: animation`, a dark scene still
  had a score of 95 with `crf: 30`, although its fine texture was gone. With `crf: 22` it was nearly as good as the
  original, and VMAF gave only 1.5 points more. For anime, use a score of 96 or 97 and a low `maxCRF`, such as 23, and
  look at the results.
- In tests with two films, the samples were within one point of the whole file. One step of the `crf` is about one point.
- It takes extra time: up to 80 seconds of video for each value, and often 3 to 5 values. That is about 15% more for an
  episode of 24 minutes, and less for a film.
- If even `minCRF` does not reach the score, it is used, with a warning. If nothing can be measured, the file gets the `crf`
  from the rules, also with a warning. This is always so for videos that stay HDR, because VMAF was not
  made for them.
- It works with `x265`, `svtav1`, `x264` and `vp9`, but not with `filmGrain`. The report mode does not measure anything.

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

### Local disk

Each result is first written to the local disk of the worker, and only copied to the share after
its checks. Normally the space follows from the size of the source. For results that are much
larger, set it yourself; ProRes and FFV1 require it:

```yaml
spec:
  resources:
    scratch: 150Gi
```

Only workers with this much local disk convert the files of this profile. A result
can use 95% of it. If it gets larger, the conversion stops, the file fails with a message that
names `resources.scratch`, and the original stays where it is.

With ProRes, the message also says how much would be enough. If even black pictures would not fit,
the file is refused before the encoding. That limit is low, so most files that are too large are
only stopped on the way. Report mode warns about every file that might not fit.
