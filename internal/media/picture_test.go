package media

import "testing"

func TestReadPicture(t *testing.T) {
	const first = "frame:0\nlavfi.cropdetect.x1=10\nlavfi.cropdetect.x2=99\nlavfi.cropdetect.y1=20\nlavfi.cropdetect.y2=59\nlavfi.cropdetect.w=80\n"
	for _, tc := range []struct {
		name, text string
		want       Area
	}{
		{"nothing", "", Area{}},
		{"one frame", first, Area{10, 20, 90, 40}},
		{"the last frame counts", first + "frame:1\nlavfi.cropdetect.x1=0\nlavfi.cropdetect.x2=99\nlavfi.cropdetect.y1=20\nlavfi.cropdetect.y2=79\n", Area{0, 20, 100, 60}},
		{"all black", "lavfi.cropdetect.x1=639\nlavfi.cropdetect.x2=0\nlavfi.cropdetect.y1=359\nlavfi.cropdetect.y2=0\n", Area{}},
	} {
		if got := readPicture(tc.text); got != tc.want {
			t.Errorf("%s: got %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

func TestUnion(t *testing.T) {
	a, b := Area{0, 140, 1920, 800}, Area{240, 0, 1440, 1080}
	for _, tc := range []struct{ a, b, want Area }{
		{a, b, Area{0, 0, 1920, 1080}}, {b, a, Area{0, 0, 1920, 1080}}, {a, Area{}, a}, {Area{}, b, b}, {a, a, a},
	} {
		if got := tc.a.Union(tc.b); got != tc.want {
			t.Errorf("%+v and %+v: got %+v", tc.a, tc.b, got)
		}
	}
}
