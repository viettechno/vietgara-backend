package domain_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
	"github.com/viettechno/vietgara-backend/pkg/baytype"
)

func at10(h, m int) time.Time { return time.Date(2026, 12, 3, h, m, 0, 0, hcm) }

func TestNeedOf(t *testing.T) {
	t.Parallel()

	hour := time.Hour

	for name, tc := range map[string]struct {
		slot int
		on   bool
		jobs []domain.JobNeed
		want domain.Need
	}{
		"no resources is one slot and no bay": {
			slot: 60, on: false, jobs: []domain.JobNeed{{DurationMinutes: 180, BayType: baytype.Lift}},
			want: domain.Need{Span: hour},
		},
		"a short job keeps one slot": {
			slot: 60, on: true, jobs: []domain.JobNeed{{DurationMinutes: 20, BayType: baytype.Wash}},
			want: domain.Need{Span: hour, BayType: baytype.Wash},
		},
		"the durations add up and round up to whole slots": {
			slot: 60, on: true, jobs: []domain.JobNeed{{DurationMinutes: 70}, {DurationMinutes: 50, BayType: baytype.Lift}, {DurationMinutes: 10, BayType: baytype.Wash}},
			want: domain.Need{Span: 3 * hour, BayType: baytype.Lift},
		},
		"no job is one slot": {slot: 30, on: true, want: domain.Need{Span: 30 * time.Minute}},
		"a slot length of zero is not divided by": {
			slot: 0, on: true, jobs: []domain.JobNeed{{DurationMinutes: 90}}, want: domain.Need{},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, domain.NeedOf(tc.slot, tc.on, tc.jobs))
		})
	}
}

func TestHeldClashes(t *testing.T) {
	t.Parallel()

	held := []domain.Held{
		{ID: "a", StartsAt: at10(10, 0), EndsAt: at10(12, 0), BayID: "lift-1", TechnicianID: "tech-1"},
		{ID: "b", StartsAt: at10(10, 0), EndsAt: at10(11, 0)},
	}

	assert.True(t, held[0].Overlaps(at10(11, 0), at10(13, 0)))
	assert.False(t, held[0].Overlaps(at10(12, 0), at10(13, 0)), "ending as the other starts is no overlap")
	assert.False(t, held[0].Overlaps(at10(9, 0), at10(10, 0)))

	got, ok := domain.BayClash(held, "lift-1", at10(11, 0), at10(12, 0))
	assert.True(t, ok)
	assert.Equal(t, "a", got.ID)

	_, ok = domain.BayClash(held, "lift-1", at10(12, 0), at10(13, 0))
	assert.False(t, ok)

	_, ok = domain.BayClash(held, "lift-2", at10(10, 0), at10(12, 0))
	assert.False(t, ok)

	got, ok = domain.TechnicianClash(held, "tech-1", at10(11, 30), at10(12, 30))
	assert.True(t, ok)
	assert.Equal(t, "a", got.ID)

	_, ok = domain.TechnicianClash(held, "tech-2", at10(10, 0), at10(12, 0))
	assert.False(t, ok)
}

func TestFreeBays(t *testing.T) {
	t.Parallel()

	bays := []domain.Bay{
		{ID: "lift-1", Type: baytype.Lift}, {ID: "lift-2", Type: baytype.Lift}, {ID: "booth", Type: baytype.PaintBooth},
	}
	held := []domain.Held{{ID: "a", StartsAt: at10(10, 0), EndsAt: at10(11, 0), BayID: "lift-1"}}

	free := domain.FreeBays(bays, held, baytype.Lift, at10(10, 0), at10(11, 0), time.Hour)
	require.Len(t, free, 1)
	assert.Equal(t, "lift-2", free[0].ID)

	assert.Len(t, domain.FreeBays(bays, held, baytype.None, at10(10, 0), at10(11, 0), time.Hour), 2, "none takes every type")
	assert.Len(t, domain.FreeBays(bays, held, baytype.Lift, at10(11, 0), at10(12, 0), time.Hour), 2)
	assert.Equal(t, 2, domain.BaysOfType(bays, baytype.Lift))
	assert.Zero(t, domain.BaysOfType(bays, baytype.Wash))
}

func TestFreeBaysLeavesBaysToTheBookingsThatNeedOneAndHoldNone(t *testing.T) {
	t.Parallel()

	bays := []domain.Bay{
		{ID: "lift-1", Type: baytype.Lift}, {ID: "lift-2", Type: baytype.Lift}, {ID: "booth", Type: baytype.PaintBooth},
	}
	waiting := func(start, end time.Time, needs baytype.Type) domain.Held {
		return domain.Held{StartsAt: start, EndsAt: end, NeedsBay: needs}
	}

	tests := []struct {
		name string
		held []domain.Held
		want int
	}{
		{"none waiting", nil, 2},
		{"one waiting", []domain.Held{waiting(at10(10, 0), at10(12, 0), baytype.Lift)}, 1},
		{"as many as bays", []domain.Held{
			waiting(at10(10, 0), at10(12, 0), baytype.Lift), waiting(at10(10, 0), at10(11, 0), baytype.Lift),
		}, 0},
		{"more than bays", []domain.Held{
			waiting(at10(10, 0), at10(12, 0), baytype.Lift), waiting(at10(10, 0), at10(12, 0), baytype.Lift),
			waiting(at10(10, 0), at10(12, 0), baytype.Lift),
		}, 0},
		{"one after the other needs one bay", []domain.Held{
			waiting(at10(8, 0), at10(10, 30), baytype.Lift), waiting(at10(10, 30), at10(13, 0), baytype.Lift),
		}, 1},
		{"before the interval", []domain.Held{waiting(at10(8, 0), at10(10, 0), baytype.Lift)}, 2},
		{"another type", []domain.Held{waiting(at10(10, 0), at10(12, 0), baytype.PaintBooth)}, 2},
		{"needs no bay", []domain.Held{waiting(at10(10, 0), at10(12, 0), baytype.None)}, 2},
		{"holds a bay already", []domain.Held{
			{StartsAt: at10(10, 0), EndsAt: at10(12, 0), BayID: "lift-1", NeedsBay: baytype.Lift},
		}, 1},
		{"a lift busy in the first hour, a booking waiting in the second: the other lift is for the new one", []domain.Held{
			{StartsAt: at10(10, 0), EndsAt: at10(11, 0), BayID: "lift-1"}, waiting(at10(11, 0), at10(12, 0), baytype.Lift),
		}, 1},
		{"a lift busy in the first hour, a booking waiting through both: no lift is left for the new one", []domain.Held{
			{StartsAt: at10(10, 0), EndsAt: at10(11, 0), BayID: "lift-1"}, waiting(at10(10, 0), at10(12, 0), baytype.Lift),
		}, 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			assert.Len(t, domain.FreeBays(bays, tt.held, baytype.Lift, at10(10, 0), at10(12, 0), 30*time.Minute), tt.want)
		})
	}
}

func TestFreeBaysFirstPassingCandidate(t *testing.T) {
	t.Parallel()

	bays := []domain.Bay{{ID: "lift-1", Type: baytype.Lift}, {ID: "lift-2", Type: baytype.Lift}}
	held := []domain.Held{
		{StartsAt: at10(10, 0), EndsAt: at10(11, 0), BayID: "lift-1"},
		{StartsAt: at10(11, 0), EndsAt: at10(12, 0), NeedsBay: baytype.Lift},
	}

	free := domain.FreeBays(bays, held, baytype.Lift, at10(10, 0), at10(12, 0), 30*time.Minute)
	require.Len(t, free, 1)
	assert.Equal(t, "lift-2", free[0].ID, "lift-1 is busy from 10:00; lift-2 leaves lift-1 for the waiting booking at 11:00")
}

func TestBaylessTakenCountsOnlyTheBookingsThatNeedNoBay(t *testing.T) {
	t.Parallel()

	held := []domain.Held{
		{StartsAt: at10(10, 0), EndsAt: at10(11, 0)},
		{StartsAt: at10(10, 0), EndsAt: at10(11, 0), NeedsBay: baytype.Lift},
	}

	assert.Equal(t, 1, domain.BaylessTaken(held, at10(10, 0), at10(11, 0), time.Hour))
}

func TestBaylessTakenIsTheBusiestSlot(t *testing.T) {
	t.Parallel()

	held := []domain.Held{
		{StartsAt: at10(10, 0), EndsAt: at10(12, 0)},
		{StartsAt: at10(11, 0), EndsAt: at10(12, 0)},
		{StartsAt: at10(11, 0), EndsAt: at10(12, 0), BayID: "lift-1"}, // holds a bay: not counted
	}

	assert.Equal(t, 2, domain.BaylessTaken(held, at10(10, 0), at10(12, 0), time.Hour), "the 11:00 slot has two")
	assert.Equal(t, 1, domain.BaylessTaken(held, at10(10, 0), at10(11, 0), time.Hour))
	assert.Zero(t, domain.BaylessTaken(held, at10(12, 0), at10(13, 0), time.Hour))
}

func TestBayNormalize(t *testing.T) {
	t.Parallel()

	good := func() domain.Bay { return domain.Bay{Name: "  Lift 1 ", Type: baytype.Lift, SortOrder: 3} }

	b := good()
	require.NoError(t, b.Normalize())
	assert.Equal(t, "Lift 1", b.Name)

	for name, tc := range map[string]struct {
		edit  func(*domain.Bay)
		field string
	}{
		"name required":    {func(b *domain.Bay) { b.Name = "   " }, "bay.name"},
		"name too long":    {func(b *domain.Bay) { b.Name = string(make([]rune, 61)) + "x" }, "bay.name"},
		"type required":    {func(b *domain.Bay) { b.Type = baytype.None }, "bay.type"},
		"type unknown":     {func(b *domain.Bay) { b.Type = "garage" }, "bay.type"},
		"sort order below": {func(b *domain.Bay) { b.SortOrder = -1 }, "bay.sortOrder"},
		"sort order above": {func(b *domain.Bay) { b.SortOrder = 1001 }, "bay.sortOrder"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			b := good()
			tc.edit(&b)

			var field *domain.FieldError

			require.ErrorAs(t, b.Normalize(), &field)
			assert.Equal(t, tc.field, field.Field)
		})
	}
}

func TestResourceErrorsUnwrap(t *testing.T) {
	t.Parallel()

	conflict := &domain.ConflictError{Err: domain.ErrBayConflict, BookingID: "b-1"}
	require.ErrorIs(t, conflict, domain.ErrBayConflict)
	assert.Equal(t, domain.ErrBayConflict.Error(), conflict.Error())

	inUse := &domain.BayInUseError{BookingIDs: []string{"b-1"}}
	require.ErrorIs(t, inUse, domain.ErrBayInUse)
	assert.Equal(t, domain.ErrBayInUse.Error(), inUse.Error())
	assert.NotErrorIs(t, inUse, domain.ErrBayConflict)
}
