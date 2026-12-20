package client

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"time"

	bookingv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/booking/v1"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// ---- Public booking and the owner's chain page (Release 14.1) ---------------

// ListBookableJobs lists the active jobs a booking can name (staff form).
func (c *Client) ListBookableJobs(ctx context.Context, garageID string) ([]*bookingv1.BookableJob, error) {
	resp, err := call[bookingv1.ListBookableJobsResponse](ctx, c, http.MethodGet, garagePath(garageID)+"/bookable-jobs", nil)

	return resp.GetData(), err
}

// GetBookingOwnerPage returns the owner's chain page.
func (c *Client) GetBookingOwnerPage(ctx context.Context) (*bookingv1.BookingOwnerPage, error) {
	return call[bookingv1.BookingOwnerPage](ctx, c, http.MethodGet, "/api/v1/me/booking-owner-page", nil)
}

// UpdateBookingOwnerPage sets the owner's chain page address.
func (c *Client) UpdateBookingOwnerPage(ctx context.Context, slug string) (*bookingv1.BookingOwnerPage, error) {
	return call[bookingv1.BookingOwnerPage](ctx, c, http.MethodPut, "/api/v1/me/booking-owner-page", &bookingv1.UpdateBookingOwnerPageRequest{Slug: slug})
}

// GetPublicBookingPage returns what the public page shows of a garage.
func (c *Client) GetPublicBookingPage(ctx context.Context, slug string) (*bookingv1.PublicBookingPage, error) {
	return call[bookingv1.PublicBookingPage](ctx, c, http.MethodGet, "/api/v1/public/booking-pages/"+url.PathEscape(slug), nil)
}

// ListPublicSlots returns the free starts of the local days [from, to).
func (c *Client) ListPublicSlots(ctx context.Context, slug, from, to string) (*bookingv1.ListPublicSlotsResponse, error) {
	path := "/api/v1/public/booking-pages/" + url.PathEscape(slug) + "/slots"
	if q := (url.Values{"from": {from}, "to": {to}}); len(q) > 0 {
		path += "?" + q.Encode()
	}

	return call[bookingv1.ListPublicSlotsResponse](ctx, c, http.MethodGet, path, nil)
}

// CreatePublicBooking holds a slot and e-mails the code; the slug is req.Slug.
func (c *Client) CreatePublicBooking(ctx context.Context, req *bookingv1.CreatePublicBookingRequest) (*bookingv1.CreatePublicBookingResponse, error) {
	return call[bookingv1.CreatePublicBookingResponse](ctx, c, http.MethodPost, "/api/v1/public/booking-pages/"+url.PathEscape(req.GetSlug())+"/bookings", req)
}

// ResendBookingCode asks for a new code.
func (c *Client) ResendBookingCode(ctx context.Context, bookingID string) (*bookingv1.ResendBookingCodeResponse, error) {
	return call[bookingv1.ResendBookingCodeResponse](ctx, c, http.MethodPost, "/api/v1/public/bookings/"+url.PathEscape(bookingID)+":resend-code", &bookingv1.ResendBookingCodeRequest{})
}

// VerifyPublicBooking checks the code.
func (c *Client) VerifyPublicBooking(ctx context.Context, bookingID, code string) (*bookingv1.VerifyPublicBookingResponse, error) {
	return call[bookingv1.VerifyPublicBookingResponse](ctx, c, http.MethodPost, "/api/v1/public/bookings/"+url.PathEscape(bookingID)+":verify", &bookingv1.VerifyPublicBookingRequest{Code: code})
}

// GetPublicBooking returns the booking a manage token opens.
func (c *Client) GetPublicBooking(ctx context.Context, manageToken string) (*bookingv1.PublicBooking, error) {
	return call[bookingv1.PublicBooking](ctx, c, http.MethodPost, "/api/v1/public/bookings:get", &bookingv1.GetPublicBookingRequest{ManageToken: manageToken})
}

// ReschedulePublicBooking moves the booking of a manage token (Release 14.2).
func (c *Client) ReschedulePublicBooking(ctx context.Context, manageToken string, startsAt time.Time) (*bookingv1.PublicBooking, error) {
	return call[bookingv1.PublicBooking](ctx, c, http.MethodPost, "/api/v1/public/bookings:reschedule",
		&bookingv1.ReschedulePublicBookingRequest{ManageToken: manageToken, StartsAt: timestamppb.New(startsAt)})
}

// CancelPublicBooking cancels the booking of a manage token (Release 14.2).
func (c *Client) CancelPublicBooking(ctx context.Context, manageToken, reason string) (*bookingv1.PublicBooking, error) {
	return call[bookingv1.PublicBooking](ctx, c, http.MethodPost, "/api/v1/public/bookings:cancel",
		&bookingv1.CancelPublicBookingRequest{ManageToken: manageToken, Reason: reason})
}

// GetPublicBookingOwnerPage lists the garages of an owner's chain page.
func (c *Client) GetPublicBookingOwnerPage(ctx context.Context, slug string) (*bookingv1.PublicBookingOwnerPage, error) {
	return call[bookingv1.PublicBookingOwnerPage](ctx, c, http.MethodGet, "/api/v1/public/booking-owners/"+url.PathEscape(slug), nil)
}

// AddBookingPhoto adds a photo to the booking of a manage token: a multipart
// POST, which is no RPC of the proto contract.
func (c *Client) AddBookingPhoto(ctx context.Context, manageToken, contentType string, content []byte) error {
	var body bytes.Buffer

	w := multipart.NewWriter(&body)

	if err := w.WriteField("manageToken", manageToken); err != nil {
		return err
	}

	header := textproto.MIMEHeader{}
	header.Set("Content-Disposition", `form-data; name="file"; filename="photo"`)
	header.Set("Content-Type", contentType)

	part, err := w.CreatePart(header)
	if err != nil {
		return err
	}

	if _, err := part.Write(content); err != nil {
		return err
	}

	if err := w.Close(); err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/v1/public/bookings:add-photo", &body)
	if err != nil {
		return err
	}

	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("Accept", "application/json")
	req.Header.Set(clientIPHeader, randomClientIP())

	for name, value := range c.headers {
		req.Header.Set(name, value)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("POST /api/v1/public/bookings:add-photo: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return decodeError(resp.StatusCode, raw)
	}

	return nil
}

// ListPublicSlotsFor returns the free starts of the local days [from, to) for a
// booking of the jobs (Release 14.3): the starts where the jobs fit in a bay of
// the type they need.
func (c *Client) ListPublicSlotsFor(ctx context.Context, slug, from, to string, jobIDs []string) (*bookingv1.ListPublicSlotsResponse, error) {
	q := url.Values{fromParam: {from}, "to": {to}, "jobIds": jobIDs}

	return call[bookingv1.ListPublicSlotsResponse](ctx, c, http.MethodGet,
		"/api/v1/public/booking-pages/"+url.PathEscape(slug)+"/slots?"+q.Encode(), nil)
}
