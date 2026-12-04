package usecase_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
	"github.com/viettechno/vietgara-backend/internal/booking/usecase"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
)

func settingsRequest() usecase.UpdateSettingsRequest {
	yes, no, lead, window := true, false, 90, 60

	return usecase.UpdateSettingsRequest{
		GarageID: garageID, ActorID: actorID, Enabled: &yes, Slug: "Qa-Gara", SlotMinutes: 60, CapacityPerSlot: 2, MaxAdvanceDays: 30,
		MinLeadMinutes: &lead, CancelWindowMinutes: &window, AutoConfirm: &no, ManualAfterNoShows: &no,
		WorkingHours: domain.WorkingHours{time.Monday: {{Start: 480, End: 720}}},
	}
}

func TestGetSettings(t *testing.T) {
	t.Parallel()

	uc, d := newUseCase(t)
	d.settings(shop())
	d.timezone(zoneName)

	s, tz, err := uc.GetSettings(t.Context(), garageID)
	require.NoError(t, err)
	assert.Equal(t, zoneName, tz)
	assert.Equal(t, 60, s.SlotMinutes)

	uc, d = newUseCase(t)
	d.Repo.EXPECT().GetSettings(mock.Anything, garageID).Return(domain.Settings{}, errBoom)
	_, _, err = uc.GetSettings(t.Context(), garageID)
	requireApp(t, err, apperror.CodeInternal, "")

	uc, d = newUseCase(t)
	d.settings(shop())
	d.Garages.EXPECT().Timezone(mock.Anything, garageID).Return("", errBoom)
	_, _, err = uc.GetSettings(t.Context(), garageID)
	requireApp(t, err, apperror.CodeInternal, "")
}

func TestUpdateSettings(t *testing.T) {
	t.Parallel()

	uc, d := newUseCase(t)
	d.settings(domain.DefaultSettings(garageID))
	d.Repo.EXPECT().SaveSettings(mock.Anything, mock.MatchedBy(func(s domain.Settings) bool {
		return s.Enabled && s.Slug == "qa-gara" && s.MinLeadMinutes == 90 && s.CancelWindowMinutes == 60 && s.GarageID == garageID
	})).Return(nil)
	d.audited(usecase.ActionSettingsUpdated)
	d.timezone(zoneName)

	s, tz, err := uc.UpdateSettings(t.Context(), settingsRequest())
	require.NoError(t, err)
	assert.Equal(t, "qa-gara", s.Slug, "the slug is stored lower-case")
	assert.Equal(t, zoneName, tz)
}

func TestUpdateSettingsRefuses(t *testing.T) {
	t.Parallel()

	t.Run("a request that leaves a switch out", func(t *testing.T) {
		t.Parallel()

		for name, mutate := range map[string]func(*usecase.UpdateSettingsRequest){
			"enabled":             func(r *usecase.UpdateSettingsRequest) { r.Enabled = nil },
			"minLeadMinutes":      func(r *usecase.UpdateSettingsRequest) { r.MinLeadMinutes = nil },
			"cancelWindowMinutes": func(r *usecase.UpdateSettingsRequest) { r.CancelWindowMinutes = nil },
			"autoConfirm":         func(r *usecase.UpdateSettingsRequest) { r.AutoConfirm = nil },
			"manualAfterNoShows":  func(r *usecase.UpdateSettingsRequest) { r.ManualAfterNoShows = nil },
		} {
			uc, _ := newUseCase(t)
			req := settingsRequest()
			mutate(&req)

			_, _, err := uc.UpdateSettings(t.Context(), req)
			requireField(t, err, "settings")
			assert.Contains(t, err.Error(), "required", name)
		}
	})

	t.Run("a rule it breaks", func(t *testing.T) {
		t.Parallel()

		uc, _ := newUseCase(t)
		req := settingsRequest()
		req.SlotMinutes = 10

		_, _, err := uc.UpdateSettings(t.Context(), req)
		requireField(t, err, "settings.slotMinutes")
	})

	t.Run("a slug another garage uses", func(t *testing.T) {
		t.Parallel()

		uc, d := newUseCase(t)
		d.settings(domain.DefaultSettings(garageID))
		d.Repo.EXPECT().SaveSettings(mock.Anything, mock.Anything).Return(domain.ErrSlugTaken)

		_, _, err := uc.UpdateSettings(t.Context(), settingsRequest())
		requireApp(t, err, apperror.CodeAlreadyExists, "")
		appErr := asApp(t, err)
		assert.Equal(t, apperror.FieldViolation{Field: "settings.slug", Issue: apperror.IssueTaken}, appErr.Details[0])
	})

	t.Run("each failure", func(t *testing.T) {
		t.Parallel()

		uc, d := newUseCase(t)
		d.Repo.EXPECT().GetSettings(mock.Anything, garageID).Return(domain.Settings{}, errBoom)

		_, _, err := uc.UpdateSettings(t.Context(), settingsRequest())
		requireApp(t, err, apperror.CodeInternal, "")

		uc, d = newUseCase(t)
		d.settings(domain.DefaultSettings(garageID))
		d.Repo.EXPECT().SaveSettings(mock.Anything, mock.Anything).Return(errBoom)

		_, _, err = uc.UpdateSettings(t.Context(), settingsRequest())
		requireApp(t, err, apperror.CodeInternal, "")

		uc, d = newUseCase(t)
		d.settings(domain.DefaultSettings(garageID))
		d.Repo.EXPECT().SaveSettings(mock.Anything, mock.Anything).Return(nil)
		d.Audit.EXPECT().Record(mock.Anything, mock.Anything).Return(errBoom)

		_, _, err = uc.UpdateSettings(t.Context(), settingsRequest())
		requireApp(t, err, apperror.CodeInternal, "")

		uc, d = newUseCase(t)
		d.settings(domain.DefaultSettings(garageID))
		d.Repo.EXPECT().SaveSettings(mock.Anything, mock.Anything).Return(nil)
		d.audited(usecase.ActionSettingsUpdated)
		d.Garages.EXPECT().Timezone(mock.Anything, garageID).Return("", errBoom)

		_, _, err = uc.UpdateSettings(t.Context(), settingsRequest())
		requireApp(t, err, apperror.CodeInternal, "")
	})
}
