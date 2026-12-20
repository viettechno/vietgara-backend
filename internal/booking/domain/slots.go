package domain

import (
	"time"
)

// Slot is one start a garage offers (FR-BKG-02): the interval of a booking
// that starts there.
type Slot struct {
	StartsAt time.Time
	EndsAt   time.Time
}

// SlotQuery says which slots to compute. Slots are never stored: they follow
// from the settings, in the garage's time zone, each time they are read.
type SlotQuery struct {
	Settings Settings
	Location *time.Location
	Blocked  []BlockedPeriod
	// From is the first local day and To the day after the last one, both
	// "YYYY-MM-DD" dates read in Location.
	From time.Time
	To   time.Time
	Now  time.Time
	// Span is how long a booking lasts, so how much of a range a start needs; zero
	// is one slot of Settings.SlotMinutes. Starts are still every slot_minutes
	// (Release 14.3, LLD 12.11, R3).
	Span time.Duration
	// Customer applies what binds a customer and not staff: the minimum lead
	// time and the maximum advance (LLD 12.3, D11).
	Customer bool
}

// Slots lists the starts of the query, earliest first. For each local day it
// takes the ranges of the weekday and cuts each into starts every
// slot_minutes, keeping a start only when its whole interval (one slot, or the
// query's Span) fits in the range. It drops the starts already past (before now, for a customer before now plus the
// lead time), those beyond the maximum advance (customers only) and those that
// overlap a blocked period.
func Slots(q SlotQuery) []Slot {
	var (
		out      []Slot
		slotSpan = time.Duration(q.Settings.SlotMinutes) * time.Minute
		span     = slotSpan
		earliest = q.Now
		latest   time.Time
	)

	if q.Span > span {
		span = q.Span
	}

	spanMinutes := int(span / time.Minute)

	if q.Customer {
		earliest = q.Now.Add(time.Duration(q.Settings.MinLeadMinutes) * time.Minute)
		latest = q.Now.AddDate(0, 0, q.Settings.MaxAdvanceDays)
	}

	for day := q.From; day.Before(q.To); day = nextLocalDay(day) {
		for _, r := range q.Settings.WorkingHours[day.Weekday()] {
			for start := r.Start; start+spanMinutes <= r.End; start += q.Settings.SlotMinutes {
				startsAt := atMinute(day, start)
				endsAt := startsAt.Add(span)

				if startsAt.Before(earliest) || (q.Customer && startsAt.After(latest)) || blockedBy(q.Blocked, startsAt, endsAt) {
					continue
				}

				out = append(out, Slot{StartsAt: startsAt, EndsAt: endsAt})
			}
		}
	}

	return out
}

func blockedBy(blocked []BlockedPeriod, start, end time.Time) bool {
	for _, p := range blocked {
		if p.Overlaps(start, end) {
			return true
		}
	}

	return false
}

// nextLocalDay is midnight of the day after day, in day's location.
func nextLocalDay(day time.Time) time.Time {
	return time.Date(day.Year(), day.Month(), day.Day()+1, 0, 0, 0, 0, day.Location())
}

// atMinute is the instant minutes after local midnight of day.
func atMinute(day time.Time, minutes int) time.Time {
	return time.Date(day.Year(), day.Month(), day.Day(), 0, minutes, 0, 0, day.Location())
}

// LocalDay returns midnight of the local day of t in loc.
func LocalDay(t time.Time, loc *time.Location) time.Time {
	y, m, d := t.In(loc).Date()

	return time.Date(y, m, d, 0, 0, 0, 0, loc)
}

// FitsWorkingHours reports whether the interval [start, end) lies inside one
// range of its local day's working hours. A booking that no longer fits after
// the hours changed shows a warning on the calendar (LLD 12.3).
func FitsWorkingHours(h WorkingHours, loc *time.Location, start, end time.Time) bool {
	day := LocalDay(start, loc)
	startMin := int(start.Sub(day) / time.Minute)
	endMin := int(end.Sub(day) / time.Minute)

	for _, r := range h[day.Weekday()] {
		if startMin >= r.Start && endMin <= r.End {
			return true
		}
	}

	return false
}
