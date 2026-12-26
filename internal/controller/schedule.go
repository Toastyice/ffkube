package controller

import (
	"fmt"
	"slices"
	"time"
	_ "time/tzdata" // the image of the operator has no files with time zones

	"github.com/Toastyice/ffkube/api/v1alpha1"
)

// mayStart reports whether the schedule of a library allows a conversion to start now.
// A report always may, because it is quick and somebody waits for it.
func mayStart(spec *v1alpha1.MediaLibrarySpec, now time.Time) (bool, error) {
	if spec.Schedule == nil {
		return true, nil
	}
	zone, err := time.LoadLocation(spec.Schedule.TimeZone)
	if err != nil || zone == time.Local { // the operator's own zone means nothing to the user
		return false, fmt.Errorf("schedule: unknown time zone %q, use a name like Europe/Berlin", spec.Schedule.TimeZone)
	}
	now = now.In(zone)
	return spec.Mode == v1alpha1.ModeReport || slices.ContainsFunc(spec.Schedule.Windows, func(w v1alpha1.TimeWindow) bool {
		return inWindow(&w, now)
	}), nil
}

// inWindow compares what a clock on the wall shows, so a window keeps its times when
// daylight saving time begins or ends.
func inWindow(w *v1alpha1.TimeWindow, now time.Time) bool {
	starts := func(day time.Weekday) bool {
		return len(w.Days) == 0 || slices.Contains(w.Days, v1alpha1.Weekday(day.String()))
	}
	clock := now.Format("15:04") // compares like text, also with 24:00
	if w.Start < w.End {
		return starts(now.Weekday()) && w.Start <= clock && clock < w.End
	}
	yesterday := (now.Weekday() + 6) % 7
	return starts(now.Weekday()) && w.Start <= clock || starts(yesterday) && clock < w.End
}

// nextStart returns when a schedule that is closed now opens again, in its time zone.
func nextStart(spec *v1alpha1.MediaLibrarySpec, now time.Time) time.Time {
	zone, err := time.LoadLocation(spec.Schedule.TimeZone)
	if err != nil {
		return time.Time{}
	}
	at := now.In(zone).Truncate(time.Minute)
	// Trying each minute needs no rules for days, midnight and changes of the clock. Two
	// weeks, because a window can fall into the hour that a change of the clock skips.
	for range 14 * 24 * 60 {
		at = at.Add(time.Minute)
		if slices.ContainsFunc(spec.Schedule.Windows, func(w v1alpha1.TimeWindow) bool { return inWindow(&w, at) }) {
			return at
		}
	}
	return time.Time{}
}
