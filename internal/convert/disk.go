package convert

import (
	"errors"
	"fmt"
	"io/fs"
	"math"
	"path/filepath"
)

// ErrTooLarge means the result does not fit on the local disk that it may use.
// Another try would write just as much.
var ErrTooLarge = errors.New("the result is too large for the local disk")

// ScratchGuard is where the converter stops, for a volume of this size. Kubernetes
// would remove the pod at the full size, which looks like a problem of the node: the
// same file would then be encoded again for every retry. The difference is for what
// ffmpeg writes between two reports, and for the index at the end.
func ScratchGuard(volume int64) int64 { return volume - volume/20 }

// room is how many bytes a new file in the scratch folder may have.
func (c *Converter) room(scratch string) (int64, error) {
	if c.ScratchLimit <= 0 {
		return math.MaxInt64, nil
	}
	room := c.ScratchLimit
	err := filepath.WalkDir(scratch, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		fi, err := d.Info()
		if err == nil {
			room -= fi.Size()
		}
		return err
	})
	return room, err
}

func (c *Converter) tooLarge() error {
	return fmt.Errorf("%w: it needs more than %.2f GiB; if the workers have more, raise resources.scratch in the profile",
		ErrTooLarge, float64(c.ScratchLimit)/(1<<30))
}
