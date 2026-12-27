package controller

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/convert"
)

func TestSchedule(t *testing.T) {
	t.Parallel()
	const berlin = "Europe/Berlin"
	night := v1alpha1.TimeWindow{Start: "22:00", End: "06:00"}
	weekend := v1alpha1.TimeWindow{Days: []v1alpha1.Weekday{"Saturday", "Sunday"}, Start: "00:00", End: "24:00"}
	friday := v1alpha1.TimeWindow{Days: []v1alpha1.Weekday{"Friday"}, Start: "22:00", End: "06:00"}
	sunday := v1alpha1.TimeWindow{Days: []v1alpha1.Weekday{"Sunday"}, Start: "20:00", End: "02:00"}
	// Exists on no day on which the clock jumps from 2:00 to 3:00.
	skipped := v1alpha1.TimeWindow{Days: []v1alpha1.Weekday{"Sunday"}, Start: "02:10", End: "02:20"}
	for _, tc := range []struct {
		name    string
		now     string // UTC
		zone    string
		windows []v1alpha1.TimeWindow
		next    string // "" if open now
	}{
		{"before the night", "2026-12-23T20:59:59Z", berlin, []v1alpha1.TimeWindow{night}, "Wednesday 22:00 CET"},
		{"the first second", "2026-12-23T21:00:00Z", berlin, []v1alpha1.TimeWindow{night}, ""},
		{"after midnight", "2026-12-24T04:59:59Z", berlin, []v1alpha1.TimeWindow{night}, ""},
		{"the end is not part of it", "2026-12-24T05:00:00Z", berlin, []v1alpha1.TimeWindow{night}, "Thursday 22:00 CET"},
		{"another zone", "2026-12-23T21:00:00Z", "UTC", []v1alpha1.TimeWindow{night}, "Wednesday 22:00 UTC"},
		{"weekend, last minute", "2026-12-27T22:59:00Z", berlin, []v1alpha1.TimeWindow{weekend}, ""},
		{"weekend over", "2026-12-27T23:00:00Z", berlin, []v1alpha1.TimeWindow{weekend}, "Saturday 00:00 CET"},
		{"night of Friday ends on Saturday", "2026-12-26T04:00:00Z", berlin, []v1alpha1.TimeWindow{friday}, ""},
		{"morning of Friday is not part of it", "2026-12-25T04:00:00Z", berlin, []v1alpha1.TimeWindow{friday}, "Friday 22:00 CET"},
		{"Sunday to Monday", "2026-12-28T00:30:00Z", berlin, []v1alpha1.TimeWindow{sunday}, ""},
		{"one of several", "2026-12-26T12:00:00Z", berlin, []v1alpha1.TimeWindow{night, weekend}, ""},
		{"summer time began", "2026-03-29T03:59:00Z", berlin, []v1alpha1.TimeWindow{night}, ""},
		{"and the end follows the clock", "2026-03-29T04:00:00Z", berlin, []v1alpha1.TimeWindow{night}, "Sunday 22:00 CEST"},
		{"a window that the clock skips once", "2026-03-28T12:00:00Z", berlin, []v1alpha1.TimeWindow{skipped}, "Sunday 02:10 CEST"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now, err := time.Parse(time.RFC3339, tc.now)
			if err != nil {
				t.Fatal(err)
			}
			spec := &v1alpha1.MediaLibrarySpec{Schedule: &v1alpha1.Schedule{TimeZone: tc.zone, Windows: tc.windows}}
			open, err := mayStart(spec, now)
			if err != nil || open != (tc.next == "") {
				t.Fatalf("open %v, %v", open, err)
			}
			if !open {
				if got := nextStart(spec, now).Format("Monday 15:04 MST"); got != tc.next {
					t.Errorf("next start %s, want %s", got, tc.next)
				}
			}
			spec.Mode = v1alpha1.ModeReport
			if open, err := mayStart(spec, now); !open || err != nil {
				t.Errorf("report: %v, %v", open, err)
			}
		})
	}
	for _, zone := range []string{"Europe/Berlim", "Local", "../etc/passwd"} {
		spec := &v1alpha1.MediaLibrarySpec{Schedule: &v1alpha1.Schedule{TimeZone: zone, Windows: []v1alpha1.TimeWindow{night}}}
		if open, err := mayStart(spec, time.Now()); err == nil || open {
			t.Errorf("%s was accepted", zone)
		}
	}
	if open, err := mayStart(&v1alpha1.MediaLibrarySpec{}, time.Now()); !open || err != nil {
		t.Errorf("without a schedule: %v, %v", open, err)
	}
}

func TestMaxConversionsInCluster(t *testing.T) {
	t.Parallel()
	c := startCluster(t, "limit")
	c.must(os.MkdirAll(filepath.Join(c.media, "anime/in"), 0o755))
	c.library("anime", 10)
	key := client.ObjectKey{Namespace: c.ns, Name: "anime"}
	set := func(n int32) error {
		var lib v1alpha1.MediaLibrary
		c.must(c.Get(c.ctx, key, &lib))
		patch := client.MergeFrom(lib.DeepCopy())
		lib.Spec.MaxConversions = n
		return c.Patch(c.ctx, &lib, patch)
	}
	says := func(message string, want bool) {
		t.Helper()
		c.eventually(message, func() (bool, string) {
			var lib v1alpha1.MediaLibrary
			c.must(c.Get(c.ctx, key, &lib))
			r := meta.FindStatusCondition(lib.Status.Conditions, v1alpha1.ConditionReady)
			return r != nil && r.Status == metav1.ConditionTrue && strings.Contains(r.Message, message) == want, fmt.Sprintf("%+v", r)
		})
	}
	if err := set(-1); err == nil {
		t.Error("-1 was accepted")
	}
	c.must(set(1))
	for i := 1; i <= 3; i++ {
		c.file(fmt.Sprintf("anime/in/ep%d.mkv", i), time.Duration(100-i)*time.Hour)
	}
	c.wantPhases("ep1.mkv=Running ep2.mkv=Pending ep3.mkv=Pending")
	says("1 running and maxConversions is 1", true)

	t.Log("the free nodes are for others, also with a lower priority")
	c.file("gameplay/in/game.mp4", time.Hour)
	c.library("gameplay", 0)
	c.wantPhases("ep1.mkv=Running ep2.mkv=Pending ep3.mkv=Pending game.mp4=Running")

	t.Log("the next one starts when the first ends")
	c.end(c.pod("ep1.mkv"), 0, convert.Report{Result: &convert.Result{Action: "converted", Output: "ep1.mkv"}})
	c.wantPhases("ep1.mkv=Succeeded ep2.mkv=Running ep3.mkv=Pending game.mp4=Running")

	t.Log("without the limit, the last one starts, too")
	c.must(set(0))
	c.wantPhases("ep1.mkv=Succeeded ep2.mkv=Running ep3.mkv=Running game.mp4=Running")
	says("maxConversions", false)
}

func TestScheduleInCluster(t *testing.T) {
	t.Parallel()
	c := startCluster(t, "schedule")
	c.must(os.MkdirAll(filepath.Join(c.media, "anime/in"), 0o755))
	c.library("anime", 0)
	key := client.ObjectKey{Namespace: c.ns, Name: "anime"}
	set := func(s *v1alpha1.Schedule) error {
		var lib v1alpha1.MediaLibrary
		c.must(c.Get(c.ctx, key, &lib))
		patch := client.MergeFrom(lib.DeepCopy())
		lib.Spec.Schedule = s
		return c.Patch(c.ctx, &lib, patch)
	}
	ready := func(reason, message string, status metav1.ConditionStatus) {
		t.Helper()
		c.eventually(reason, func() (bool, string) {
			var lib v1alpha1.MediaLibrary
			c.must(c.Get(c.ctx, key, &lib))
			r := meta.FindStatusCondition(lib.Status.Conditions, v1alpha1.ConditionReady)
			return r != nil && r.Reason == reason && r.Status == status && strings.Contains(r.Message, message), fmt.Sprintf("%+v", r)
		})
	}
	only := func(day time.Weekday) *v1alpha1.Schedule {
		return &v1alpha1.Schedule{TimeZone: "UTC", Windows: []v1alpha1.TimeWindow{
			{Days: []v1alpha1.Weekday{v1alpha1.Weekday(day.String())}, Start: "00:00", End: "24:00"}}}
	}

	t.Log("mistakes are refused, or reported if only the operator can see them")
	for _, w := range []v1alpha1.TimeWindow{{Start: "22", End: "06:00"}, {Start: "24:00", End: "06:00"}, {Start: "06:00", End: "06:00"},
		{Start: "06:00", End: "08:00", Days: []v1alpha1.Weekday{"Mon"}}} {
		if err := set(&v1alpha1.Schedule{TimeZone: "UTC", Windows: []v1alpha1.TimeWindow{w}}); err == nil {
			t.Errorf("%+v was accepted", w)
		}
	}
	c.must(set(&v1alpha1.Schedule{TimeZone: "Europe/Berlim", Windows: only(0).Windows}))
	ready("InvalidSchedule", "Europe/Berlim", metav1.ConditionFalse)

	t.Log("outside of the window, files are queued but do not start")
	later := time.Now().UTC().AddDate(0, 0, 3).Weekday()
	c.must(set(only(later)))
	ready("Scanning", "start again "+later.String()+" 00:00 UTC", metav1.ConditionTrue)
	c.file("anime/in/a.mkv", time.Hour)
	c.wantPhases("a.mkv=Pending")
	time.Sleep(5 * minScanInterval)
	if pods := c.pods(); len(pods) != 0 {
		t.Fatalf("%d conversions started", len(pods))
	}

	t.Log("inside of it they start, and go on after its end")
	c.must(set(&v1alpha1.Schedule{TimeZone: "UTC", Windows: []v1alpha1.TimeWindow{{Start: "00:00", End: "24:00"}}}))
	c.pod("a.mkv")
	c.must(set(only(later)))
	ready("Scanning", "start again", metav1.ConditionTrue)
	time.Sleep(5 * minScanInterval)
	if p := c.pod("a.mkv"); !p.DeletionTimestamp.IsZero() {
		t.Error("the running conversion was stopped")
	}
}
