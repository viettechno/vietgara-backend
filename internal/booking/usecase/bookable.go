package usecase

import (
	"context"
	"time"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
	"github.com/viettechno/vietgara-backend/pkg/baytype"
)

// BookableJob is an active job a booking can name (LLD 12.7, D12).
type BookableJob struct {
	ID              string
	Name            string
	Category        string
	DurationMinutes int
	// LaborPrice is nil unless the garage shows reference prices.
	LaborPrice *int64
	// BayType is the type of bay the job needs, None when it needs none. Only the
	// staff list sets it; the public page does not show it.
	BayType baytype.Type
}

// ListBookableJobs lists the active jobs a booking can name, by name: the staff
// booking form and the public page read the same list. A labor price is on a job
// only while the garage has switched on reference prices (D12), whoever asks, so
// that creating a booking needs no quote permission. The staff list also says the
// type of bay each job needs (Release 14.3), so that a client without the
// catalogue permission can tell what a booking asks of the garage.
func (uc *UseCase) ListBookableJobs(ctx context.Context, garageID string) ([]BookableJob, error) {
	settings, err := uc.repo.GetSettings(ctx, garageID)
	if err != nil {
		return nil, toAppError("list bookable jobs", err)
	}

	return uc.bookableJobs(ctx, garageID, settings, true)
}

func (uc *UseCase) bookableJobs(ctx context.Context, garageID string, settings domain.Settings, withBayType bool) ([]BookableJob, error) {
	jobs, err := uc.jobs.Active(ctx, garageID)
	if err != nil {
		return nil, toAppError("list bookable jobs", err)
	}

	out := make([]BookableJob, len(jobs))

	for i, j := range jobs {
		out[i] = BookableJob{ID: j.ID, Name: j.Name, Category: j.Category, DurationMinutes: j.DurationMinutes}
		if withBayType {
			out[i].BayType = j.BayType
		}

		if settings.ShowReferencePrices {
			price := j.LaborPrice
			out[i].LaborPrice = &price
		}
	}

	return out, nil
}

// Notice is what Notification needs to write to the contact of a booking and to
// link to its manage page (LLD 12.8): the e-mail events carry identifiers only.
type Notice struct {
	BookingID    string
	CustomerID   string
	ContactName  string
	ContactEmail string
	Locale       string
	VehiclePlate string
	Status       domain.Status
	StartsAt     time.Time
	Timezone     string
	JobNames     []string
	// ManageToken opens the booking on /b/m#<token>.
	ManageToken string
}

// Notice reads the booking for an e-mail. It runs in the garage's transaction.
func (uc *UseCase) Notice(ctx context.Context, garageID, bookingID string) (Notice, error) {
	b, err := uc.find(ctx, garageID, bookingID, false)
	if err != nil {
		return Notice{}, err
	}

	tz, err := uc.garages.Timezone(ctx, garageID)
	if err != nil {
		return Notice{}, toAppError("read booking notice", err)
	}

	names, err := uc.jobNames(ctx, garageID, b.JobIDs)
	if err != nil {
		return Notice{}, err
	}

	token, err := domain.ManageToken(uc.manageKey, b.ID)
	if err != nil {
		return Notice{}, toAppError("make manage token", err)
	}

	n := Notice{
		BookingID: b.ID, ContactName: b.ContactName, Locale: b.Locale, VehiclePlate: b.VehiclePlate, Status: b.Status,
		StartsAt: b.StartsAt, Timezone: tz, JobNames: names, ManageToken: token,
	}

	if b.CustomerID != nil {
		n.CustomerID = *b.CustomerID
	}

	if b.ContactEmail != nil {
		n.ContactEmail = *b.ContactEmail
	}

	return n, nil
}

// jobNames names the booking's jobs, in the order of the booking.
func (uc *UseCase) jobNames(ctx context.Context, garageID string, ids []string) ([]string, error) {
	jobs, err := uc.jobs.Named(ctx, garageID, ids)
	if err != nil {
		return nil, toAppError("name booking jobs", err)
	}

	names := make([]string, len(jobs))
	for i, j := range jobs {
		names[i] = j.Name
	}

	return names, nil
}

// Exists reports whether the garage has the booking, for the file registry before
// it stores a photo of it.
func (uc *UseCase) Exists(ctx context.Context, garageID, bookingID string) (bool, error) {
	_, err := uc.find(ctx, garageID, bookingID, false)
	if appErr, ok := apperror.As(err); ok && appErr.Code == apperror.CodeNotFound {
		return false, nil
	}

	return err == nil, err
}
