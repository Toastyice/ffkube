package convert

import (
	"fmt"
	"os"

	"github.com/Toastyice/ffkube/internal/media"
	"github.com/Toastyice/ffkube/internal/plan"
)

// hiddenPicture means that a part of the picture was cut off with the black bars. The area
// has all of it.
type hiddenPicture struct{ area media.Area }

func (h *hiddenPicture) Error() string {
	return fmt.Sprintf("the black bars are not black all the time: at some moments the picture has %dx%d", h.area.Width, h.area.Height)
}

// checkBars reads what ffmpeg wrote because of plan.WatchBars. It creates all the files at the
// start, so without one nobody has watched.
func checkBars(pl *plan.Plan, prefix string) error {
	if !pl.Cropped {
		return nil
	}
	printed := map[string]string{}
	for _, side := range plan.Sides {
		data, err := os.ReadFile(prefix + side)
		if err != nil {
			return fmt.Errorf("read what is in the black bars: %w", err)
		}
		printed[side] = string(data)
	}
	area, found, err := pl.HiddenPicture(printed)
	if err != nil {
		return err
	} else if found {
		return &hiddenPicture{area}
	}
	return nil
}
