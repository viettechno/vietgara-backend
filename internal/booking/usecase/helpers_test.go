package usecase_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
	"github.com/viettechno/vietgara-backend/internal/booking/usecase"
	"github.com/viettechno/vietgara-backend/internal/mocks"
	"github.com/viettechno/vietgara-backend/internal/platform/audit"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
)

const (
	garageID   = "11111111-1111-1111-1111-111111111111"
	bookingID  = "22222222-2222-2222-2222-222222222222"
	periodID   = "33333333-3333-3333-3333-333333333333"
	customerID = "44444444-4444-4444-4444-444444444444"
	vehicleID  = "55555555-5555-5555-5555-555555555555"
	jobID      = "66666666-6666-6666-6666-666666666666"
	actorID    = "77777777-7777-7777-7777-777777777777"
	zoneName   = "Asia/Ho_Chi_Minh"
)

var manageKey = []byte("0123456789abcdef0123456789abcdef")

var (
	errBoom = errors.New("boom")
	hcm     = time.FixedZone("ICT", 7*3600)
	// now is 10:00 on Wednesday 2026-12-02 in Ho Chi Minh City.
	now = time.Date(2026, time.December, 2, 3, 0, 0, 0, time.UTC)
)

// at is a local time of the garage on 2026-12-02 plus days.
func at(days, hour, minute int) time.Time {
	return time.Date(2026, time.December, 2+days, hour, minute, 0, 0, hcm)
}

type deps struct {
	Repo      *mocks.MockBookingRepository
	Garages   *mocks.MockBookingGarageReader
	Customers *mocks.MockBookingCustomers
	Jobs      *mocks.MockBookingJobs
	Audit     *mocks.MockBookingAuditLogger
	Events    *mocks.MockBookingEventPublisher
	Photos    *mocks.MockBookingPhotos
	Documents *mocks.MockBookingDocumentCreator
	Visits    *mocks.MockBookingVisitStatusReader
	Staff     *mocks.MockBookingTechnicians
	// bays are the garage's active bays: none unless a test sets them (Release
	// 14.3).
	bays []domain.Bay
	// bayErr fails the read of the bays.
	bayErr error
}

// readsBays makes the garage read its bays from d.bays.
func (d *deps) readsBays() {
	d.Repo.EXPECT().ActiveBays(mock.Anything, garageID, mock.Anything).
		RunAndReturn(func(context.Context, string, bool) ([]domain.Bay, error) { return d.bays, d.bayErr }).Maybe()
}

func newUseCase(t *testing.T) (*usecase.UseCase, *deps) {
	t.Helper()

	uc, d := newUseCaseStrictEvents(t)

	// A change publishes an event: most tests do not care.
	d.Events.EXPECT().Publish(mock.Anything, mock.Anything, garageID, mock.Anything, mock.Anything).Return(nil).Maybe()

	return uc, d
}

// newUseCaseStrictEvents is newUseCase for a test that says which events are
// published: it expects none until the test does.
func newUseCaseStrictEvents(t *testing.T) (*usecase.UseCase, *deps) {
	t.Helper()

	d := &deps{
		Repo: mocks.NewMockBookingRepository(t), Garages: mocks.NewMockBookingGarageReader(t),
		Customers: mocks.NewMockBookingCustomers(t), Jobs: mocks.NewMockBookingJobs(t), Audit: mocks.NewMockBookingAuditLogger(t),
		Events: mocks.NewMockBookingEventPublisher(t), Photos: mocks.NewMockBookingPhotos(t),
		Documents: mocks.NewMockBookingDocumentCreator(t), Visits: mocks.NewMockBookingVisitStatusReader(t),
		Staff: mocks.NewMockBookingTechnicians(t),
	}
	d.readsBays()

	// Reading a booking looks up its customer's state: most tests do not care.
	d.Customers.EXPECT().InactiveIDs(mock.Anything, garageID, mock.Anything).Return(map[string]bool{}, nil).Maybe()
	d.Photos.EXPECT().IDs(mock.Anything, garageID, mock.Anything).Return(nil, nil).Maybe()

	uc := usecase.New(usecase.Deps{
		Repo: d.Repo, Garages: d.Garages, Customers: d.Customers, Jobs: d.Jobs, Audit: d.Audit, Events: d.Events, Photos: d.Photos,
		Documents: d.Documents, Visits: d.Visits, Technicians: d.Staff, ManageKey: manageKey, ContactKey: contactKey, Now: func() time.Time { return now },
	})

	return uc, d
}

// shop is Monday to Saturday 08:00 to 12:00 and 13:30 to 17:30, slots of an
// hour, two places each.
func shop() domain.Settings {
	s := domain.DefaultSettings(garageID)
	day := []domain.TimeRange{{Start: 8 * 60, End: 12 * 60}, {Start: 13*60 + 30, End: 17*60 + 30}}
	s.WorkingHours = domain.WorkingHours{
		time.Monday: day, time.Tuesday: day, time.Wednesday: day, time.Thursday: day, time.Friday: day, time.Saturday: day,
	}

	return s
}

// timezone makes the garage report its zone.
func (d *deps) timezone(name string) {
	d.Garages.EXPECT().Timezone(mock.Anything, garageID).Return(name, nil)
}

// settings makes the garage have s.
func (d *deps) settings(s domain.Settings) {
	d.Repo.EXPECT().GetSettings(mock.Anything, garageID).Return(s, nil)
}

// audited expects one audit entry of the action.
func (d *deps) audited(action string) {
	d.Audit.EXPECT().Record(mock.Anything, mock.MatchedBy(func(e audit.Entry) bool { return e.Action == action && e.GarageID == garageID })).Return(nil)
}

// asApp returns err as an API error, failing the test when it is none.
func asApp(t *testing.T, err error) *apperror.AppError {
	t.Helper()

	var appErr *apperror.AppError

	require.ErrorAs(t, err, &appErr)

	return appErr
}

// requireApp checks the code, and the reason when one is named.
func requireApp(t *testing.T, err error, code apperror.Code, reason string) {
	t.Helper()

	appErr := asApp(t, err)
	require.Equal(t, code, appErr.Code)

	if reason != "" {
		require.Equal(t, reason, appErr.ReasonOrDefault())
	}
}

func requireField(t *testing.T, err error, field string) {
	t.Helper()

	requireApp(t, err, apperror.CodeInvalidArgument, apperror.ReasonValidation)

	appErr := asApp(t, err)
	require.NotEmpty(t, appErr.Details)
	require.Equal(t, field, appErr.Details[0].Field)
}

// is matches an instant whatever its location: the use case reads the zone by
// name, so a time it passes on is not deeply equal to one built here.
func is(want time.Time) any {
	return mock.MatchedBy(func(got time.Time) bool { return got.Equal(want) })
}

// held is n bookings with no bay that overlap any slot: the places taken.
func held(n int) []domain.Held {
	out := make([]domain.Held, n)
	for i := range out {
		out[i] = domain.Held{
			ID: fmt.Sprintf("00000000-0000-0000-0000-%012d", i+1), StartsAt: time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC),
			EndsAt: time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC),
		}
	}

	return out
}
