package convert

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/Toastyice/ffkube/internal/media"
	"github.com/Toastyice/ffkube/internal/plan"
)

func describeAudio(codec string, channels int) string { return fmt.Sprintf("%s %dch", codec, channels) }

// writePictureTag prepares the cover for a format that stores it as a tag.
func (c *Converter) writePictureTag(ctx context.Context, src string, s media.Stream, dir string) (string, error) {
	picture, tags := filepath.Join(dir, "cover"), filepath.Join(dir, "cover.txt")
	if _, err := c.runFFmpeg(ctx, StageEncoding, plan.PictureArgs(src, s, picture), media.Track{}, math.MaxInt64); err != nil {
		return "", fmt.Errorf("read the cover: %w", err)
	}
	data, err := os.ReadFile(picture)
	if err != nil {
		return "", err
	}
	return tags, os.WriteFile(tags, plan.PictureTagFile(s, data), 0o600)
}

// lostInAudio says what the result does not have, although ffmpeg reported no problem. The
// music is complete, so this is no reason to refuse the file.
func lostInAudio(pl *plan.Plan, source, result *media.Info) []string {
	var warnings []string
	if lost := pl.LostTags(result); len(lost) > 0 {
		warnings = append(warnings, fmt.Sprintf("the new format cannot store %d tags: %.200s", len(lost), strings.Join(lost, ", ")))
	}
	if n := source.Chapters - result.Chapters; n > 0 && result.Chapters > 0 { // else the plan has said so
		warnings = append(warnings, fmt.Sprintf("%d of %d chapters were lost", n, source.Chapters))
	}
	return warnings
}
