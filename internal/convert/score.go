package convert

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/media"
	"github.com/Toastyice/ffkube/internal/plan"
)

// Score says how close a video looks to its original, from 0 to 100.
type Score struct {
	Mean float64 `json:"mean"`
	// Low is what all but the worst 1% of the measured frames reach. The mean
	// hides short ugly scenes.
	Low float64 `json:"low"`
}

// scoreResult measures the finished file if the profile asks for it.
func (c *Converter) scoreResult(ctx context.Context, scratch string, info *media.Info, src media.Tracks,
	pl *plan.Plan, encoded string, spec *v1alpha1.VMAFSpec, st *state) error {
	if spec == nil || st.VideoKept {
		return nil
	}
	var err error
	st.VMAF, err = c.score(ctx, scratch, info, src, pl, encoded, st.Frames, spec.EveryNthFrame)
	if ctx.Err() != nil {
		return ctx.Err()
	} else if err != nil {
		// The file is verified; a missing score is no reason to lose it.
		st.Warnings = append(st.Warnings, fmt.Sprintf("VMAF was not measured: %.200s", err))
	}
	return nil
}

func (c *Converter) score(ctx context.Context, scratch string, info *media.Info, src media.Tracks,
	pl *plan.Plan, encoded string, frames int64, nth int32) (*Score, error) {
	video := src[pl.Video().Source.Index]
	tolerance, expected := int64(0), pl.Frames(video.Packets)
	if expected != video.Packets {
		tolerance = 2 // at the end of the video
	}
	if diff := expected - frames; max(diff, -diff) > tolerance {
		// Every later pair would be two different pictures.
		return nil, fmt.Errorf("the result has %d frames, expected %d", frames, expected)
	}
	video.Packets = expected // for the progress
	c.Log.Info("measuring VMAF", "everyNthFrame", nth)
	c.show(Progress{Stage: StageScoring, Percent: 100})
	began := time.Now()
	table := filepath.Join(scratch, "vmaf.csv")
	s, err := c.measure(ctx, StageScoring, pl.ScoreArgs(info.Path, plan.Part{}, encoded, table, nth, c.Threads), table, video)
	if err != nil {
		return nil, err
	}
	c.Log.Info("measured VMAF", "mean", s.Mean, "low", s.Low, "seconds", int(time.Since(began).Seconds()))
	return s, nil
}

// measure runs ffmpeg with plan.ScoreArgs and reads its table.
func (c *Converter) measure(ctx context.Context, stage string, args []string, table string, video media.Track) (*Score, error) {
	// Its messages are in the log. They say nothing about the result.
	if _, err := c.runFFmpeg(ctx, stage, args, video, math.MaxInt64); err != nil {
		return nil, err
	}
	f, err := os.Open(table)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readScores(f)
}

// readScores reads the table that libvmaf writes, one line per measured frame.
func readScores(r io.Reader) (*Score, error) {
	table := csv.NewReader(r)
	table.ReuseRecord = true // a long recording has 100,000 lines
	header, err := table.Read()
	if err != nil {
		return nil, fmt.Errorf("read scores: %w", err)
	}
	column := slices.Index(header, "vmaf")
	if column < 0 {
		return nil, errors.New("the scores have no vmaf column")
	}
	var scores []float64
	sum := 0.0
	for {
		line, err := table.Read()
		if errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, fmt.Errorf("read scores: %w", err)
		}
		v, err := strconv.ParseFloat(line[column], 64)
		if err != nil {
			return nil, fmt.Errorf("read scores: %w", err)
		}
		scores = append(scores, v)
		sum += v
	}
	if len(scores) == 0 {
		return nil, errors.New("no frame was measured")
	}
	slices.Sort(scores)
	return &Score{Mean: sum / float64(len(scores)), Low: scores[len(scores)/100]}, nil
}
