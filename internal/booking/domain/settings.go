// Package domain contains the pure business types of the Booking module (HLD
// module #19): the booking settings and holidays of a garage, the slots
// computed from them, and the bookings with their states (FR-BKG-01, 02, 05).
package domain

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Bounds of the settings (Database Design 11.2).
const (
	MinSlotMinutes  = 15
	MaxSlotMinutes  = 240
	MinCapacity     = 1
	MaxCapacity     = 50
	MaxLeadMinutes  = 10080
	MinAdvanceDays  = 1
	MaxAdvanceDays  = 180
	MaxCancelWindow = 10080
	MaxRangesPerDay = 6
	minutesPerDay   = 24 * 60
)

var (
	slugPattern = regexp.MustCompile(`^[a-z0-9-]{3,60}$`)

	errStoredWeekday = errors.New("working hours: the weekday is not 1 to 7")
)

// TimeRange is a span of one local day, in minutes since midnight. End is
// after Start and at most 24:00 (1440).
type TimeRange struct {
	Start int
	End   int
}

// WorkingHours maps a weekday to its ranges, ascending and not overlapping.
// A weekday with no range is closed.
type WorkingHours map[time.Weekday][]TimeRange

// Settings are a garage's booking rules (FR-BKG-01).
type Settings struct {
	GarageID string
	// Enabled switches the public page on (Release 14.1); staff book by hand
	// whatever it says.
	Enabled bool
	// Slug is the public page address, lower-case; empty means none.
	Slug                string
	WorkingHours        WorkingHours
	SlotMinutes         int
	CapacityPerSlot     int
	MinLeadMinutes      int
	MaxAdvanceDays      int
	CancelWindowMinutes int
	AutoConfirm         bool
	ManualAfterNoShows  bool
	// ShowReferencePrices shows each job's labor price on the public page, as a
	// reference (Release 14.1, D12); off by default.
	ShowReferencePrices bool
}

// ValidSlug reports whether s is a valid page address: 3 to 60 characters of a-z,
// 0-9 and "-", lower case.
func ValidSlug(s string) bool { return slugPattern.MatchString(s) }

// CancelWindow is how long before its start a customer can no longer move or
// cancel a booking (LLD 12.5).
func (s Settings) CancelWindow() time.Duration {
	return time.Duration(s.CancelWindowMinutes) * time.Minute
}

// DefaultSettings are the rules of a garage that never saved any: booking off,
// no working hours.
func DefaultSettings(garageID string) Settings {
	return Settings{
		GarageID: garageID, WorkingHours: WorkingHours{}, SlotMinutes: 60, CapacityPerSlot: 2,
		MinLeadMinutes: 120, MaxAdvanceDays: 30, CancelWindowMinutes: 120,
	}
}

// Normalize returns the settings cleaned (the slug lower-cased, the ranges
// sorted) or the first rule they break.
func (s Settings) Normalize() (Settings, error) {
	s.Slug = strings.ToLower(strings.TrimSpace(s.Slug))
	if s.Slug != "" && !slugPattern.MatchString(s.Slug) {
		return Settings{}, invalid("settings.slug", "slug is 3 to 60 characters of a-z, 0-9 and -")
	}

	hours, err := s.WorkingHours.normalize()
	if err != nil {
		return Settings{}, err
	}

	s.WorkingHours = hours

	if err := s.checkLimits(); err != nil {
		return Settings{}, err
	}

	return s, nil
}

// checkLimits refuses a count outside its bounds (Database Design 11.2).
func (s Settings) checkLimits() error {
	switch {
	case s.SlotMinutes < MinSlotMinutes || s.SlotMinutes > MaxSlotMinutes:
		return invalid("settings.slotMinutes", "slotMinutes is from 15 to 240")
	case s.CapacityPerSlot < MinCapacity || s.CapacityPerSlot > MaxCapacity:
		return invalid("settings.capacityPerSlot", "capacityPerSlot is from 1 to 50")
	case s.MinLeadMinutes < 0 || s.MinLeadMinutes > MaxLeadMinutes:
		return invalid("settings.minLeadMinutes", "minLeadMinutes is from 0 to 10080")
	case s.MaxAdvanceDays < MinAdvanceDays || s.MaxAdvanceDays > MaxAdvanceDays:
		return invalid("settings.maxAdvanceDays", "maxAdvanceDays is from 1 to 180")
	case s.CancelWindowMinutes < 0 || s.CancelWindowMinutes > MaxCancelWindow:
		return invalid("settings.cancelWindowMinutes", "cancelWindowMinutes is from 0 to 10080")
	}

	return nil
}

func (h WorkingHours) normalize() (WorkingHours, error) {
	out := WorkingHours{}

	for day, ranges := range h {
		if len(ranges) == 0 {
			continue
		}

		if len(ranges) > MaxRangesPerDay {
			return nil, invalid("settings.workingHours", fmt.Sprintf("a day has at most %d ranges", MaxRangesPerDay))
		}

		sorted := slices.Clone(ranges)
		sort.Slice(sorted, func(i, j int) bool { return sorted[i].Start < sorted[j].Start })

		for i, r := range sorted {
			if r.Start < 0 || r.Start >= minutesPerDay || r.End <= r.Start || r.End > minutesPerDay {
				return nil, invalid("settings.workingHours", "a range starts from 00:00 and ends after its start, at most 24:00")
			}

			if i > 0 && r.Start < sorted[i-1].End {
				return nil, invalid("settings.workingHours", "the ranges of a day may not overlap")
			}
		}

		out[day] = sorted
	}

	return out, nil
}

// ParseClock reads "HH:MM" (or "24:00") as minutes since midnight.
func ParseClock(v string) (int, error) {
	hour, minute, ok := strings.Cut(strings.TrimSpace(v), ":")
	if !ok || len(hour) != 2 || len(minute) != 2 || !isDigits(hour) || !isDigits(minute) {
		return 0, invalid("settings.workingHours", "a time is HH:MM")
	}

	h, _ := strconv.Atoi(hour)   // two digits, checked above
	m, _ := strconv.Atoi(minute) // two digits, checked above

	if h > 24 || m > 59 || (h == 24 && m != 0) {
		return 0, invalid("settings.workingHours", "a time is HH:MM from 00:00 to 24:00")
	}

	return h*60 + m, nil
}

// FormatClock writes minutes since midnight as "HH:MM".
func FormatClock(minutes int) string {
	return fmt.Sprintf("%02d:%02d", minutes/60, minutes%60)
}

// storedRange is the JSON form of a range in booking_settings.working_hours.
type storedRange struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

// MarshalJSON writes the hours as {"1": [{"start": "08:00", "end": "12:00"}]},
// the weekday in ISO form (1 Monday to 7 Sunday).
func (h WorkingHours) MarshalJSON() ([]byte, error) {
	out := make(map[string][]storedRange, len(h))

	for day, ranges := range h {
		for _, r := range ranges {
			out[strconv.Itoa(isoWeekday(day))] = append(out[strconv.Itoa(isoWeekday(day))],
				storedRange{Start: FormatClock(r.Start), End: FormatClock(r.End)})
		}
	}

	return json.Marshal(out)
}

// UnmarshalJSON reads what MarshalJSON writes.
func (h *WorkingHours) UnmarshalJSON(data []byte) error {
	var stored map[string][]storedRange
	if err := json.Unmarshal(data, &stored); err != nil {
		return err
	}

	out := WorkingHours{}

	for key, ranges := range stored {
		iso, err := strconv.Atoi(key)
		if err != nil || iso < 1 || iso > 7 {
			return fmt.Errorf("%w: %q", errStoredWeekday, key)
		}

		for _, r := range ranges {
			start, err := ParseClock(r.Start)
			if err != nil {
				return err
			}

			end, err := ParseClock(r.End)
			if err != nil {
				return err
			}

			day := fromISOWeekday(iso)
			out[day] = append(out[day], TimeRange{Start: start, End: end})
		}
	}

	*h = out

	return nil
}

// ISOWeekday numbers a weekday from 1 (Monday) to 7 (Sunday).
func ISOWeekday(d time.Weekday) int { return isoWeekday(d) }

func isoWeekday(d time.Weekday) int {
	if d == time.Sunday {
		return 7
	}

	return int(d)
}

// FromISOWeekday is the inverse of ISOWeekday.
func FromISOWeekday(iso int) time.Weekday { return fromISOWeekday(iso) }

func fromISOWeekday(iso int) time.Weekday {
	if iso == 7 {
		return time.Sunday
	}

	return time.Weekday(iso)
}

// isDigits reports whether s is made of ASCII digits only (Atoi also takes a sign).
func isDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}

	return s != ""
}
