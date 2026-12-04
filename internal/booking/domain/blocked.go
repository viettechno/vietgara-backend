package domain

import (
	"strings"
	"time"
	"unicode/utf8"
)

// MaxBlockedReasonLength bounds the reason of a blocked period.
const MaxBlockedReasonLength = 200

// BlockedPeriod is a holiday or closure: no slot overlapping it is offered
// (FR-BKG-01).
type BlockedPeriod struct {
	ID        string
	GarageID  string
	StartsAt  time.Time
	EndsAt    time.Time
	Reason    string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Normalize trims the reason and checks the period: it ends after it starts.
func (p *BlockedPeriod) Normalize() error {
	p.Reason = strings.TrimSpace(p.Reason)

	switch {
	case p.StartsAt.IsZero():
		return required("period.startsAt", "startsAt is required")
	case p.EndsAt.IsZero():
		return required("period.endsAt", "endsAt is required")
	case !p.EndsAt.After(p.StartsAt):
		return invalid("period.endsAt", "endsAt must be after startsAt")
	case utf8.RuneCountInString(p.Reason) > MaxBlockedReasonLength:
		return tooLong("period.reason", MaxBlockedReasonLength)
	}

	return nil
}

// Overlaps reports whether the period overlaps [start, end).
func (p BlockedPeriod) Overlaps(start, end time.Time) bool {
	return start.Before(p.EndsAt) && end.After(p.StartsAt)
}
