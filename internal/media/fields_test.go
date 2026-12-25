package media

import "testing"

func TestReadFields(t *testing.T) {
	const text = `frame:0    pts:0       pts_time:0
lavfi.idet.single.tff=9.00
lavfi.idet.multiple.current_frame=tff
lavfi.idet.multiple.tff=1.00
lavfi.idet.multiple.bff=0.00
lavfi.idet.multiple.progressive=0.00
lavfi.idet.repeated.neither=1.00
frame:1    pts:40      pts_time:0.04
lavfi.idet.multiple.tff=39.00
lavfi.idet.multiple.bff=37.00
lavfi.idet.multiple.progressive=25.00
lavfi.idet.multiple.undetermined=3.00
lavfi.idet.repeated.neither=20.00
lavfi.idet.repeated.top=7.00
lavfi.idet.repeated.bottom=8.00
`
	if got, want := readFields(text), (Fields{39, 37, 25, 7, 8}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
	if got := readFields(""); got != (Fields{}) {
		t.Errorf("got %+v", got)
	}
}
