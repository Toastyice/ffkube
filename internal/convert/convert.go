// Package convert turns one source file into one verified output file.
//
// The order of steps protects the original: encode to scratch, verify, copy
// to staging, record state, move the original to the trash, and only then
// rename the staged file into the output folder. Every step after the state
// record can be repeated safely.
package convert

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/media"
	"github.com/Toastyice/ffkube/internal/plan"
)

var (
	// ErrBadInput means the source is damaged.
	ErrBadInput = errors.New("damaged input")
	// ErrVerify means the encoded file does not match the source.
	ErrVerify = errors.New("output failed verification")
	// ErrExists means another file already has the output's name.
	ErrExists = errors.New("output already exists")
	// ErrGone means there is no source and nothing to resume.
	ErrGone = errors.New("the source no longer exists")
	// ErrReplaced means the source is not the version that was queued.
	ErrReplaced = errors.New("the source was replaced by another version, which is queued separately")
)

// Permanent reports whether retrying the same file is pointless.
func Permanent(err error) bool {
	for _, target := range []error{ErrBadInput, ErrVerify, ErrExists, ErrGone, ErrReplaced, ErrTooLarge, ErrCommand, plan.ErrUnsupported, media.ErrUnreadable} {
		if errors.Is(err, target) {
			return true
		}
	}
	return false
}

type Converter struct {
	FFmpeg  string
	FFprobe string
	Threads int
	Log     *slog.Logger
	// ScratchLimit is how many bytes a conversion may have in the scratch folder at
	// the same time. 0 means no limit.
	ScratchLimit int64
	// LockWait is how long PublishFolder waits, in total, for files that another run has locked.
	LockWait time.Duration
	// Progress is called at every new stage and while encoding. Optional.
	Progress func(Progress)

	dir string // where ffmpeg runs, if it matters
}

type Request struct {
	Profile *v1alpha1.TranscodeProfile
	Folders Folders
	// Source is relative to Folders.Input.
	Source string
	// Scratch is where the encoder writes. Empty uses the system default.
	Scratch string
	// KeepOriginal leaves the source where it is.
	KeepOriginal bool
	// Hold leaves the result in the staging folder and the original in its place, until
	// PublishFolder.
	Hold bool
	// ID tells requests for the same source apart, such as with two profiles. Runs with
	// the same ID are attempts of one request: the next one goes on where the last one
	// stopped, and does nothing if that was a success.
	ID string
	// ExpectBytes and ExpectMtime (Unix seconds) name the version of the
	// source that was queued. 0 accepts any.
	ExpectBytes, ExpectMtime int64
}

type Result struct {
	Action       string  `json:"action"` // converted, moved, resumed, or created by a Command
	Source       string  `json:"source"`
	Output       string  `json:"output"`
	Trash        string  `json:"trash,omitempty"`
	SourceBytes  int64   `json:"sourceBytes"`
	OutputBytes  int64   `json:"outputBytes"`
	SavedPercent float64 `json:"savedPercent"`
	VideoKept    bool    `json:"videoKept,omitempty"`
	// SourceVideo and OutputVideo look like "h264 2560x1440".
	SourceVideo string `json:"sourceVideo,omitempty"`
	OutputVideo string `json:"outputVideo,omitempty"`
	// Seconds is the whole run, AverageFPS only the encoding.
	Seconds float64 `json:"seconds"`
	// Held means that the result waits in the staging folder, see Request.Hold.
	Held       bool     `json:"held,omitempty"`
	Frames     int64    `json:"frames,omitempty"` // 0 if nothing was encoded
	AverageFPS float64  `json:"averageFps,omitempty"`
	CRF        int32    `json:"crf,omitempty"`  // 0 if the profile alone decided
	VMAF       *Score   `json:"vmaf,omitempty"` // nil if not measured
	Dropped    []string `json:"dropped,omitempty"`
	Warnings   []string `json:"warnings,omitempty"`
}

func (c *Converter) prober() media.Prober { return media.Prober{FFprobe: c.FFprobe, FFmpeg: c.FFmpeg} }

// Plan probes a file and returns what Convert would do. It changes nothing.
func (c *Converter) Plan(ctx context.Context, path string, p *v1alpha1.TranscodeProfile) (*media.Info, *plan.Plan, error) {
	if err := readable(path); err != nil {
		return nil, nil, err
	}
	info, err := c.prober().Probe(ctx, path)
	if err != nil {
		return nil, nil, err
	}
	// This takes some seconds, so only if it matters. Build reports the error.
	video, err := plan.MainVideo(info)
	if err == nil && plan.NeedsPictures(info, video, &p.Spec) {
		fields, err := c.prober().CountFields(ctx, info, video)
		if err != nil {
			return info, nil, err
		}
		video.Fields = fields
		setVideo(info, video)
	}
	if err == nil && plan.NeedsBars(info, video, &p.Spec) {
		if video.Picture, err = c.prober().FindPicture(ctx, info, video); err != nil {
			return info, nil, err
		}
		setVideo(info, video)
	}
	if err == nil && plan.NeedsParameterSets(info, video, &p.Spec) {
		changes, err := c.prober().ParameterSetsChange(ctx, path, video)
		if err != nil {
			return info, nil, err
		}
		video.SetsChange = changes
		setVideo(info, video)
	}
	pl, err := plan.Build(info, &p.Spec, plan.Options{Threads: c.Threads})
	return info, pl, err
}

func setVideo(info *media.Info, video media.Stream) {
	for i := range info.Streams {
		if info.Streams[i].Index == video.Index {
			info.Streams[i] = video
		}
	}
}

// readable separates I/O problems, which may pass, from damaged files.
func readable(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if st.Size() == 0 {
		return fmt.Errorf("%w: file is empty", ErrBadInput)
	}
	_, err = io.CopyN(io.Discard, f, min(st.Size(), 1<<20))
	return err
}

// expects reports whether a file is the version to convert.
func (r *Request) expects(size int64, modTime time.Time) bool {
	return (r.ExpectBytes == 0 || r.ExpectBytes == size) && (r.ExpectMtime == 0 || r.ExpectMtime == modTime.Unix())
}

// OutputName is the path of the result relative to the output folder.
func OutputName(source string, p *plan.Plan) string {
	if p.Move {
		return source
	}
	return strings.TrimSuffix(source, filepath.Ext(source)) + p.Extension()
}

// inspect makes all decisions that need no reading of the whole file. Convert and
// Preview share it, so that a preview cannot differ from the conversion.
// The media info is also returned with an error if the file was readable.
func (c *Converter) inspect(ctx context.Context, req Request) (os.FileInfo, *media.Info, *plan.Plan, error) {
	src := filepath.Join(req.Folders.Input, req.Source)
	before, err := os.Lstat(src)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil, fmt.Errorf("%w: %s", ErrGone, req.Source)
	} else if err != nil {
		return nil, nil, nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, nil, nil, fmt.Errorf("%w: not a regular file", plan.ErrUnsupported)
	}
	if !req.expects(before.Size(), before.ModTime()) {
		return nil, nil, nil, ErrReplaced
	}
	c.show(Progress{Stage: StageChecking})
	info, pl, err := c.Plan(ctx, src, req.Profile)
	if err != nil {
		return nil, info, nil, err
	}
	// Fail now rather than after hours of encoding.
	return before, info, pl, mustNotExist(filepath.Join(req.Folders.Output, OutputName(req.Source, pl)))
}

// lookTwice repeats look if it finds the source damaged. ffprobe ends normally after a
// read error, so a NAS that restarts looks like a file that was cut off.
func (c *Converter) lookTwice(ctx context.Context, src string, look func() error) error {
	err := look()
	if !errors.Is(err, ErrBadInput) && !errors.Is(err, media.ErrUnreadable) {
		return err
	}
	c.Log.Info("the source seems to be damaged, reading it again", "error", err)
	if err := readAll(ctx, src); err != nil {
		return fmt.Errorf("read the source: %w", err)
	}
	return look()
}

func (c *Converter) Convert(ctx context.Context, req Request) (*Result, error) {
	began := time.Now()
	if req.Folders.Trash == "" && !req.KeepOriginal {
		return nil, errors.New("the trash folder is not set")
	}
	if err := req.Folders.check(req.Source); err != nil {
		return nil, err
	}
	job, err := openJob(req.Folders, req.Source, req.ID)
	if err != nil {
		return nil, err
	}
	defer job.close()

	done, err := job.resume(req)
	if err != nil {
		return nil, fmt.Errorf("resume earlier run: %w", err)
	}
	src := filepath.Join(req.Folders.Input, req.Source)
	if done != nil {
		c.Log.Info("an earlier run did the work", "output", done.Output, "held", done.waits())
		if fi, err := os.Lstat(src); err != nil || done.isSource(fi) {
			return done.result("resumed", done.Elapsed+time.Since(began)), nil
		}
		c.Log.Info("a newer version of the source exists, converting it")
	}

	var before os.FileInfo
	var info *media.Info
	var pl *plan.Plan
	var tracks media.Tracks
	err = c.lookTwice(ctx, src, func() (err error) {
		if before, info, pl, err = c.inspect(ctx, req); err != nil {
			return err
		}
		c.Log.Info("checking source", "file", req.Source, "bytes", before.Size())
		if tracks, err = c.prober().ScanPackets(ctx, src); err != nil {
			return err
		}
		return checkComplete(info, pl.AudioOnly, tracks, req.Profile.Spec.Verify.MaxDurationDrift.Duration)
	})
	if err != nil {
		return nil, err
	}
	if !pl.Move {
		if pl, err = c.applyLoudness(ctx, info, pl, &req.Profile.Spec); err != nil {
			return nil, err
		}
	}
	st := &state{
		Source: req.Source, SourceBytes: before.Size(), SourceModTime: before.ModTime(),
		Output: OutputName(req.Source, pl), KeepOriginal: req.KeepOriginal,
		Dropped: pl.Dropped, Warnings: pl.Warning,
		SourceVideo: describe(info), OutputVideo: describe(info),
	}
	if !pl.Move && pl.CopiesVideo() {
		if err := checkCopyable(pl, tracks); err != nil {
			return nil, err
		}
	}
	if info.Duration == 0 {
		st.Warnings = append(st.Warnings, "the source header has no duration, so a cut-off file cannot be detected")
	}

	encoded := src
	action := "moved"
	if !pl.Move {
		action = "converted"
		if err := c.checkProResSize(pl, &req.Profile.Spec, tracks); err != nil {
			return nil, err
		}
		scratch, err := os.MkdirTemp(req.Scratch, "ffkube-")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(scratch)
		pl, encoded, err = c.encodeWithTarget(ctx, scratch, info, tracks, pl, &req.Profile.Spec, st)
		if err != nil {
			return nil, proresHint(err, pl, &req.Profile.Spec, tracks)
		}
		if err := c.scoreResult(ctx, scratch, info, tracks, pl, encoded, req.Profile.Spec.Verify.VMAF, st); err != nil {
			return nil, err
		}
	}

	after, err := os.Lstat(src)
	if err != nil {
		return nil, err
	}
	if after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		return nil, errors.New("the source changed during the conversion")
	}

	c.show(Progress{Stage: StagePublishing, Percent: 100})
	st.Elapsed = time.Since(began)
	if pl.Move && !req.KeepOriginal {
		// Nothing was encoded, so the original itself is the output.
		st.Held = req.Hold
		err = job.move(st)
	} else {
		err = job.stage(ctx, encoded, st, before.Mode().Perm())
	}
	if err == nil && !req.Hold {
		err = job.finish(st)
	}
	if err != nil {
		return nil, err
	}
	return st.result(action, time.Since(began)), nil
}

// encodeWithTarget looks for the crf if the profile wants that, and encodes. If a part of
// the picture turns out to be in the black bars, it does both again without cutting
// that off. The area only grows, so this ends.
func (c *Converter) encodeWithTarget(ctx context.Context, scratch string, info *media.Info, src media.Tracks,
	pl *plan.Plan, spec *v1alpha1.TranscodeProfileSpec, st *state) (*plan.Plan, string, error) {
	before := slices.Clone(st.Warnings)
	for {
		final, err := c.applyTarget(ctx, scratch, info, src, pl, spec, st)
		if err != nil {
			return pl, "", err
		}
		encoded, err := c.encode(ctx, scratch, info, src, final, spec, st)
		var hidden *hiddenPicture
		if !errors.As(err, &hidden) {
			return final, encoded, err
		}
		c.Log.Warn("encoding again", "reason", err)
		video := pl.Video().Source
		video.Picture = hidden.area
		setVideo(info, video)
		larger, err := plan.Build(info, spec, plan.Options{Threads: c.Threads})
		if err != nil {
			return pl, "", err
		}
		pl = larger
		st.Warnings = append(slices.Clone(before), hidden.Error()+", so it was encoded again with more of the picture")
		st.CRF = 0
	}
}

// encode runs the plan, and falls back to keeping the original video if
// re-encoding the same codec was not worth it. It returns a verified file.
func (c *Converter) encode(ctx context.Context, scratch string, info *media.Info, src media.Tracks,
	pl *plan.Plan, spec *v1alpha1.TranscodeProfileSpec, st *state) (string, error) {
	out := filepath.Join(scratch, "encoded"+pl.Extension())
	got, err := c.runAndVerify(ctx, info, src, pl, spec, out, st)
	if err != nil {
		return "", err
	}
	if pl.AudioOnly {
		return out, nil
	}
	video := pl.Video()
	want := spec.Verify.MinSavingPercent
	if want == 0 || video.Copied() || video.Source.Codec != video.Codec || pl.Scaled || pl.Cropped || pl.Denoised || pl.ToneMapped || pl.Deinterlaced {
		return out, nil
	}
	oldBytes, newBytes := src[video.Source.Index].Bytes, got[0].Bytes
	saved := percentSaved(oldBytes, newBytes)
	if saved >= float64(want) {
		return out, nil
	}
	reason := fmt.Sprintf("re-encoding saved %.1f%% of the video, less than %d%%", saved, want)
	if saved < 0 {
		reason = fmt.Sprintf("the re-encoded video is %s than the original, instead of saving %d%%", SizeChange(oldBytes, newBytes), want)
	}
	problem := pl.CopyProblem()
	if problem == nil {
		problem = checkCopyable(pl, src)
	}
	if problem != nil {
		c.Log.Info("keeping the new video", "reason", problem)
		st.Warnings = append(st.Warnings, reason+"; kept the new video, because the original cannot be copied without a loss")
		return out, nil
	}
	if pl.LosesParameterSets() {
		changes, err := c.prober().ParameterSetsChange(ctx, info.Path, video.Source)
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		// The encoded file is verified. A copy could be damaged without any message.
		why := ""
		if err != nil {
			c.Log.Warn("cannot read the parameter sets of the original video", "error", err)
			why = "it is not certain that the container can store the original video"
		} else if changes {
			why = "the original video changes its settings on the way, which the container cannot store"
		}
		if why != "" {
			st.Warnings = append(st.Warnings, reason+"; kept the new video, because "+why)
			return out, nil
		}
	}
	if err := os.Remove(out); err != nil {
		return "", err
	}
	c.Log.Info("keeping the original video", "reason", reason)
	st.VideoKept, st.CRF = true, 0
	st.Warnings = append(st.Warnings, reason+"; kept the original video")
	out = filepath.Join(scratch, "remuxed"+pl.Extension())
	_, err = c.runAndVerify(ctx, info, src, pl.KeepVideo(reason), spec, out, st)
	return out, err
}

func (c *Converter) runAndVerify(ctx context.Context, info *media.Info, src media.Tracks, pl *plan.Plan,
	spec *v1alpha1.TranscodeProfileSpec, out string, st *state) (_ media.Tracks, err error) {
	var warnings []string
	defer func() {
		// The source could be read before, so another try can help.
		if errors.Is(err, ErrVerify) && slices.ContainsFunc(warnings, func(w string) bool { return strings.Contains(w, unread) }) {
			err = fmt.Errorf("the source could not be read to the end: %s", err.Error()) // no longer permanent
		}
	}()
	if s, ok := pl.PictureTag(); ok {
		file, err := c.writePictureTag(ctx, info.Path, s, filepath.Dir(out))
		if err != nil {
			return nil, err
		}
		pl = pl.WithTagFile(file)
	}
	video := pl.Outputs[0]
	began := time.Now()
	track := src[video.Source.Index]
	track.Packets = pl.Frames(track.Packets) // for the progress; 0 without a video
	room, err := c.room(filepath.Dir(out))
	if err != nil {
		return nil, err
	}
	stage, args, hash := StageEncoding, pl.WatchBars(out+".").Args(info.Path, out), out+".source-hash"
	switch {
	case pl.AudioOnly:
	case video.Copied():
		// The checksum is a second output, so that the source is read only once.
		stage, args = StageCopying, append(args, plan.HashArgs(video.Source, hash)...)
	case pl.Lossless:
		args = append(args, pl.SourceHashArgs(sourceHash(out))...)
	}
	warnings, err = c.runFFmpeg(ctx, stage, args, track, room)
	if err != nil {
		return nil, sourceError(err)
	}
	encoding := time.Since(began)
	st.Warnings = append(st.Warnings, warnings...)
	if err := checkBars(pl, out+"."); err != nil {
		return nil, err
	}
	c.Log.Info("verifying output")
	c.show(Progress{Stage: StageVerifying, Percent: 100})
	outInfo, err := c.prober().Probe(ctx, out)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrVerify, err)
	}
	outTracks, err := c.prober().ScanPackets(ctx, out)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrVerify, err)
	}
	st.OutputVideo = describe(outInfo)
	if !pl.AudioOnly && !video.Copied() {
		st.Frames = outTracks[0].Packets
		st.AverageFPS = float64(st.Frames) / encoding.Seconds()
	}
	if err := checkOutput(pl, src, outInfo, outTracks, spec.Verify.MaxDurationDrift.Duration); err != nil {
		return nil, err
	}
	if err := c.checkLoudness(ctx, pl, out); err != nil {
		return nil, err
	}
	if pl.AudioOnly {
		st.Warnings = append(st.Warnings, lostInAudio(pl, info, outInfo)...)
	}
	if pl.CopiesVideo() {
		if err := checkCopy(pl, src, outInfo, outTracks); err != nil {
			return nil, err
		}
		if err := c.checkHash(ctx, hash, out, outInfo.Streams[0]); err != nil {
			return nil, err
		}
		if w := hiddenStart(src[video.Source.Index], outTracks[outInfo.Streams[0].Index]); w != "" {
			st.Warnings = append(st.Warnings, w)
		}
	}
	if pl.Lossless { // also if the original video was kept instead of the encoded one
		if err := c.checkLossless(ctx, pl, out, outInfo.Streams[0], src[video.Source.Index], outTracks[0]); err != nil {
			return nil, err
		}
	}
	return outTracks, nil
}

// describe names the video, or the audio of a file without one.
func describe(info *media.Info) string {
	s, err := plan.MainVideo(info)
	if audio := info.OfType("audio"); err != nil && len(info.OfType("video")) == 0 && len(audio) > 0 {
		return describeAudio(audio[0].Codec, audio[0].Channels)
	}
	if err != nil {
		return ""
	}
	width, height := s.ShownSize()
	return fmt.Sprintf("%s %dx%d", s.Codec, width, height)
}

func percentSaved(before, after int64) float64 {
	if before <= 0 {
		return 0
	}
	return 100 * float64(before-after) / float64(before)
}
