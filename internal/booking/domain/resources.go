package domain

import (
	"time"

	"github.com/viettechno/vietgara-backend/pkg/baytype"
)

// JobNeed is what a job asks of the garage's resources: how long it takes and
// the type of bay it needs, None when it needs no bay (Release 14.3).
type JobNeed struct {
	DurationMinutes int
	BayType         baytype.Type
}

// Need is what a booking asks of the garage: the length of its interval and the
// type of bay it holds (LLD 12.11, R3, R4).
type Need struct {
	Span time.Duration
	// BayType is the type of the booking's bay, None when it holds none.
	BayType baytype.Type
}

// NeedOf is the need of a booking for jobs, in the order they were named. While
// the garage has an active bay, its interval lasts the larger of one slot and the
// jobs' total duration, rounded up to a whole number of slots (R3), and it holds a
// bay of the type of the first job that needs one (R4). Without resources every
// booking is one slot and holds no bay.
func NeedOf(slotMinutes int, resourcesOn bool, jobs []JobNeed) Need {
	need := Need{Span: time.Duration(slotMinutes) * time.Minute}
	if !resourcesOn || slotMinutes <= 0 {
		return need
	}

	total := 0

	for _, j := range jobs {
		total += j.DurationMinutes

		if need.BayType == baytype.None && j.BayType.IsValid() {
			need.BayType = j.BayType
		}
	}

	if slots := (total + slotMinutes - 1) / slotMinutes; slots > 1 {
		need.Span = time.Duration(slots*slotMinutes) * time.Minute
	}

	return need
}

// Held is a booking that holds a place: it is occupied, in the sense of LLD
// 12.11, and so counts against the capacity, its bay and its technician.
type Held struct {
	ID       string
	StartsAt time.Time
	EndsAt   time.Time
	// BayID and TechnicianID are empty when the booking has none.
	BayID        string
	TechnicianID string
	// JobIDs are the booking's jobs: what a booking that holds no bay needs of the
	// garage is read from them.
	JobIDs []string
	// NeedsBay is the type of bay a booking that holds none needs by its jobs as
	// they are now, None when it needs none. It is set by the use case, which knows
	// the jobs and the garage's bays; the bookings made before the garage had a bay
	// of the type, or before the job needed one, are the ones that need a bay and
	// hold none.
	NeedsBay baytype.Type
}

// Overlaps reports whether the booking overlaps [start, end).
func (h Held) Overlaps(start, end time.Time) bool {
	return h.StartsAt.Before(end) && h.EndsAt.After(start)
}

// BayClash returns a booking that holds the bay over [start, end), if any.
func BayClash(held []Held, bayID string, start, end time.Time) (Held, bool) {
	for _, h := range held {
		if h.BayID == bayID && h.Overlaps(start, end) {
			return h, true
		}
	}

	return Held{}, false
}

// TechnicianClash returns a booking of the technician over [start, end), if any.
func TechnicianClash(held []Held, technicianID string, start, end time.Time) (Held, bool) {
	for _, h := range held {
		if h.TechnicianID == technicianID && h.Overlaps(start, end) {
			return h, true
		}
	}

	return Held{}, false
}

// FreeBays returns the bays among bays of the type that a new booking of the type
// can take over [start, end), in the order given. A bay qualifies when no booking
// holds it over the whole interval and, at every step of the interval (the slots
// being step long), the other bays of the type that are free then are at least as
// many as the bookings that hold no bay but need one of the type, which will take
// a bay (Release 14.3, bookings made before the garage had the bay). The list is
// cut to the bays left over at the busiest step, so that its length is how many
// such bookings still fit. A bay type of None takes every bay and leaves nothing
// for such bookings.
func FreeBays(bays []Bay, held []Held, bayType baytype.Type, start, end time.Time, step time.Duration) []Bay {
	var free []Bay

	for _, b := range bays {
		if bayType != baytype.None && b.Type != bayType {
			continue
		}

		if _, busy := BayClash(held, b.ID, start, end); !busy {
			free = append(free, b)
		}
	}

	if bayType == baytype.None {
		return free
	}

	if step <= 0 {
		step = end.Sub(start)
	}

	var (
		feasible []Bay
		spare    = len(free)
	)

	for _, candidate := range free {
		ok := true

		for at := start; at.Before(end) && ok; at = at.Add(step) {
			until := at.Add(step)
			waiting := waitingAt(held, bayType, at, until)

			ok = freeAt(bays, held, bayType, candidate.ID, at, until) >= waiting
		}

		if ok {
			feasible = append(feasible, candidate)
		}
	}

	for at := start; at.Before(end); at = at.Add(step) {
		until := at.Add(step)
		spare = min(spare, freeAt(bays, held, bayType, "", at, until)-waitingAt(held, bayType, at, until))
	}

	return feasible[:max(0, min(len(feasible), spare))]
}

// waitingAt counts the bookings that hold no bay and need one of the type over
// [start, end).
func waitingAt(held []Held, bayType baytype.Type, start, end time.Time) int {
	n := 0

	for _, h := range held {
		if h.BayID == "" && h.NeedsBay == bayType && h.Overlaps(start, end) {
			n++
		}
	}

	return n
}

// freeAt counts the bays of the type, leaving out the bay except, that no booking
// holds over [start, end).
func freeAt(bays []Bay, held []Held, bayType baytype.Type, except string, start, end time.Time) int {
	n := 0

	for _, b := range bays {
		if b.Type != bayType || b.ID == except {
			continue
		}

		if _, busy := BayClash(held, b.ID, start, end); !busy {
			n++
		}
	}

	return n
}

// BaysOfType counts the bays of the type.
func BaysOfType(bays []Bay, bayType baytype.Type) int {
	n := 0

	for _, b := range bays {
		if b.Type == bayType {
			n++
		}
	}

	return n
}

// BaylessTaken is the most bookings that need no bay and hold none that overlap
// any one slot of [start, end), the slots being step long: the places the
// capacity per slot counts (LLD 12.11). With a step as long as the interval it is
// the count of the bookings that overlap it.
func BaylessTaken(held []Held, start, end time.Time, step time.Duration) int {
	most := 0

	for slot := start; slot.Before(end); slot = slot.Add(step) {
		n := 0

		for _, h := range held {
			if h.BayID == "" && h.NeedsBay == baytype.None && h.Overlaps(slot, slot.Add(step)) {
				n++
			}
		}

		most = max(most, n)
	}

	return most
}
