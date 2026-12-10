package repository_test

import (
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
	"github.com/viettechno/vietgara-backend/internal/booking/repository"
	"github.com/viettechno/vietgara-backend/internal/platform/db/dbtest"
)

var (
	errBoom = errors.New("boom")
	now     = time.Date(2026, 12, 2, 3, 0, 0, 0, time.UTC)
	start   = time.Date(2026, 12, 3, 3, 0, 0, 0, time.UTC)
)

const (
	garageID  = "g-1"
	bookingID = "b-1"
	periodID  = "p-1"
)

func repo() *repository.PostgresRepository { return repository.NewPostgresRepository(nil) }

func TestGetSettings(t *testing.T) {
	t.Parallel()

	t.Run("none saved gives the defaults", func(t *testing.T) {
		t.Parallel()

		tx := dbtest.New(t).ExpectQueryRow("FROM booking_settings", dbtest.ErrRow(pgx.ErrNoRows))
		s, err := repo().GetSettings(tx.Context(t.Context()), garageID)
		require.NoError(t, err)
		require.Equal(t, domain.DefaultSettings(garageID), s)
	})

	t.Run("reads the saved ones", func(t *testing.T) {
		t.Parallel()

		hours := []byte(`{"1":[{"start":"08:00","end":"12:00"}]}`)
		tx := dbtest.New(t).ExpectQueryRow("FROM booking_settings", dbtest.Row(true, new("qa-gara"), hours, 90, 3, 30, 60, 15, true, true, true))
		s, err := repo().GetSettings(tx.Context(t.Context()), garageID)
		require.NoError(t, err)
		require.Equal(t, domain.Settings{
			GarageID: garageID, Enabled: true, Slug: "qa-gara", WorkingHours: domain.WorkingHours{time.Monday: {{Start: 480, End: 720}}},
			SlotMinutes: 90, CapacityPerSlot: 3, MinLeadMinutes: 30, MaxAdvanceDays: 60, CancelWindowMinutes: 15, AutoConfirm: true, ManualAfterNoShows: true,
			ShowReferencePrices: true,
		}, s)
	})

	t.Run("no slug is none", func(t *testing.T) {
		t.Parallel()

		tx := dbtest.New(t).ExpectQueryRow("FROM booking_settings", dbtest.Row(false, nil, []byte(`{}`), 60, 2, 120, 30, 120, false, false, false))
		s, err := repo().GetSettings(tx.Context(t.Context()), garageID)
		require.NoError(t, err)
		require.Empty(t, s.Slug)
	})

	t.Run("failures", func(t *testing.T) {
		t.Parallel()

		tx := dbtest.New(t).ExpectQueryRow("FROM booking_settings", dbtest.ErrRow(errBoom))
		_, err := repo().GetSettings(tx.Context(t.Context()), garageID)
		require.ErrorIs(t, err, errBoom)

		tx = dbtest.New(t).ExpectQueryRow("FROM booking_settings", dbtest.Row(false, nil, []byte(`[`), 60, 2, 120, 30, 120, false, false, false))
		_, err = repo().GetSettings(tx.Context(t.Context()), garageID)
		require.Error(t, err)
	})
}

func TestSaveSettings(t *testing.T) {
	t.Parallel()

	s := domain.DefaultSettings(garageID)
	s.Slug, s.WorkingHours = "qa-gara", domain.WorkingHours{time.Monday: {{Start: 480, End: 720}}}

	tx := dbtest.New(t).ExpectExec("INSERT INTO booking_settings", dbtest.Tag(1), nil).WithArgs(func(args []any) {
		require.Equal(t, garageID, args[0])
		require.Equal(t, new("qa-gara"), args[2])
		raw, ok := args[3].([]byte)
		require.True(t, ok)
		require.JSONEq(t, `{"1":[{"start":"08:00","end":"12:00"}]}`, string(raw))
	})
	require.NoError(t, repo().SaveSettings(tx.Context(t.Context()), s))

	s.Slug = ""
	tx = dbtest.New(t).ExpectExec("INSERT INTO booking_settings", dbtest.Tag(1), nil).WithArgs(func(args []any) {
		require.Equal(t, (*string)(nil), args[2], "no slug is a NULL")
	})
	require.NoError(t, repo().SaveSettings(tx.Context(t.Context()), s))

	tx = dbtest.New(t).ExpectExec("INSERT INTO booking_settings", dbtest.Tag(0), dbtest.UniqueViolation("idx_booking_settings_slug_unique"))
	require.ErrorIs(t, repo().SaveSettings(tx.Context(t.Context()), s), domain.ErrSlugTaken)

	tx = dbtest.New(t).ExpectExec("INSERT INTO booking_settings", dbtest.Tag(0), dbtest.UniqueViolation("another_index"))
	err := repo().SaveSettings(tx.Context(t.Context()), s)
	require.Error(t, err)
	require.NotErrorIs(t, err, domain.ErrSlugTaken)

	tx = dbtest.New(t).ExpectExec("INSERT INTO booking_settings", dbtest.Tag(0), errBoom)
	require.ErrorIs(t, repo().SaveSettings(tx.Context(t.Context()), s), errBoom)
}

func periodRow() []any {
	return []any{periodID, garageID, start, start.Add(time.Hour), "Closed", now, now}
}

func TestBlockedPeriods(t *testing.T) {
	t.Parallel()

	t.Run("list", func(t *testing.T) {
		t.Parallel()

		tx := dbtest.New(t).ExpectQuery("FROM booking_blocked_periods", dbtest.NewRows(periodRow(), periodRow()), nil).WithArgs(func(args []any) {
			require.Equal(t, []any{garageID, &now}, args)
		})
		got, err := repo().ListBlocked(tx.Context(t.Context()), garageID, &now)
		require.NoError(t, err)
		require.Len(t, got, 2)
		require.Equal(t, "Closed", got[0].Reason)

		tx = dbtest.New(t).ExpectQuery("FROM booking_blocked_periods", nil, errBoom)
		_, err = repo().ListBlocked(tx.Context(t.Context()), garageID, nil)
		require.ErrorIs(t, err, errBoom)

		tx = dbtest.New(t).ExpectQuery("FROM booking_blocked_periods", dbtest.NewRows([]any{"x"}).WithScanError(errBoom), nil)
		_, err = repo().ListBlocked(tx.Context(t.Context()), garageID, nil)
		require.ErrorIs(t, err, errBoom)
	})

	t.Run("overlapping", func(t *testing.T) {
		t.Parallel()

		tx := dbtest.New(t).ExpectQuery("starts_at < $3 AND ends_at > $2", dbtest.NewRows(periodRow()), nil)
		got, err := repo().BlockedOverlapping(tx.Context(t.Context()), garageID, start, start.Add(24*time.Hour))
		require.NoError(t, err)
		require.Len(t, got, 1)
	})

	t.Run("find", func(t *testing.T) {
		t.Parallel()

		tx := dbtest.New(t).ExpectQueryRow("FROM booking_blocked_periods", dbtest.Row(periodRow()...))
		p, err := repo().FindBlocked(tx.Context(t.Context()), garageID, periodID)
		require.NoError(t, err)
		require.Equal(t, periodID, p.ID)

		tx = dbtest.New(t).ExpectQueryRow("FROM booking_blocked_periods", dbtest.ErrRow(pgx.ErrNoRows))
		_, err = repo().FindBlocked(tx.Context(t.Context()), garageID, periodID)
		require.ErrorIs(t, err, domain.ErrBlockedNotFound)

		tx = dbtest.New(t).ExpectQueryRow("FROM booking_blocked_periods", dbtest.ErrRow(errBoom))
		_, err = repo().FindBlocked(tx.Context(t.Context()), garageID, periodID)
		require.ErrorIs(t, err, errBoom)
	})

	t.Run("create", func(t *testing.T) {
		t.Parallel()

		p := &domain.BlockedPeriod{GarageID: garageID, StartsAt: start, EndsAt: start.Add(time.Hour), Reason: "Closed"}

		tx := dbtest.New(t).ExpectQueryRow("INSERT INTO booking_blocked_periods", dbtest.Row(periodID, now, now))
		require.NoError(t, repo().CreateBlocked(tx.Context(t.Context()), p))
		require.Equal(t, periodID, p.ID)

		tx = dbtest.New(t).ExpectQueryRow("INSERT INTO booking_blocked_periods", dbtest.ErrRow(errBoom))
		require.ErrorIs(t, repo().CreateBlocked(tx.Context(t.Context()), p), errBoom)
	})

	t.Run("update", func(t *testing.T) {
		t.Parallel()

		p := &domain.BlockedPeriod{ID: periodID, GarageID: garageID, StartsAt: start, EndsAt: start.Add(time.Hour), Reason: "Closed"}

		tx := dbtest.New(t).ExpectQueryRow("UPDATE booking_blocked_periods", dbtest.Row(now)).WithArgs(func(args []any) {
			require.Equal(t, []any{garageID, periodID, start, start.Add(time.Hour), "Closed"}, args, "every mutable column")
		})
		require.NoError(t, repo().UpdateBlocked(tx.Context(t.Context()), p))
		require.Equal(t, now, p.UpdatedAt)

		tx = dbtest.New(t).ExpectQueryRow("UPDATE booking_blocked_periods", dbtest.ErrRow(pgx.ErrNoRows))
		require.ErrorIs(t, repo().UpdateBlocked(tx.Context(t.Context()), p), domain.ErrBlockedNotFound)

		tx = dbtest.New(t).ExpectQueryRow("UPDATE booking_blocked_periods", dbtest.ErrRow(errBoom))
		require.ErrorIs(t, repo().UpdateBlocked(tx.Context(t.Context()), p), errBoom)
	})

	t.Run("delete", func(t *testing.T) {
		t.Parallel()

		tx := dbtest.New(t).ExpectExec("DELETE FROM booking_blocked_periods", dbtest.Tag(1), nil)
		require.NoError(t, repo().DeleteBlocked(tx.Context(t.Context()), garageID, periodID))

		tx = dbtest.New(t).ExpectExec("DELETE FROM booking_blocked_periods", dbtest.Tag(0), nil)
		require.ErrorIs(t, repo().DeleteBlocked(tx.Context(t.Context()), garageID, periodID), domain.ErrBlockedNotFound)

		tx = dbtest.New(t).ExpectExec("DELETE FROM booking_blocked_periods", dbtest.Tag(0), errBoom)
		require.ErrorIs(t, repo().DeleteBlocked(tx.Context(t.Context()), garageID, periodID), errBoom)
	})
}

func bookingRow() []any {
	email := "an@example.test"

	return []any{
		bookingID, garageID, "confirmed", "staff", start, start.Add(time.Hour), new("c-1"), new("v-1"), "An", &email, nil, nil, "51A-111.11",
		[]string{"j-1", "j-2"},
		"Brake noise", nil, "vi", &now, nil, nil, nil, nil, nil, nil, nil, new("c-2"), now, now,
	}
}

func TestBookings(t *testing.T) {
	t.Parallel()

	t.Run("find", func(t *testing.T) {
		t.Parallel()

		tx := dbtest.New(t).ExpectQueryRow("FROM bookings WHERE garage_id = $1 AND id = $2", dbtest.Row(bookingRow()...))
		b, err := repo().FindBooking(tx.Context(t.Context()), garageID, bookingID, false)
		require.NoError(t, err)
		assert.Equal(t, domain.StatusConfirmed, b.Status)
		assert.Equal(t, domain.SourceStaff, b.Source)
		assert.Equal(t, []string{"j-1", "j-2"}, b.JobIDs)
		assert.Equal(t, "c-1", *b.CustomerID)
		assert.Nil(t, b.ContactPhone)
		assert.Equal(t, start, b.StartsAt)

		tx = dbtest.New(t).ExpectQueryRow("FOR UPDATE", dbtest.Row(bookingRow()...))
		_, err = repo().FindBooking(tx.Context(t.Context()), garageID, bookingID, true)
		require.NoError(t, err)

		tx = dbtest.New(t).ExpectQueryRow("FROM bookings", dbtest.ErrRow(pgx.ErrNoRows))
		_, err = repo().FindBooking(tx.Context(t.Context()), garageID, bookingID, false)
		require.ErrorIs(t, err, domain.ErrBookingNotFound)

		tx = dbtest.New(t).ExpectQueryRow("FROM bookings", dbtest.ErrRow(errBoom))
		_, err = repo().FindBooking(tx.Context(t.Context()), garageID, bookingID, false)
		require.ErrorIs(t, err, errBoom)
	})

	t.Run("create", func(t *testing.T) {
		t.Parallel()

		b := domain.NewStaffBooking(bookingID, garageID, start, start.Add(time.Hour), now)
		b.CustomerID, b.JobIDs = new("c-1"), []string{"j-1"}

		tx := dbtest.New(t).ExpectQueryRow("INSERT INTO bookings", dbtest.Row(now, now)).WithArgs(func(args []any) {
			require.Len(t, args, 26)
			require.Equal(t, domain.StatusConfirmed, args[2])
		})
		require.NoError(t, repo().CreateBooking(tx.Context(t.Context()), b))
		require.Equal(t, now, b.CreatedAt)

		tx = dbtest.New(t).ExpectQueryRow("INSERT INTO bookings", dbtest.ErrRow(errBoom))
		require.ErrorIs(t, repo().CreateBooking(tx.Context(t.Context()), b), errBoom)
	})

	t.Run("save writes every mutable column", func(t *testing.T) {
		t.Parallel()

		b := domain.NewStaffBooking(bookingID, garageID, start, start.Add(time.Hour), now)

		tx := dbtest.New(t).ExpectQueryRow("UPDATE bookings SET", dbtest.Row(now)).WithArgs(func(args []any) {
			require.Len(t, args, 25, "the keys and the 23 mutable columns")
		})
		require.NoError(t, repo().SaveBooking(tx.Context(t.Context()), b))

		tx = dbtest.New(t).ExpectQueryRow("UPDATE bookings SET", dbtest.ErrRow(pgx.ErrNoRows))
		require.ErrorIs(t, repo().SaveBooking(tx.Context(t.Context()), b), domain.ErrBookingNotFound)

		tx = dbtest.New(t).ExpectQueryRow("UPDATE bookings SET", dbtest.ErrRow(errBoom))
		require.ErrorIs(t, repo().SaveBooking(tx.Context(t.Context()), b), errBoom)
	})

	t.Run("list", func(t *testing.T) {
		t.Parallel()

		tx := dbtest.New(t).ExpectQuery("FROM bookings", dbtest.NewRows(bookingRow(), bookingRow()), nil).WithArgs(func(args []any) {
			require.Equal(t, []any{garageID, start, start.Add(24 * time.Hour), "requested"}, args)
		})
		got, err := repo().ListBookings(tx.Context(t.Context()), garageID, start, start.Add(24*time.Hour), domain.StatusRequested)
		require.NoError(t, err)
		require.Len(t, got, 2)

		tx = dbtest.New(t).ExpectQuery("FROM bookings", nil, errBoom)
		_, err = repo().ListBookings(tx.Context(t.Context()), garageID, start, start, "")
		require.ErrorIs(t, err, errBoom)

		tx = dbtest.New(t).ExpectQuery("FROM bookings", dbtest.NewRows([]any{"x"}).WithScanError(errBoom), nil)
		_, err = repo().ListBookings(tx.Context(t.Context()), garageID, start, start, "")
		require.ErrorIs(t, err, errBoom)
	})
}

func TestHeldIntervalsAndCounts(t *testing.T) {
	t.Parallel()

	tx := dbtest.New(t).ExpectQuery("pending_verification", dbtest.NewRows([]any{start, start.Add(time.Hour)}), nil).WithArgs(func(args []any) {
		require.Equal(t, []any{garageID, start, start.Add(2 * time.Hour), now, (*string)(nil)}, args)
	})
	got, err := repo().HeldIntervals(tx.Context(t.Context()), garageID, start, start.Add(2*time.Hour), now, "")
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, start.Add(time.Hour), got[0].EndsAt)

	tx = dbtest.New(t).ExpectQuery("pending_verification", dbtest.NewRows(), nil).WithArgs(func(args []any) {
		require.Equal(t, new(bookingID), args[4], "the booking being moved is left out")
	})
	_, err = repo().HeldIntervals(tx.Context(t.Context()), garageID, start, start, now, bookingID)
	require.NoError(t, err)

	tx = dbtest.New(t).ExpectQuery("pending_verification", nil, errBoom)
	_, err = repo().HeldIntervals(tx.Context(t.Context()), garageID, start, start, now, "")
	require.ErrorIs(t, err, errBoom)

	tx = dbtest.New(t).ExpectQuery("pending_verification", dbtest.NewRows([]any{"x"}).WithScanError(errBoom), nil)
	_, err = repo().HeldIntervals(tx.Context(t.Context()), garageID, start, start, now, "")
	require.ErrorIs(t, err, errBoom)

	tx = dbtest.New(t).ExpectQueryRow("count(*)", dbtest.Row(2)).WithArgs(func(args []any) {
		require.Equal(t, (*string)(nil), args[4], "no booking left out")
	})
	n, err := repo().CountHeld(tx.Context(t.Context()), garageID, start, start.Add(time.Hour), now, "")
	require.NoError(t, err)
	require.Equal(t, 2, n)

	tx = dbtest.New(t).ExpectQueryRow("count(*)", dbtest.Row(0)).WithArgs(func(args []any) {
		require.Equal(t, new(bookingID), args[4])
	})
	_, err = repo().CountHeld(tx.Context(t.Context()), garageID, start, start.Add(time.Hour), now, bookingID)
	require.NoError(t, err)

	tx = dbtest.New(t).ExpectQueryRow("count(*)", dbtest.ErrRow(errBoom))
	_, err = repo().CountHeld(tx.Context(t.Context()), garageID, start, start, now, "")
	require.ErrorIs(t, err, errBoom)
}

func TestLockDay(t *testing.T) {
	t.Parallel()

	tx := dbtest.New(t).ExpectExec("pg_advisory_xact_lock", dbtest.Tag(1), nil).WithArgs(func(args []any) {
		require.Equal(t, []any{"booking:g-1:2026-12-03"}, args, "one lock per garage and local day")
	})
	require.NoError(t, repo().LockDay(tx.Context(t.Context()), garageID, time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)))

	tx = dbtest.New(t).ExpectExec("pg_advisory_xact_lock", dbtest.Tag(0), errBoom)
	require.ErrorIs(t, repo().LockDay(tx.Context(t.Context()), garageID, start), errBoom)
}

func TestReferences(t *testing.T) {
	t.Parallel()

	r := repo()

	got, err := r.ReferencesCustomer(t.Context(), garageID, "", nil)
	require.NoError(t, err)
	require.False(t, got, "nothing to look for")

	tx := dbtest.New(t).ExpectQueryRow("FROM bookings", dbtest.Row(true)).WithArgs(func(args []any) {
		require.Equal(t, []any{garageID, new("c-1"), []string{"v-1"}}, args)
	})
	got, err = r.ReferencesCustomer(tx.Context(t.Context()), garageID, "c-1", []string{"v-1"})
	require.NoError(t, err)
	require.True(t, got)

	tx = dbtest.New(t).ExpectQueryRow("FROM bookings", dbtest.Row(false)).WithArgs(func(args []any) {
		require.Equal(t, []string{}, args[2])
	})
	_, err = r.ReferencesCustomer(tx.Context(t.Context()), garageID, "c-1", nil)
	require.NoError(t, err)

	tx = dbtest.New(t).ExpectQueryRow("FROM bookings", dbtest.ErrRow(errBoom))
	_, err = r.ReferencesCustomer(tx.Context(t.Context()), garageID, "c-1", nil)
	require.ErrorIs(t, err, errBoom)

	ids, err := r.ReferencedVehicleIDs(t.Context(), garageID, nil)
	require.NoError(t, err)
	require.Empty(t, ids)

	tx = dbtest.New(t).ExpectQuery("DISTINCT vehicle_id", dbtest.NewRows([]any{"v-1"}), nil)
	ids, err = r.ReferencedVehicleIDs(tx.Context(t.Context()), garageID, []string{"v-1", "v-2"})
	require.NoError(t, err)
	require.Equal(t, []string{"v-1"}, ids)

	tx = dbtest.New(t).ExpectQuery("DISTINCT vehicle_id", nil, errBoom)
	_, err = r.ReferencedVehicleIDs(tx.Context(t.Context()), garageID, []string{"v-1"})
	require.ErrorIs(t, err, errBoom)

	tx = dbtest.New(t).ExpectQuery("DISTINCT vehicle_id", dbtest.NewRows([]any{"v-1"}).WithScanError(errBoom), nil)
	_, err = r.ReferencedVehicleIDs(tx.Context(t.Context()), garageID, []string{"v-1"})
	require.ErrorIs(t, err, errBoom)
}

func TestAnonymizeCustomer(t *testing.T) {
	t.Parallel()

	tx := dbtest.New(t).ExpectExec("UPDATE bookings SET contact_name", dbtest.Tag(2), nil).WithArgs(func(args []any) {
		require.Equal(t, []any{garageID, "c-1", domain.AnonymizedName, domain.AnonymizedPlate}, args)
	})
	require.NoError(t, repo().AnonymizeCustomer(tx.Context(t.Context()), garageID, "c-1"))

	tx = dbtest.New(t).ExpectExec("UPDATE bookings SET contact_name", dbtest.Tag(0), errBoom)
	require.ErrorIs(t, repo().AnonymizeCustomer(tx.Context(t.Context()), garageID, "c-1"), errBoom)
}

func TestReferencesJob(t *testing.T) {
	t.Parallel()

	tx := dbtest.New(t).ExpectQueryRow("job_ids @>", dbtest.Row(true)).WithArgs(func(args []any) {
		require.Equal(t, []any{garageID, "j-1"}, args)
	})
	used, err := repo().ReferencesJob(tx.Context(t.Context()), garageID, "j-1")
	require.NoError(t, err)
	require.True(t, used)

	tx = dbtest.New(t).ExpectQueryRow("job_ids @>", dbtest.ErrRow(errBoom))
	_, err = repo().ReferencesJob(tx.Context(t.Context()), garageID, "j-1")
	require.ErrorIs(t, err, errBoom)
}
