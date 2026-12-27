// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"fmt"
	"time"
)

// Times on the admin's pages are by the server's clock, in its time zone
// (D187), which the variable TZ sets; the API's and the log's stay in UTC.

// clockText says a time of day by the server's clock, such as 20:42.
func clockText(t time.Time) string { return t.Local().Format("15:04") }

// dayText names the day that t falls on by the server's clock, seen from
// now: today, tonight from 18:00, tomorrow, yesterday, a day of the week
// up to six days away, and else a date, with its year if it is another.
func dayText(t, now time.Time) string {
	t, now = t.Local(), now.Local()
	switch n := daysBetween(now, t); {
	case n == 0 && t.Hour() >= 18 && t.After(now):
		return "Tonight"
	case n == 0:
		return "Today"
	case n == 1:
		return "Tomorrow"
	case n == -1:
		return "Yesterday"
	case n > -7 && n < 7:
		return t.Format("Monday")
	}
	if t.Year() != now.Year() {
		return t.Format("Mon 2 Jan 2006")
	}
	return t.Format("Mon 2 Jan")
}

// daysBetween counts the days from a's to b's, each in its own zone.
func daysBetween(a, b time.Time) int {
	day := func(t time.Time) time.Time {
		y, m, d := t.Date()
		return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	}
	return int(day(b).Sub(day(a)) / (24 * time.Hour))
}

// lengthText says how long something lasts, to the minute: "35 min",
// "1 h", "2 h 25 min".
func lengthText(d time.Duration) string {
	n := int(d.Round(time.Minute) / time.Minute)
	switch h, m := n/60, n%60; {
	case h == 0:
		return fmt.Sprintf("%d min", m)
	case m == 0:
		return fmt.Sprintf("%d h", h)
	default:
		return fmt.Sprintf("%d h %d min", h, m)
	}
}

// soonText says how long from now t is: "in 18 minutes", "in 3 hours".
func soonText(t, now time.Time) string {
	switch d := t.Sub(now); {
	case d < time.Minute:
		return "now"
	case d < 90*time.Minute:
		n := int(d.Round(time.Minute) / time.Minute)
		return fmt.Sprintf("in %d %s", n, plural(n, "minute"))
	case d < 36*time.Hour:
		n := int(d.Round(time.Hour) / time.Hour)
		return fmt.Sprintf("in %d %s", n, plural(n, "hour"))
	default:
		n := daysBetween(now.Local(), t.Local())
		return fmt.Sprintf("in %d %s", n, plural(n, "day"))
	}
}

// zoneText names the server's time zone and how far it is from UTC, such
// as "Europe/London (UTC+1)".
func zoneText(now time.Time) string {
	short, offset := now.Local().Zone()
	name := now.Local().Location().String()
	if name == "Local" || name == "" {
		name = short
	}
	if offset == 0 {
		if name == "UTC" {
			return name
		}
		return name + " (UTC)"
	}
	sign := "+"
	if offset < 0 {
		sign, offset = "−", -offset
	}
	at := fmt.Sprintf("UTC%s%d", sign, offset/3600)
	if m := offset % 3600 / 60; m != 0 {
		at += fmt.Sprintf(":%02d", m)
	}
	return name + " (" + at + ")"
}
