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
	for _, target := range []error{ErrBadInput, ErrVerify, ErrExists, ErrGone, ErrReplaced, plan.ErrUnsupported, media.ErrUnreadable} {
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
	// Progress is called at every new stage and while encoding. Optional.
	Progress func(Progress)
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
	// ExpectBytes and ExpectMtime (Unix seconds) name the version of the
	// source that was queued. 0 accepts any.
	ExpectBytes, ExpectMtime int64
}

type Result struct {
	Action       string  `json:"action"` // converted, moved or resumed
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
	Seconds    float64  `json:"seconds"`
	Frames     int64    `json:"frames,omitempty"` // 0 if nothing was encoded
	AverageFPS float64  `json:"averageFps,omitempty"`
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
	if err == nil && p.Spec.Video.Interlaced != v1alpha1.InterlacedIgnore && !plan.Moves(info, video, &p.Spec) {
		fields, err := c.prober().CountFields(ctx, info, video)
		if err != nil {
			return info, nil, err
		}
		for i := range info.Streams {
			if info.Streams[i].Index == video.Index {
				info.Streams[i].Fields = fields
			}
		}
	}
	pl, err := plan.Build(info, &p.Spec, plan.Options{Threads: c.Threads})
	return info, pl, err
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

func (c *Converter) Convert(ctx context.Context, req Request) (*Result, error) {
	began := time.Now()
	if err := req.Folders.check(req.Source); err != nil {
		return nil, err
	}
	job, err := openJob(req.Folders, req.Source)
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
		c.Log.Info("finished an earlier, interrupted run", "output", done.Output)
		if fi, err := os.Lstat(src); err != nil || done.isSource(fi) {
			return done.result("resumed", done.Elapsed+time.Since(began)), nil
		}
		c.Log.Info("a newer version of the source exists, converting it")
	}

	before, info, pl, err := c.inspect(ctx, req)
	if err != nil {
		return nil, err
	}
	st := &state{
		Source: req.Source, SourceBytes: before.Size(), SourceModTime: before.ModTime(),
		Output: OutputName(req.Source, pl), KeepOriginal: req.KeepOriginal,
		Dropped: pl.Dropped, Warnings: pl.Warning,
		SourceVideo: describeVideo(info), OutputVideo: describeVideo(info),
	}
	c.Log.Info("checking source", "file", req.Source, "bytes", before.Size())
	tracks, err := c.prober().ScanPackets(ctx, src)
	if err != nil {
		return nil, err
	}
	drift := req.Profile.Spec.Verify.MaxDurationDrift.Duration
	if err := checkComplete(info, tracks, drift); err != nil {
		return nil, err
	}
	if info.Duration == 0 {
		st.Warnings = append(st.Warnings, "the source header has no duration, so a cut-off file cannot be detected")
	}

	encoded := src
	action := "moved"
	if !pl.Move {
		action = "converted"
		scratch, err := os.MkdirTemp(req.Scratch, "ffkube-")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(scratch)
		encoded, err = c.encode(ctx, scratch, info, tracks, pl, &req.Profile.Spec, st)
		if err != nil {
			return nil, err
		}
		if v := req.Profile.Spec.Verify.VMAF; v != nil && !st.VideoKept {
			st.VMAF, err = c.score(ctx, scratch, info, tracks, pl, encoded, st.Frames, v.EveryNthFrame)
			if ctx.Err() != nil {
				return nil, ctx.Err()
			} else if err != nil {
				// The file is verified; a missing score is no reason to lose it.
				st.Warnings = append(st.Warnings, fmt.Sprintf("VMAF was not measured: %.200s", err))
			}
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
	if pl.Move && !req.KeepOriginal {
		// Nothing was encoded, so the original itself is the output.
		if err := job.move(st); err != nil {
			return nil, err
		}
		return st.result(action, time.Since(began)), nil
	}
	st.Elapsed = time.Since(began)
	if err := job.stage(ctx, encoded, st, before.Mode().Perm()); err != nil {
		return nil, fmt.Errorf("stage output: %w", err)
	}
	if err := job.finish(st); err != nil {
		return nil, err
	}
	return st.result(action, time.Since(began)), nil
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
	video := pl.Video()
	want := spec.Verify.MinSavingPercent
	if want == 0 || video.Source.Codec != video.Codec || pl.Scaled || pl.Deinterlaced {
		return out, nil
	}
	oldBytes, newBytes := src[video.Source.Index].Bytes, got[0].Bytes
	saved := percentSaved(oldBytes, newBytes)
	if saved >= float64(want) {
		return out, nil
	}
	if err := os.Remove(out); err != nil {
		return "", err
	}
	reason := fmt.Sprintf("re-encoding saved %.1f%% of the video, less than %d%%", saved, want)
	c.Log.Info("keeping the original video", "reason", reason)
	st.VideoKept = true
	st.Warnings = append(st.Warnings, reason+"; kept the original video")
	out = filepath.Join(scratch, "remuxed"+pl.Extension())
	_, err = c.runAndVerify(ctx, info, src, pl.KeepVideo(reason), spec, out, st)
	return out, err
}

func (c *Converter) runAndVerify(ctx context.Context, info *media.Info, src media.Tracks, pl *plan.Plan,
	spec *v1alpha1.TranscodeProfileSpec, out string, st *state) (media.Tracks, error) {
	video := pl.Video()
	began := time.Now()
	track := src[video.Source.Index]
	track.Packets = pl.Frames(track.Packets) // for the progress
	warnings, err := c.runFFmpeg(ctx, StageEncoding, pl.Args(info.Path, out), track)
	if err != nil {
		return nil, err
	}
	encoding := time.Since(began)
	st.Warnings = append(st.Warnings, warnings...)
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
	st.OutputVideo = describeVideo(outInfo)
	if !video.Copied() {
		st.Frames = outTracks[0].Packets
		st.AverageFPS = float64(st.Frames) / encoding.Seconds()
	}
	return outTracks, checkOutput(pl, src, outInfo, outTracks, spec.Verify.MaxDurationDrift.Duration)
}

func describeVideo(info *media.Info) string {
	s, err := plan.MainVideo(info)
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
