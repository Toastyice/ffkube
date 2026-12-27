package convert

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/media"
	"github.com/Toastyice/ffkube/internal/plan"
)

// applyTarget returns the plan with the crf that targetVMAF leads to, if the profile has it. If that cannot be
// found out, it is the one of the profile, with a warning.
func (c *Converter) applyTarget(ctx context.Context, scratch string, info *media.Info, tracks media.Tracks, pl *plan.Plan,
	spec *v1alpha1.TranscodeProfileSpec, st *state) (*plan.Plan, error) {
	if spec.Video.TargetVMAF == nil {
		return pl, nil
	}
	video := pl.Video().Source
	fallback := func(why string) (*plan.Plan, error) {
		c.Log.Warn("targetVMAF is not used", "reason", why)
		st.Warnings = append(st.Warnings, fmt.Sprintf("crf %d of the profile was used, because %.200s", plan.ProfileCRF(&spec.Video, video), why))
		return pl, nil
	}
	if video.HDR() != "" && !pl.ToneMapped {
		return fallback("VMAF was not made for HDR")
	}
	crf, warning, err := c.chooseCRF(ctx, scratch, info, video, tracks[video.Index], spec)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	} else if err != nil {
		return fallback("the samples could not be measured: " + err.Error())
	}
	if warning != "" {
		st.Warnings = append(st.Warnings, warning)
	}
	st.CRF = crf
	return plan.Build(info, plan.WithCRF(spec, crf), plan.Options{Threads: c.Threads})
}

// chooseCRF encodes samples of the video with several crf values, and returns the
// highest one that looks good enough. The second result is a warning for the status.
func (c *Converter) chooseCRF(ctx context.Context, scratch string, info *media.Info, source media.Stream, video media.Track,
	spec *v1alpha1.TranscodeProfileSpec) (int32, string, error) {
	target := spec.Video.TargetVMAF
	began := time.Now()
	parts := plan.Samples(video.Span())
	scores := map[int32]float64{}
	crf, done := plan.NextCRF(scores, plan.ProfileCRF(&spec.Video, source), target.MinCRF, target.MaxCRF, float64(target.Score))
	for !done {
		score, err := c.tryCRF(ctx, scratch, info, video, plan.WithCRF(spec, crf), parts)
		if err != nil {
			return 0, "", err
		}
		scores[crf] = score
		c.Log.Info("measured samples", "crf", crf, "vmaf", scores[crf], "samples", len(parts))
		crf, done = plan.NextCRF(scores, 0, target.MinCRF, target.MaxCRF, float64(target.Score))
	}
	c.Log.Info("chose the crf", "crf", crf, "vmaf", scores[crf], "target", target.Score, "seconds", int(time.Since(began).Seconds()))
	if scores[crf] < float64(target.Score) {
		return crf, fmt.Sprintf("the samples only reach VMAF %.1f with the lowest crf of targetVMAF, %d", scores[crf], crf), nil
	}
	return crf, "", nil
}

// tryCRF returns the average score of all samples.
func (c *Converter) tryCRF(ctx context.Context, scratch string, info *media.Info, video media.Track,
	spec *v1alpha1.TranscodeProfileSpec, parts []plan.Part) (float64, error) {
	pl, err := plan.Build(info, spec, plan.Options{Threads: c.Threads})
	if err != nil {
		return 0, err
	}
	sample, table := filepath.Join(scratch, "sample.mkv"), filepath.Join(scratch, "sample.csv")
	defer os.Remove(sample)
	sum := 0.0
	for _, part := range parts {
		room, err := c.room(scratch)
		if err != nil {
			return 0, err
		}
		if _, err := c.runFFmpeg(ctx, StageSampling, pl.SampleArgs(info.Path, sample, part), video, room); err != nil {
			return 0, err
		}
		const everyNthFrame = 5
		s, err := c.measure(ctx, StageSampling, pl.ScoreArgs(info.Path, part, sample, table, everyNthFrame, c.Threads), table, video)
		if err != nil {
			return 0, err
		}
		sum += s.Mean
	}
	return sum / float64(len(parts)), nil
}
