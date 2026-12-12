package civiltime

import "time"

// DayStart returns the first instant of a local date. A clock change can
// skip midnight entirely or cause it to occur twice.
func DayStart(year int, month time.Month, day int, zone *time.Location) time.Time {
	wall := time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	midnight := time.Date(year, month, day, 0, 0, 0, 0, zone)
	_, offset := midnight.Zone()
	start, end := midnight.ZoneBounds()
	local := midnight.Add(time.Duration(offset) * time.Second)
	if local.Before(wall) {
		return end
	}
	if local.After(wall) {
		return start
	}
	if !start.IsZero() && midnight.Sub(start) < 24*time.Hour {
		_, previous := start.Add(-time.Nanosecond).Zone()
		earlier := wall.Add(-time.Duration(previous) * time.Second).In(zone)
		if earlier.Before(start) {
			return earlier
		}
	}
	return midnight
}
