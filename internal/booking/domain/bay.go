package domain

import (
	"strings"
	"time"
	"unicode/utf8"

	"github.com/viettechno/vietgara-backend/pkg/baytype"
)

// Limits of a bay (Release 14.3).
const (
	MaxBayNameLength = 60
	MaxBaySortOrder  = 1000
	// MaxBayInUseListed is how many of its bookings the refusal to deactivate a
	// bay in use lists (R6).
	MaxBayInUseListed = 20
)

// Bay is a service bay of a garage (Release 14.3, LLD 12.11): a lift, a paint
// booth and so on. A booking holds one bay of the type its jobs need.
type Bay struct {
	ID       string
	GarageID string
	Name     string
	Type     baytype.Type
	IsActive bool
	// SortOrder says which bay of a type a booking is given first: lower first,
	// then by name.
	SortOrder int
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Normalize trims the name and checks the bay's fields.
func (b *Bay) Normalize() error {
	b.Name = strings.TrimSpace(b.Name)

	switch {
	case b.Name == "":
		return required("bay.name", "name is required")
	case utf8.RuneCountInString(b.Name) > MaxBayNameLength:
		return tooLong("bay.name", MaxBayNameLength)
	case !b.Type.IsValid():
		return invalid("bay.type", "type is lift, alignment, wash, paint_booth or inspection")
	case b.SortOrder < 0 || b.SortOrder > MaxBaySortOrder:
		return invalid("bay.sortOrder", "sortOrder is from 0 to 1000")
	}

	return nil
}
