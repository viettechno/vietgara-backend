package usecase_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
)

func TestListSlotsCountsTheTakenPlaces(t *testing.T) {
	t.Parallel()

	uc, d := newUseCase(t)
	d.timezone(zoneName)
	d.settings(shop())
	d.Repo.EXPECT().BlockedOverlapping(mock.Anything, garageID, is(at(1, 0, 0)), is(at(2, 0, 0))).Return(nil, nil)
	d.Repo.EXPECT().HeldIntervals(mock.Anything, garageID, is(at(1, 8, 0)), is(at(1, 17, 30)), is(now), "").Return([]domain.Held{
		{StartsAt: at(1, 10, 0), EndsAt: at(1, 11, 0)},
		{StartsAt: at(1, 10, 0), EndsAt: at(1, 11, 0)},
		{StartsAt: at(1, 10, 30), EndsAt: at(1, 11, 30)}, // overlaps the 10:00 and the 11:00 slot
	}, nil)

	res, err := uc.ListSlots(t.Context(), garageID, "2026-12-03", "2026-12-04", nil, "")
	require.NoError(t, err)
	assert.Equal(t, zoneName, res.Timezone)
	require.Len(t, res.Slots, 8)

	taken := map[string]int{}
	for _, s := range res.Slots {
		taken[s.StartsAt.In(hcm).Format("15:04")] = s.Taken

		assert.Equal(t, 2, s.Capacity)
	}

	assert.Equal(t, map[string]int{"08:00": 0, "09:00": 0, "10:00": 3, "11:00": 1, "13:30": 0, "14:30": 0, "15:30": 0, "16:30": 0}, taken,
		"taken may exceed the capacity: staff overbooked it")
}

func TestListSlotsOfAClosedDay(t *testing.T) {
	t.Parallel()

	uc, d := newUseCase(t)
	d.timezone(zoneName)
	d.settings(shop())
	d.Repo.EXPECT().BlockedOverlapping(mock.Anything, garageID, is(at(4, 0, 0)), is(at(5, 0, 0))).Return(nil, nil) // Sunday

	res, err := uc.ListSlots(t.Context(), garageID, "2026-12-06", "2026-12-07", nil, "")
	require.NoError(t, err)
	assert.Empty(t, res.Slots)
}

func TestListSlotsRange(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct{ from, to, field string }{
		"a from that is no date":    {"tomorrow", "2026-12-04", "from"},
		"a to that is no date":      {"2026-12-03", "04/12/2026", "to"},
		"a range of no days":        {"2026-12-03", "2026-12-03", "to"},
		"a range that runs back":    {"2026-12-04", "2026-12-03", "to"},
		"a range of more than 14":   {"2026-12-03", "2026-12-18", "to"},
		"a time instead of a date":  {"2026-12-03T00:00:00Z", "2026-12-04", "from"},
		"a range of exactly 15 too": {"2026-12-03", "2026-12-18", "to"},
	} {
		uc, d := newUseCase(t)
		d.timezone(zoneName)

		_, err := uc.ListSlots(t.Context(), garageID, tc.from, tc.to, nil, "")
		requireField(t, err, tc.field)
		assert.NotEmpty(t, name)
	}

	uc, d := newUseCase(t)
	d.timezone(zoneName)
	d.settings(shop())
	d.Repo.EXPECT().BlockedOverlapping(mock.Anything, garageID, is(at(1, 0, 0)), is(at(15, 0, 0))).Return(nil, nil)
	d.Repo.EXPECT().HeldIntervals(mock.Anything, garageID, mock.Anything, mock.Anything, is(now), "").Return(nil, nil)

	res, err := uc.ListSlots(t.Context(), garageID, "2026-12-03", "2026-12-17", nil, "")
	require.NoError(t, err, "14 days are allowed")
	assert.Len(t, res.Slots, 12*8, "two weeks of working days")
}

func TestListSlotsFailures(t *testing.T) {
	t.Parallel()

	uc, d := newUseCase(t)
	d.Garages.EXPECT().Timezone(mock.Anything, garageID).Return("", errBoom)
	_, err := uc.ListSlots(t.Context(), garageID, "2026-12-03", "2026-12-04", nil, "")
	requireApp(t, err, apperror.CodeInternal, "")

	uc, d = newUseCase(t)
	d.timezone(zoneName)
	d.Repo.EXPECT().GetSettings(mock.Anything, garageID).Return(domain.Settings{}, errBoom)
	_, err = uc.ListSlots(t.Context(), garageID, "2026-12-03", "2026-12-04", nil, "")
	requireApp(t, err, apperror.CodeInternal, "")

	uc, d = newUseCase(t)
	d.timezone(zoneName)
	d.settings(shop())
	d.Repo.EXPECT().BlockedOverlapping(mock.Anything, garageID, mock.Anything, mock.Anything).Return(nil, errBoom)
	_, err = uc.ListSlots(t.Context(), garageID, "2026-12-03", "2026-12-04", nil, "")
	requireApp(t, err, apperror.CodeInternal, "")

	uc, d = newUseCase(t)
	d.timezone(zoneName)
	d.settings(shop())
	d.Repo.EXPECT().BlockedOverlapping(mock.Anything, garageID, mock.Anything, mock.Anything).Return(nil, nil)
	d.Repo.EXPECT().HeldIntervals(mock.Anything, garageID, mock.Anything, mock.Anything, is(now), "").Return(nil, errBoom)
	_, err = uc.ListSlots(t.Context(), garageID, "2026-12-03", "2026-12-04", nil, "")
	requireApp(t, err, apperror.CodeInternal, "")
}

func TestAnUnknownTimeZoneFallsBackToUTC(t *testing.T) {
	t.Parallel()

	uc, d := newUseCase(t)
	d.timezone("Mars/Olympus")
	d.settings(shop())
	d.Repo.EXPECT().BlockedOverlapping(mock.Anything, garageID, mock.Anything, mock.Anything).Return(nil, nil)
	d.Repo.EXPECT().HeldIntervals(mock.Anything, garageID, mock.Anything, mock.Anything, is(now), "").Return(nil, nil)

	res, err := uc.ListSlots(t.Context(), garageID, "2026-12-03", "2026-12-04", nil, "")
	require.NoError(t, err)
	assert.Equal(t, time.UTC.String(), res.Timezone)
	assert.Equal(t, 8, res.Slots[0].StartsAt.Hour(), "the hours are read in UTC")
}
