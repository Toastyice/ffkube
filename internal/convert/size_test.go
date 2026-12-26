package convert

import "testing"

func TestSizeChange(t *testing.T) {
	for _, tc := range []struct {
		before, after int64
		want          string
	}{
		{100, 57, "saved 43%"},
		{1000, 1, "saved 99%"},
		{100, 100, "saved 0%"},
		{0, 100, "saved 0%"}, // unknown
		{1000, 1120, "12% larger"},
		{100, 200, "2.0 times larger"},
		{100, 937, "9.4 times larger"},
	} {
		if got := SizeChange(tc.before, tc.after); got != tc.want {
			t.Errorf("%d to %d: got %q, want %q", tc.before, tc.after, got, tc.want)
		}
	}
}
