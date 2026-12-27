package convert

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"slices"

	"github.com/Toastyice/ffkube/internal/media"
	"github.com/Toastyice/ffkube/internal/plan"
)

const (
	PreviewConvert = "convert"
	PreviewMove    = "move"
	PreviewRefuse  = "refuse"
)

// Preview is what Convert would do with a file.
type Preview struct {
	Action string `json:"action"`
	// Reason says why the file would be moved or refused.
	Reason string `json:"reason,omitempty"`
	Output string `json:"output,omitempty"`
	// SourceVideo and OutputVideo look like "h264 2560x1440", or "flac 2ch" without a video.
	SourceVideo string   `json:"sourceVideo,omitempty"`
	OutputVideo string   `json:"outputVideo,omitempty"`
	Dropped     []string `json:"dropped,omitempty"`
	Warnings    []string `json:"warnings,omitempty"`
}

// Preview changes nothing and works on a read-only share. It reads only the
// start of the file, so damage further inside is not found. Only H.265 that is to be
// copied into MP4 or MOV is read completely, see plan.NeedsParameterSets. A file that can
// never be converted is a result here; an error means that it may be retried.
func (c *Converter) Preview(ctx context.Context, req Request) (*Preview, error) {
	var info *media.Info
	var pl *plan.Plan
	err := c.lookTwice(ctx, filepath.Join(req.Folders.Input, req.Source), func() (err error) {
		_, info, pl, err = c.inspect(ctx, req)
		return err
	})
	if err != nil && !Permanent(err) {
		return nil, err
	}
	p := &Preview{}
	if info != nil {
		p.SourceVideo = describe(info)
	}
	if err != nil {
		p.Action, p.Reason = PreviewRefuse, err.Error()
		return p, nil
	}
	p.Output = OutputName(req.Source, pl)
	p.Dropped, p.Warnings = pl.Dropped, pl.Warning
	if pl.Move {
		p.Action, p.Reason, p.OutputVideo = PreviewMove, pl.Reason, p.SourceVideo
		return p, nil
	}
	p.Action = PreviewConvert
	p.OutputVideo = describeOutput(pl)
	if w := c.proresWarning(pl, &req.Profile.Spec, plan.HeaderTracks(info)); w != "" {
		p.Warnings = append(slices.Clone(p.Warnings), w)
	}
	return p, nil
}

func describeOutput(pl *plan.Plan) string {
	if pl.AudioOnly {
		o := pl.Audio()
		return describeAudio(o.Codec, cmp.Or(o.Channels, o.Source.Channels))
	}
	width, height := pl.Width, pl.Height
	if pl.Unchanged { // a note to turn the picture also stays
		width, height = pl.Video().Source.ShownSize()
	}
	return fmt.Sprintf("%s %dx%d", pl.Video().Codec, width, height)
}
