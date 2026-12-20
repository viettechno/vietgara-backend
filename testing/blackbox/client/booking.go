package client

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	bookingv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/booking/v1"
)

// ---- Booking (Release 14.0) -------------------------------------------------

// GetBookingSettings returns the garage's booking rules.
func (c *Client) GetBookingSettings(ctx context.Context, garageID string) (*bookingv1.BookingSettings, error) {
	return call[bookingv1.BookingSettings](ctx, c, http.MethodGet, garagePath(garageID)+"/booking-settings", nil)
}

// UpdateBookingSettings replaces the booking rules.
func (c *Client) UpdateBookingSettings(ctx context.Context, garageID string, s *bookingv1.BookingSettings) (*bookingv1.BookingSettings, error) {
	return call[bookingv1.BookingSettings](ctx, c, http.MethodPut, garagePath(garageID)+"/booking-settings", s)
}

// ListBlockedPeriods lists the garage's holidays and closures.
func (c *Client) ListBlockedPeriods(ctx context.Context, garageID string, includePast bool) ([]*bookingv1.BlockedPeriod, error) {
	path := garagePath(garageID) + "/booking-blocked-periods"
	if includePast {
		path += "?includePast=true"
	}

	resp, err := call[bookingv1.ListBlockedPeriodsResponse](ctx, c, http.MethodGet, path, nil)

	return resp.GetData(), err
}

// CreateBlockedPeriod adds a holiday or closure.
func (c *Client) CreateBlockedPeriod(ctx context.Context, garageID string, p *bookingv1.BlockedPeriod) (*bookingv1.BlockedPeriod, error) {
	return call[bookingv1.BlockedPeriod](ctx, c, http.MethodPost, garagePath(garageID)+"/booking-blocked-periods", p)
}

// UpdateBlockedPeriod patches a holiday or closure (mask paths are proto field
// names: "starts_at", "ends_at", "reason").
func (c *Client) UpdateBlockedPeriod(
	ctx context.Context, garageID, periodID string, p *bookingv1.BlockedPeriod, paths ...string,
) (*bookingv1.BlockedPeriod, error) {
	path := garagePath(garageID) + "/booking-blocked-periods/" + url.PathEscape(periodID)
	if len(paths) > 0 {
		path += "?updateMask=" + url.QueryEscape(strings.Join(paths, ","))
	}

	return call[bookingv1.BlockedPeriod](ctx, c, http.MethodPatch, path, p)
}

// DeleteBlockedPeriod removes a holiday or closure.
func (c *Client) DeleteBlockedPeriod(ctx context.Context, garageID, periodID string) error {
	_, err := call[bookingv1.DeleteBlockedPeriodResponse](ctx, c, http.MethodDelete,
		garagePath(garageID)+"/booking-blocked-periods/"+url.PathEscape(periodID), nil)

	return err
}

// ListBookingSlots returns the garage's slots in the local days [from, to).
func (c *Client) ListBookingSlots(ctx context.Context, garageID, from, to string) (*bookingv1.ListBookingSlotsResponse, error) {
	path := garagePath(garageID) + "/booking-slots"
	if q := (url.Values{"from": {from}, "to": {to}}); len(q) > 0 {
		path += "?" + q.Encode()
	}

	return call[bookingv1.ListBookingSlotsResponse](ctx, c, http.MethodGet, path, nil)
}

// ListBookings returns the calendar of the local days [from, to); status
// filters to one status (unspecified: all).
func (c *Client) ListBookings(
	ctx context.Context, garageID, from, to string, status bookingv1.BookingStatus,
) (*bookingv1.ListBookingsResponse, error) {
	q := url.Values{"from": {from}, "to": {to}}
	if status != bookingv1.BookingStatus_BOOKING_STATUS_UNSPECIFIED {
		q.Set("status", status.String())
	}

	path := garagePath(garageID) + "/bookings"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}

	return call[bookingv1.ListBookingsResponse](ctx, c, http.MethodGet, path, nil)
}

// GetBooking returns one booking.
func (c *Client) GetBooking(ctx context.Context, garageID, bookingID string) (*bookingv1.Booking, error) {
	return call[bookingv1.Booking](ctx, c, http.MethodGet, garagePath(garageID)+"/bookings/"+url.PathEscape(bookingID), nil)
}

// CreateBooking makes a manual booking; the client needs an Idempotency-Key
// (WithIdempotencyKey).
func (c *Client) CreateBooking(ctx context.Context, garageID string, b *bookingv1.CreateBookingRequest) (*bookingv1.Booking, error) {
	return call[bookingv1.Booking](ctx, c, http.MethodPost, garagePath(garageID)+"/bookings", b)
}

// ConfirmBooking confirms a requested booking.
func (c *Client) ConfirmBooking(ctx context.Context, garageID, bookingID string) (*bookingv1.Booking, error) {
	return call[bookingv1.Booking](ctx, c, http.MethodPost, garagePath(garageID)+"/bookings/"+url.PathEscape(bookingID)+":confirm", &bookingv1.ConfirmBookingRequest{})
}

// RejectBooking rejects a requested booking.
func (c *Client) RejectBooking(ctx context.Context, garageID, bookingID, reason string) (*bookingv1.Booking, error) {
	return call[bookingv1.Booking](ctx, c, http.MethodPost, garagePath(garageID)+"/bookings/"+url.PathEscape(bookingID)+":reject", &bookingv1.RejectBookingRequest{Reason: reason})
}

// MarkBookingArrived marks a confirmed booking as arrived.
func (c *Client) MarkBookingArrived(ctx context.Context, garageID, bookingID string) (*bookingv1.Booking, error) {
	return call[bookingv1.Booking](ctx, c, http.MethodPost, garagePath(garageID)+"/bookings/"+url.PathEscape(bookingID)+":mark-arrived", &bookingv1.MarkBookingArrivedRequest{})
}

// MarkBookingNoShow marks a confirmed booking, whose start has passed, as a no-show.
func (c *Client) MarkBookingNoShow(ctx context.Context, garageID, bookingID string) (*bookingv1.Booking, error) {
	return call[bookingv1.Booking](ctx, c, http.MethodPost, garagePath(garageID)+"/bookings/"+url.PathEscape(bookingID)+":mark-no-show", &bookingv1.MarkBookingNoShowRequest{})
}

// RescheduleBooking moves a booking to another slot.
func (c *Client) RescheduleBooking(ctx context.Context, garageID, bookingID string, r *bookingv1.RescheduleBookingRequest) (*bookingv1.Booking, error) {
	return call[bookingv1.Booking](ctx, c, http.MethodPost, garagePath(garageID)+"/bookings/"+url.PathEscape(bookingID)+":reschedule", r)
}

// CancelBooking cancels a requested or confirmed booking.
func (c *Client) CancelBooking(ctx context.Context, garageID, bookingID, reason string) (*bookingv1.Booking, error) {
	return call[bookingv1.Booking](ctx, c, http.MethodPost, garagePath(garageID)+"/bookings/"+url.PathEscape(bookingID)+":cancel", &bookingv1.CancelBookingRequest{Reason: reason})
}

// ConvertBooking turns a confirmed or arrived booking into a quote or a repair
// order (Release 14.2); the client needs an Idempotency-Key (WithIdempotencyKey).
func (c *Client) ConvertBooking(
	ctx context.Context, garageID, bookingID string, target bookingv1.BookingDocumentType,
) (*bookingv1.Booking, error) {
	return call[bookingv1.Booking](ctx, c, http.MethodPost, garagePath(garageID)+"/bookings/"+url.PathEscape(bookingID)+":convert",
		&bookingv1.ConvertBookingRequest{Target: target})
}

// GetBookingByDocument finds the booking a quote or repair order was converted
// from (Release 14.2).
func (c *Client) GetBookingByDocument(
	ctx context.Context, garageID string, documentType bookingv1.BookingDocumentType, documentID string,
) (*bookingv1.Booking, error) {
	q := url.Values{"type": {documentType.String()}, "id": {documentID}}

	return call[bookingv1.Booking](ctx, c, http.MethodGet, garagePath(garageID)+"/bookings:by-document?"+q.Encode(), nil)
}

// ---- Bays, technicians and move (Release 14.3) -----------------------------

// ListBays lists the garage's bays; inactive ones only when asked.
func (c *Client) ListBays(ctx context.Context, garageID string, includeInactive bool) ([]*bookingv1.Bay, error) {
	path := garagePath(garageID) + "/bays"
	if includeInactive {
		path += "?" + url.Values{"includeInactive": {"true"}}.Encode()
	}

	resp, err := call[bookingv1.ListBaysResponse](ctx, c, http.MethodGet, path, nil)

	return resp.GetData(), err
}

// CreateBay adds a bay to the garage.
func (c *Client) CreateBay(ctx context.Context, garageID string, b *bookingv1.Bay) (*bookingv1.Bay, error) {
	return call[bookingv1.Bay](ctx, c, http.MethodPost, garagePath(garageID)+"/bays", b)
}

// UpdateBay patches a bay (mask paths are proto field names: "name", "type",
// "is_active", "sort_order").
func (c *Client) UpdateBay(ctx context.Context, garageID, bayID string, b *bookingv1.Bay, paths ...string) (*bookingv1.Bay, error) {
	path := garagePath(garageID) + "/bays/" + url.PathEscape(bayID)
	if len(paths) > 0 {
		path += "?updateMask=" + url.QueryEscape(strings.Join(paths, ","))
	}

	return call[bookingv1.Bay](ctx, c, http.MethodPatch, path, b)
}

// MoveBooking moves a booking to another start, bay or technician: the calendar's
// drag and drop.
func (c *Client) MoveBooking(ctx context.Context, garageID, bookingID string, m *bookingv1.MoveBookingRequest) (*bookingv1.Booking, error) {
	return call[bookingv1.Booking](ctx, c, http.MethodPatch, garagePath(garageID)+"/bookings/"+url.PathEscape(bookingID)+":move", m)
}

// ListBookingSlotsFor returns the garage's slots in the local days [from, to) for
// a booking of the jobs: as long as they take, with the bays of the type they need
// as its places.
func (c *Client) ListBookingSlotsFor(ctx context.Context, garageID, from, to string, jobIDs []string) (*bookingv1.ListBookingSlotsResponse, error) {
	return c.ListBookingSlotsLeavingOut(ctx, garageID, from, to, jobIDs, "")
}

// ListBookingSlotsLeavingOut is ListBookingSlotsFor with a booking, the one being
// moved, left out of the count.
func (c *Client) ListBookingSlotsLeavingOut(
	ctx context.Context, garageID, from, to string, jobIDs []string, excludeBookingID string,
) (*bookingv1.ListBookingSlotsResponse, error) {
	q := url.Values{fromParam: {from}, "to": {to}, "jobIds": jobIDs}
	if excludeBookingID != "" {
		q.Set("excludeBookingId", excludeBookingID)
	}

	return call[bookingv1.ListBookingSlotsResponse](ctx, c, http.MethodGet, garagePath(garageID)+"/booking-slots?"+q.Encode(), nil)
}

// ConfirmBookingWith confirms a requested booking and gives it a bay and a
// technician.
func (c *Client) ConfirmBookingWith(ctx context.Context, garageID, bookingID string, r *bookingv1.ConfirmBookingRequest) (*bookingv1.Booking, error) {
	return call[bookingv1.Booking](ctx, c, http.MethodPost, garagePath(garageID)+"/bookings/"+url.PathEscape(bookingID)+":confirm", r)
}
