package convert

import "fmt"

// SizeChange compares two sizes for people: "saved 43%", "12% larger" or "4.2 times
// larger". A lossless result is often many times larger than its source, and nobody
// understands "saved -320%".
func SizeChange(before, after int64) string {
	saved := percentSaved(before, after)
	switch {
	case saved <= -100:
		return fmt.Sprintf("%.1f times larger", float64(after)/float64(before))
	case saved < 0:
		return fmt.Sprintf("%.0f%% larger", -saved)
	}
	return fmt.Sprintf("saved %d%%", int(saved))
}
