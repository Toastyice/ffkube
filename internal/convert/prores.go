package convert

import (
	"errors"
	"fmt"
	"slices"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/media"
	"github.com/Toastyice/ffkube/internal/plan"
)

// checkProResSize refuses a file before the encoding if even the smallest possible
// result does not fit. That limit is far below the size of a normal video, so most
// files that are too large are only stopped while they are encoded.
func (c *Converter) checkProResSize(pl *plan.Plan, spec *v1alpha1.TranscodeProfileSpec, tracks media.Tracks) error {
	if spec.Video.ProRes == nil || c.ScratchLimit <= 0 {
		return nil
	}
	least, most := pl.ProResSize(spec.Video.ProRes.Profile, tracks)
	if least > c.ScratchLimit {
		return fmt.Errorf("%w: it needs at least %.1f GiB, but resources.scratch in the profile leaves %.1f GiB; %s",
			ErrTooLarge, inGiB(least), inGiB(c.ScratchLimit), enough(most))
	}
	if w := c.proresWarning(pl, spec, tracks); w != "" {
		c.Log.Warn(w)
	}
	return nil
}

// proresWarning is empty if the result fits in any case. It is not for the status of
// a success, where it would no longer be true.
func (c *Converter) proresWarning(pl *plan.Plan, spec *v1alpha1.TranscodeProfileSpec, tracks media.Tracks) string {
	if spec.Video.ProRes == nil || c.ScratchLimit <= 0 {
		return ""
	}
	if _, most := pl.ProResSize(spec.Video.ProRes.Profile, tracks); most > c.ScratchLimit {
		return "the result may be too large for resources.scratch in the profile; " + enough(most)
	}
	return ""
}

// proresHint adds how much would be enough to the error of a result that was too large.
func proresHint(err error, pl *plan.Plan, spec *v1alpha1.TranscodeProfileSpec, tracks media.Tracks) error {
	if spec.Video.ProRes == nil || !errors.Is(err, ErrTooLarge) {
		return err
	}
	_, most := pl.ProResSize(spec.Video.ProRes.Profile, tracks)
	return fmt.Errorf("%w; %s", err, enough(most))
}

// enough names the smallest value for resources.scratch that leaves this much, see
// ScratchGuard.
func enough(bytes int64) string {
	gib := int64(1)
	for ScratchGuard(gib<<30) < bytes {
		gib++
	}
	return fmt.Sprintf("%dGi would be enough for this file", gib)
}

func inGiB(bytes int64) float64 { return float64(bytes) / (1 << 30) }

// checkProResColours compares the notes about colours. Programs for editing trust
// them, and without them they have to guess.
func checkProResColours(want plan.Output, have media.Stream) error {
	if want.Copied() || want.Codec != "prores" {
		return nil
	}
	for _, c := range []struct{ name, before, after string }{
		{"primaries", want.Source.Primaries, have.Primaries},
		{"transfer", want.Source.Transfer, have.Transfer},
		{"matrix", want.Source.Matrix, have.Matrix},
	} {
		if c.before != c.after && !slices.Contains([]string{"", "unknown", "reserved"}, c.before) {
			return fmt.Errorf("colour %s changed from %q to %q", c.name, c.before, c.after)
		}
	}
	return nil
}
