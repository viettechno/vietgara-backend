package handler_test

import (
	"testing"
	"time"

	bookingv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/booking/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
	"github.com/viettechno/vietgara-backend/internal/booking/usecase"
	"github.com/viettechno/vietgara-backend/internal/platform/access"
)

const quoteID = "77777777-7777-7777-7777-777777777777"

// writer is a request of staff who can write quotes and repair orders.
func writer(t *testing.T) *access.Access {
	t.Helper()

	return &access.Access{GarageID: garageID, UserID: actorID, Active: true, Permissions: []access.Permission{
		access.BookingWrite, access.QuoteWrite,
	}}
}

func TestConvertBookingRPC(t *testing.T) {
	t.Parallel()

	converting := func(t *testing.T) *env {
		t.Helper()

		e := newEnv(t)
		e.repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(stored(domain.StatusConfirmed), nil)
		e.custs.EXPECT().Customer(mock.Anything, garageID, mock.Anything).Return(usecase.CustomerView{Active: true}, nil)
		e.custs.EXPECT().Vehicle(mock.Anything, garageID, mock.Anything).Return(usecase.VehicleView{ID: vehicleID, Active: true}, nil)
		e.docs.EXPECT().Create(mock.Anything, mock.MatchedBy(func(r usecase.DocumentRequest) bool {
			return r.Type == domain.DocumentQuote && r.ActorID == actorID
		})).Return(quoteID, nil)
		e.repo.EXPECT().SaveBooking(mock.Anything, mock.Anything).Return(nil)
		e.repo.EXPECT().GetSettings(mock.Anything, garageID).Return(shop(), nil)
		e.visits.EXPECT().Visits(mock.Anything, garageID, []usecase.DocumentRef{{Type: domain.DocumentQuote, ID: quoteID}}).Return(
			map[usecase.DocumentRef]usecase.Visit{
				{Type: domain.DocumentQuote, ID: quoteID}: {Document: usecase.DocumentRef{Type: domain.DocumentRepairOrder, ID: "ro-1"}, Status: "in_service"},
			}, nil)

		return e
	}

	e := converting(t)
	ctx := access.WithAccess(signedIn(t), writer(t))

	got, err := e.srv.ConvertBooking(ctx, &bookingv1.ConvertBookingRequest{
		GarageId: garageID, BookingId: bookingID, Target: bookingv1.BookingDocumentType_BOOKING_DOCUMENT_TYPE_QUOTE,
	})
	require.NoError(t, err)
	assert.Equal(t, bookingv1.BookingStatus_BOOKING_STATUS_CONVERTED, got.GetStatus())
	assert.Equal(t, "quote", got.GetConvertedToType())
	assert.Equal(t, quoteID, got.GetConvertedToId())
	assert.NotNil(t, got.GetArrivedAt())
	assert.Equal(t, &bookingv1.BookingVisit{
		DocumentType: bookingv1.BookingDocumentType_BOOKING_DOCUMENT_TYPE_REPAIR_ORDER, DocumentId: "ro-1", Status: "in_service",
	}, got.GetVisit(), "a quote that became a repair order shows the order's progress")

	// The permission of the target is not the one the policy names.
	e = newEnv(t)

	_, err = e.srv.ConvertBooking(access.WithAccess(signedIn(t), writer(t)), &bookingv1.ConvertBookingRequest{
		GarageId: garageID, BookingId: bookingID, Target: bookingv1.BookingDocumentType_BOOKING_DOCUMENT_TYPE_REPAIR_ORDER,
	})
	requireCode(t, err, codes.PermissionDenied)

	_, err = e.srv.ConvertBooking(ctx, &bookingv1.ConvertBookingRequest{GarageId: garageID, BookingId: bookingID})
	requireCode(t, err, codes.InvalidArgument)

	e = newEnv(t)
	e.repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(stored(domain.StatusConverted), nil)

	_, err = e.srv.ConvertBooking(ctx, &bookingv1.ConvertBookingRequest{
		GarageId: garageID, BookingId: bookingID, Target: bookingv1.BookingDocumentType_BOOKING_DOCUMENT_TYPE_QUOTE,
	})
	requireCode(t, err, codes.FailedPrecondition)
}

func TestGetBookingByDocumentRPC(t *testing.T) {
	t.Parallel()

	e := newEnv(t)
	converted := stored(domain.StatusConverted)
	converted.ConvertedToType, converted.ConvertedToID = new(domain.DocumentQuote), new(quoteID)

	e.repo.EXPECT().FindBookingByDocument(mock.Anything, garageID, domain.DocumentQuote, quoteID).Return(converted, nil)
	e.repo.EXPECT().GetSettings(mock.Anything, garageID).Return(shop(), nil)
	e.visits.EXPECT().Visits(mock.Anything, garageID, mock.Anything).Return(nil, nil)

	got, err := e.srv.GetBookingByDocument(signedIn(t), &bookingv1.GetBookingByDocumentRequest{
		GarageId: garageID, Type: bookingv1.BookingDocumentType_BOOKING_DOCUMENT_TYPE_QUOTE, Id: quoteID,
	})
	require.NoError(t, err)
	assert.Equal(t, bookingID, got.GetId())
	assert.Nil(t, got.GetVisit(), "a document that cannot be read has no visit")

	e = newEnv(t)
	e.repo.EXPECT().FindBookingByDocument(mock.Anything, garageID, domain.DocumentQuote, quoteID).Return(nil, domain.ErrBookingNotFound)

	_, err = e.srv.GetBookingByDocument(signedIn(t), &bookingv1.GetBookingByDocumentRequest{
		GarageId: garageID, Type: bookingv1.BookingDocumentType_BOOKING_DOCUMENT_TYPE_QUOTE, Id: quoteID,
	})
	requireCode(t, err, codes.NotFound)

	_, err = e.srv.GetBookingByDocument(signedIn(t), &bookingv1.GetBookingByDocumentRequest{GarageId: garageID, Id: quoteID})
	requireCode(t, err, codes.InvalidArgument)
}

func TestPublicRescheduleAndCancelRPCs(t *testing.T) {
	t.Parallel()

	token, err := domain.ManageToken(manageKey, bookingID)
	require.NoError(t, err)

	open := func(t *testing.T, b *domain.Booking) *publicEnv {
		t.Helper()

		e := newPublicEnv(t)
		e.repo.EXPECT().FindGarageOfBooking(mock.Anything, bookingID).Return(garageID, nil)
		e.pages.EXPECT().Page(mock.Anything, garageID).Return(card(), nil)
		e.repo.EXPECT().GetSettings(mock.Anything, garageID).Return(openShop(), nil)
		e.repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, mock.Anything).Return(b, nil)
		e.jobs.EXPECT().Named(mock.Anything, garageID, []string{jobID}).Return([]usecase.JobView{{ID: jobID, Name: "Alignment"}}, nil).Maybe()
		e.photos.ExpectedCalls = nil
		e.photos.EXPECT().Count(mock.Anything, garageID, bookingID).Return(0, nil).Maybe()

		return e
	}

	// Cancel.
	e := open(t, stored(domain.StatusConfirmed))
	e.repo.EXPECT().SaveBooking(mock.Anything, mock.Anything).Return(nil)

	cancelled, err := e.public.CancelPublicBooking(t.Context(), &bookingv1.CancelPublicBookingRequest{ManageToken: token, Reason: "Change of plans"})
	require.NoError(t, err)
	assert.Equal(t, bookingv1.BookingStatus_BOOKING_STATUS_CANCELLED, cancelled.GetStatus())
	assert.True(t, cancelled.GetReadOnly())
	assert.False(t, cancelled.GetCanChange())

	// After the window: refused.
	late := stored(domain.StatusConfirmed)
	late.StartsAt, late.EndsAt = now.Add(time.Hour), now.Add(2*time.Hour)
	e = open(t, late)

	_, err = e.public.CancelPublicBooking(t.Context(), &bookingv1.CancelPublicBookingRequest{ManageToken: token})
	requireCode(t, err, codes.FailedPrecondition)

	_, err = e.public.CancelPublicBooking(t.Context(), &bookingv1.CancelPublicBookingRequest{ManageToken: "forged"})
	requireCode(t, err, codes.NotFound)

	// Reschedule.
	e = open(t, stored(domain.StatusConfirmed))
	e.repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).Return(nil)
	e.repo.EXPECT().BlockedOverlapping(mock.Anything, garageID, mock.Anything, mock.Anything).Return(nil, nil)
	e.repo.EXPECT().HeldIntervals(mock.Anything, garageID, mock.Anything, mock.Anything, mock.Anything, bookingID).Return(nil, nil)
	e.repo.EXPECT().SaveBooking(mock.Anything, mock.Anything).Return(nil)

	moved, err := e.public.ReschedulePublicBooking(t.Context(), &bookingv1.ReschedulePublicBookingRequest{
		ManageToken: token, StartsAt: timestamppb.New(at(2, 14, 30)),
	})
	require.NoError(t, err)
	assert.Equal(t, bookingv1.BookingStatus_BOOKING_STATUS_REQUESTED, moved.GetStatus(), "the garage confirms by hand")
	assert.True(t, moved.GetStartsAt().AsTime().Equal(at(2, 14, 30)))
	assert.True(t, moved.GetCanChange())

	_, err = e.public.ReschedulePublicBooking(t.Context(), &bookingv1.ReschedulePublicBookingRequest{ManageToken: token})
	requireCode(t, err, codes.InvalidArgument)
}

func TestCalendarMapsTheVisit(t *testing.T) {
	t.Parallel()

	converted := stored(domain.StatusConverted)
	converted.ConvertedToType, converted.ConvertedToID = new(domain.DocumentRepairOrder), new("ro-1")

	e := newEnv(t)
	e.repo.EXPECT().GetSettings(mock.Anything, garageID).Return(shop(), nil)
	e.repo.EXPECT().ListBookings(mock.Anything, garageID, mock.Anything, mock.Anything, domain.Status("")).Return([]*domain.Booking{converted}, nil)
	e.visits.EXPECT().Visits(mock.Anything, garageID, mock.Anything).Return(map[usecase.DocumentRef]usecase.Visit{
		{Type: domain.DocumentRepairOrder, ID: "ro-1"}: {Document: usecase.DocumentRef{Type: domain.DocumentRepairOrder, ID: "ro-1"}, Status: "done"},
	}, nil)

	cal, err := e.srv.ListBookings(signedIn(t), &bookingv1.ListBookingsRequest{GarageId: garageID, From: "2026-12-03", To: "2026-12-10"})
	require.NoError(t, err)
	require.Len(t, cal.GetData(), 1)
	assert.Equal(t, "done", cal.GetData()[0].GetVisit().GetStatus())
	assert.Equal(t, bookingv1.BookingDocumentType_BOOKING_DOCUMENT_TYPE_REPAIR_ORDER, cal.GetData()[0].GetVisit().GetDocumentType())

	// A document type the proto does not know is no document type.
	e = newEnv(t)
	e.repo.EXPECT().GetSettings(mock.Anything, garageID).Return(shop(), nil)

	odd := stored(domain.StatusConverted)
	odd.ConvertedToType, odd.ConvertedToID = new("invoice"), new("inv-1")

	e.repo.EXPECT().ListBookings(mock.Anything, garageID, mock.Anything, mock.Anything, domain.Status("")).Return([]*domain.Booking{odd}, nil)
	e.visits.EXPECT().Visits(mock.Anything, garageID, mock.Anything).Return(map[usecase.DocumentRef]usecase.Visit{
		{Type: "invoice", ID: "inv-1"}: {Document: usecase.DocumentRef{Type: "invoice", ID: "inv-1"}, Status: "x"},
	}, nil)

	cal, err = e.srv.ListBookings(signedIn(t), &bookingv1.ListBookingsRequest{GarageId: garageID, From: "2026-12-03", To: "2026-12-10"})
	require.NoError(t, err)
	assert.Equal(t, bookingv1.BookingDocumentType_BOOKING_DOCUMENT_TYPE_UNSPECIFIED, cal.GetData()[0].GetVisit().GetDocumentType())
}
