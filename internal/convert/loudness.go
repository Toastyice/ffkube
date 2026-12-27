package convert

import (
	"context"
	"fmt"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/media"
	"github.com/Toastyice/ffkube/internal/plan"
)

// applyLoudness measures the tracks that get another volume, and returns the plan with it.
func (c *Converter) applyLoudness(ctx context.Context, info *media.Info, pl *plan.Plan, spec *v1alpha1.TranscodeProfileSpec) (*plan.Plan, error) {
	outputs := pl.Unmeasured()
	if len(outputs) == 0 {
		return pl, nil
	}
	c.Log.Info("measuring the loudness", "tracks", len(outputs))
	c.show(Progress{Stage: StageMeasuring})
	measured, err := c.prober().Loudness(ctx, pl.SourceLoudnessArgs(info.Path, outputs))
	if err == nil {
		err = pl.SetLoudness(info, measured)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	} else if err != nil {
		// The sound is as good as without the option, so this is no reason to refuse the file.
		c.Log.Warn("cannot measure the loudness", "error", err)
		pl.Warning = append(pl.Warning, fmt.Sprintf("the volume was not changed, because the loudness could not be measured: %.200s", err))
		return pl, nil
	}
	return plan.Build(info, spec, plan.Options{Threads: c.Threads})
}

// checkLoudness makes sure that the volume of the result is what the plan says.
func (c *Converter) checkLoudness(ctx context.Context, pl *plan.Plan, encoded string) error {
	outputs := pl.Leveled()
	if len(outputs) == 0 {
		return nil
	}
	measured, err := c.prober().Loudness(ctx, pl.ResultLoudnessArgs(encoded, outputs))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err == nil {
		err = pl.CheckLoudness(measured)
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrVerify, err)
	}
	return nil
}
