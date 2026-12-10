package usecase

import (
	"context"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
)

// GetSettings returns the garage's booking rules and its time zone.
func (uc *UseCase) GetSettings(ctx context.Context, garageID string) (domain.Settings, string, error) {
	s, err := uc.repo.GetSettings(ctx, garageID)
	if err != nil {
		return domain.Settings{}, "", toAppError("get booking settings", err)
	}

	name, err := uc.garages.Timezone(ctx, garageID)
	if err != nil {
		return domain.Settings{}, "", toAppError("get booking settings", err)
	}

	return s, name, nil
}

// UpdateSettingsRequest is the input of UpdateSettings. The switches and the
// two minute counts are pointers so that a request that leaves them out is
// refused instead of changing a rule by accident.
type UpdateSettingsRequest struct {
	GarageID            string
	ActorID             string
	Enabled             *bool
	Slug                string
	WorkingHours        domain.WorkingHours
	SlotMinutes         int
	CapacityPerSlot     int
	MinLeadMinutes      *int
	MaxAdvanceDays      int
	CancelWindowMinutes *int
	AutoConfirm         *bool
	ManualAfterNoShows  *bool
	// ShowReferencePrices is optional: nil keeps the stored value, so an older
	// client never switches the reference prices off (D12).
	ShowReferencePrices *bool
}

// UpdateSettings replaces the garage's booking rules (FR-BKG-01). Existing
// bookings are never touched.
func (uc *UseCase) UpdateSettings(ctx context.Context, req UpdateSettingsRequest) (domain.Settings, string, error) {
	if req.Enabled == nil || req.MinLeadMinutes == nil || req.CancelWindowMinutes == nil || req.AutoConfirm == nil || req.ManualAfterNoShows == nil {
		return domain.Settings{}, "", toAppError("update booking settings", domain.ErrSettingsIncomplete)
	}

	next, err := domain.Settings{
		GarageID: req.GarageID, Enabled: *req.Enabled, Slug: req.Slug, WorkingHours: req.WorkingHours,
		SlotMinutes: req.SlotMinutes, CapacityPerSlot: req.CapacityPerSlot, MinLeadMinutes: *req.MinLeadMinutes,
		MaxAdvanceDays: req.MaxAdvanceDays, CancelWindowMinutes: *req.CancelWindowMinutes,
		AutoConfirm: *req.AutoConfirm, ManualAfterNoShows: *req.ManualAfterNoShows,
	}.Normalize()
	if err != nil {
		return domain.Settings{}, "", toAppError("update booking settings", err)
	}

	before, err := uc.repo.GetSettings(ctx, req.GarageID)
	if err != nil {
		return domain.Settings{}, "", toAppError("update booking settings", err)
	}

	next.ShowReferencePrices = before.ShowReferencePrices
	if req.ShowReferencePrices != nil {
		next.ShowReferencePrices = *req.ShowReferencePrices
	}

	if err := uc.repo.SaveSettings(ctx, next); err != nil {
		return domain.Settings{}, "", toAppError("update booking settings", err)
	}

	if err := uc.record(ctx, req.ActorID, req.GarageID, ActionSettingsUpdated, entitySettings, req.GarageID,
		settingsAudit(before), settingsAudit(next)); err != nil {
		return domain.Settings{}, "", err
	}

	name, err := uc.garages.Timezone(ctx, req.GarageID)
	if err != nil {
		return domain.Settings{}, "", toAppError("update booking settings", err)
	}

	return next, name, nil
}

func settingsAudit(s domain.Settings) map[string]any {
	hours := map[string][]string{}

	for day, ranges := range s.WorkingHours {
		for _, r := range ranges {
			key := domain.FormatClock(r.Start) + "-" + domain.FormatClock(r.End)
			hours[day.String()] = append(hours[day.String()], key)
		}
	}

	return map[string]any{
		"enabled": s.Enabled, "slug": s.Slug, "working_hours": hours, "slot_minutes": s.SlotMinutes,
		"capacity_per_slot": s.CapacityPerSlot, "min_lead_minutes": s.MinLeadMinutes, "max_advance_days": s.MaxAdvanceDays,
		"cancel_window_minutes": s.CancelWindowMinutes, "auto_confirm": s.AutoConfirm, "manual_after_no_shows": s.ManualAfterNoShows,
		"show_reference_prices": s.ShowReferencePrices,
	}
}
