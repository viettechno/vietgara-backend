package booking_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	bookingv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/booking/v1"
	cataloguev1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/catalogue/v1"
	commonv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/common/v1"
	quotev1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/quote/v1"
	repairorderv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/repairorder/v1"
	tenantv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/tenant/v1"

	"github.com/viettechno/vietgara-backend/testing/blackbox/fixture"
)

const (
	toQuote       = bookingv1.BookingDocumentType_BOOKING_DOCUMENT_TYPE_QUOTE
	toRepairOrder = bookingv1.BookingDocumentType_BOOKING_DOCUMENT_TYPE_REPAIR_ORDER
)

// prices of the catalogue the conversion scenarios read.
const (
	alignmentPrice = 200_000
	paintPrice     = 350_000
	oilPrice       = 90_000
)

// conversion is a garage with two jobs in its catalogue: the kit's wheel alignment
// (labor only) and a spray paint job that suggests a part and a hidden consumable.
type conversion struct {
	*kit

	PaintJobID string
	Oil, Rag   *cataloguev1.Part
}

func newConversion(t *testing.T, label string) *conversion {
	t.Helper()

	ctx := t.Context()
	c := &conversion{kit: newKit(t, label)}
	api := c.Owner.API
	litre := fixture.NewUnit(t, api, c.GarageID, "Litre", "l")

	c.Oil = fixture.NewPart(t, api, c.GarageID, "OIL-"+uuid.NewString()[:6], "Engine oil", litre, fixture.WithPrice(oilPrice))
	c.Rag = fixture.NewPart(t, api, c.GarageID, "RAG-"+uuid.NewString()[:6], "Shop rag", litre, fixture.WithPrice(1_000))

	paint, err := api.CreateJob(ctx, c.GarageID, &cataloguev1.Job{
		Name: "QA Spray paint " + label, LaborPrice: paintPrice, DurationMinutes: 120,
		Parts: []*cataloguev1.JobPart{
			{PartId: c.Oil.GetId(), Quantity: "2"},
			{PartId: c.Rag.GetId(), Quantity: "1", NonBillable: true},
		},
	})
	require.NoError(t, err)

	c.PaintJobID = paint.GetId()

	return c
}

// book makes a confirmed staff booking of both jobs for the kit's customer and vehicle.
func (c *conversion) book(t *testing.T, start time.Time) *bookingv1.Booking {
	t.Helper()

	req := c.request(start, false)
	req.JobIds = []string{c.JobID, c.PaintJobID}

	b, err := c.Owner.API.WithIdempotencyKey(uuid.NewString()).CreateBooking(t.Context(), c.GarageID, req)
	require.NoError(t, err)

	return b
}

// convert converts as the owner, with a fresh Idempotency-Key.
func (c *conversion) convert(t *testing.T, id string, target bookingv1.BookingDocumentType) (*bookingv1.Booking, error) {
	t.Helper()

	return c.Owner.API.WithIdempotencyKey(uuid.NewString()).ConvertBooking(t.Context(), c.GarageID, id, target)
}

// Scenario: E2E-BKG-034: a confirmed booking is converted to a quote for its customer
// and vehicle, with one labor line per job at the catalogue price, the suggested part
// at its current price, a hidden consumable that is not billed, and the description as
// the note; the booking becomes converted with its link, and arrived.
func TestConvertAConfirmedBookingToAQuote(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	c := newConversion(t, "bkg034")
	api := c.Owner.API
	booking := c.book(t, at(workingDay(1), 10, 0))
	require.Nil(t, booking.GetArrivedAt())

	// A price changes after the booking: the quote takes the current one.
	_, err := api.UpdateJob(ctx, c.GarageID, c.PaintJobID, &cataloguev1.Job{LaborPrice: paintPrice + 50_000}, "labor_price")
	require.NoError(t, err)

	converted, err := c.convert(t, booking.GetId(), toQuote)
	require.NoError(t, err)

	assert.Equal(t, bookingv1.BookingStatus_BOOKING_STATUS_CONVERTED, converted.GetStatus())
	assert.Equal(t, "quote", converted.GetConvertedToType())
	assert.NotEmpty(t, converted.GetConvertedToId())
	assert.NotNil(t, converted.GetArrivedAt(), "converting from confirmed sets arrived_at (D8)")
	assert.Equal(t, "Pulls to the left", converted.GetDescription(), "the booking keeps its own")

	quote, err := api.GetQuote(ctx, c.GarageID, converted.GetConvertedToId())
	require.NoError(t, err)
	assert.Equal(t, c.CustomerID, quote.GetCustomerId())
	assert.Equal(t, c.VehicleID, quote.GetVehicleId())
	assert.Equal(t, "Pulls to the left", quote.GetNotes(), "the description is the note")
	assert.Equal(t, quotev1.QuoteStatus_QUOTE_STATUS_DRAFT, quote.GetStatus())

	require.Len(t, quote.GetLines(), 4)

	alignment, paint, oil, rag := quote.GetLines()[0], quote.GetLines()[1], quote.GetLines()[2], quote.GetLines()[3]

	assert.Equal(t, quotev1.QuoteItemType_QUOTE_ITEM_TYPE_LABOR, alignment.GetItemType())
	assert.EqualValues(t, alignmentPrice, alignment.GetUnitPrice())
	assert.Equal(t, c.JobID, alignment.GetJobId())

	assert.Equal(t, quotev1.QuoteItemType_QUOTE_ITEM_TYPE_LABOR, paint.GetItemType())
	assert.EqualValues(t, paintPrice+50_000, paint.GetUnitPrice(), "the labor price of today")
	assert.Equal(t, c.PaintJobID, paint.GetJobId())

	assert.Equal(t, quotev1.QuoteItemType_QUOTE_ITEM_TYPE_PART, oil.GetItemType())
	assert.Equal(t, c.Oil.GetId(), oil.GetItemRefId())
	assert.Equal(t, "2", oil.GetQuantity())
	assert.EqualValues(t, oilPrice, oil.GetUnitPrice(), "the suggested part at its current price")
	assert.False(t, oil.GetNonBillable())

	assert.True(t, rag.GetNonBillable(), "a hidden consumable stays hidden (FR-CAT-08)")
	assert.Zero(t, rag.GetUnitPrice())

	assert.EqualValues(t, alignmentPrice+paintPrice+50_000+2*oilPrice, quote.GetTotalAmount())

	// The booking carries the link on a read.
	got, err := api.GetBooking(ctx, c.GarageID, booking.GetId())
	require.NoError(t, err)
	assert.Equal(t, converted.GetConvertedToId(), got.GetConvertedToId())
	require.NotNil(t, got.GetVisit(), "the visit of a quote is the quote's own status")
	assert.Equal(t, toQuote, got.GetVisit().GetDocumentType())
	assert.Equal(t, "draft", got.GetVisit().GetStatus())

	// It still holds its slot: the vehicle is in the shop (D33).
	assert.EqualValues(t, 1, c.slotAt(t, at(workingDay(1), 10, 0)).GetTaken())
}

// Scenario: E2E-BKG-035: an arrived booking is converted to a repair order with the
// customer's vehicle and the jobs; converting again, to anything, is refused with
// BOOKING_ALREADY_CONVERTED and creates no second document; a retried request with
// the same Idempotency-Key is answered from the first.
func TestConvertAnArrivedBookingToARepairOrderOnce(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	c := newConversion(t, "bkg035")
	api := c.Owner.API
	booking := c.book(t, at(workingDay(1), 10, 0))

	arrived, err := api.MarkBookingArrived(ctx, c.GarageID, booking.GetId())
	require.NoError(t, err)

	key := uuid.NewString()

	first, err := api.WithIdempotencyKey(key).ConvertBooking(ctx, c.GarageID, booking.GetId(), toRepairOrder)
	require.NoError(t, err)
	assert.Equal(t, "repair_order", first.GetConvertedToType())
	assert.WithinDuration(t, arrived.GetArrivedAt().AsTime(), first.GetArrivedAt().AsTime(), time.Millisecond, "an arrived booking keeps its arrival")

	order, err := api.GetRepairOrder(ctx, c.GarageID, first.GetConvertedToId())
	require.NoError(t, err)
	assert.Equal(t, c.VehicleID, order.GetVehicleId())
	require.Len(t, order.GetLines(), 4, "the jobs and their parts, as the quote would have them")
	assert.Equal(t, c.JobID, order.GetLines()[0].GetJobId())
	assert.True(t, order.GetLines()[3].GetNonBillable())
	assert.Equal(t, repairorderv1.RepairOrderStatus_REPAIR_ORDER_STATUS_OPEN, order.GetStatus())

	// The same key again is the same answer.
	again, err := api.WithIdempotencyKey(key).ConvertBooking(ctx, c.GarageID, booking.GetId(), toRepairOrder)
	require.NoError(t, err)
	assert.Equal(t, first.GetConvertedToId(), again.GetConvertedToId())

	// Another request, to a quote or to an order, is refused.
	for _, target := range []bookingv1.BookingDocumentType{toQuote, toRepairOrder} {
		_, err = c.convert(t, booking.GetId(), target)
		fixture.RequireAPIError(t, err, http.StatusConflict, "BOOKING_ALREADY_CONVERTED")
	}

	orders, err := api.ListRepairOrders(ctx, c.GarageID)
	require.NoError(t, err)
	assert.Len(t, orders, 1, "no second document")

	quotes, err := api.ListQuotes(ctx, c.GarageID)
	require.NoError(t, err)
	assert.Empty(t, quotes)

	// A booking that is not confirmed or arrived cannot be converted, and the target is required.
	waiting := c.waiting(t, at(workingDay(2), 10, 0))
	_, err = c.convert(t, waiting.GetId(), toQuote)
	fixture.RequireAPIError(t, err, http.StatusConflict, "BOOKING_INVALID_TRANSITION")

	other := c.book(t, at(workingDay(2), 14, 30))
	_, err = c.convert(t, other.GetId(), bookingv1.BookingDocumentType_BOOKING_DOCUMENT_TYPE_UNSPECIFIED)
	fixture.RequireAPIError(t, err, http.StatusUnprocessableEntity, "VALIDATION_ERROR")

	// Without an Idempotency-Key the call is refused.
	_, err = api.ConvertBooking(ctx, c.GarageID, other.GetId(), toQuote)
	require.Error(t, err)
}

// Scenario: E2E-BKG-036: a conversion that the plan's daily limit refuses leaves the
// booking unchanged: still arrived, with no link.
func TestAConversionRefusedByTheDailyLimitLeavesTheBooking(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	c := newConversion(t, "bkg036")
	api := c.Owner.API

	booking := c.book(t, at(workingDay(1), 10, 0))
	_, err := api.MarkBookingArrived(ctx, c.GarageID, booking.GetId())
	require.NoError(t, err)

	// One transaction a day, and the order below uses it.
	fixture.LimitedPlan(t, c.Owner, 1)
	c.OpenOrder(t)

	_, err = c.convert(t, booking.GetId(), toRepairOrder)
	fixture.RequireAPIError(t, err, http.StatusPaymentRequired, "PLAN_LIMIT_REACHED")

	got, err := api.GetBooking(ctx, c.GarageID, booking.GetId())
	require.NoError(t, err)
	assert.Equal(t, bookingv1.BookingStatus_BOOKING_STATUS_ARRIVED, got.GetStatus())
	assert.Empty(t, got.GetConvertedToId())
	assert.Empty(t, got.GetConvertedToType())
	assert.Nil(t, got.GetVisit())

	orders, err := api.ListRepairOrders(ctx, c.GarageID)
	require.NoError(t, err)
	assert.Len(t, orders, 1, "only the one that used the limit")
}

// Scenario: E2E-BKG-037: the booking shows the progress of its repair order (waiting, in
// service, done) in the calendar list as well as on a read, and the repair order or
// quote finds its booking for the "From booking" link, a repair order made from the
// quote of a booking as well.
func TestTheVisitStatusAndTheLinkBack(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	c := newConversion(t, "bkg037")
	api := c.Owner.API
	day := at(workingDay(1), 10, 0)

	booking := c.book(t, day)
	converted, err := c.convert(t, booking.GetId(), toRepairOrder)
	require.NoError(t, err)

	orderID := converted.GetConvertedToId()
	require.NotNil(t, converted.GetVisit())
	assert.Equal(t, "waiting", converted.GetVisit().GetStatus())
	assert.Equal(t, orderID, converted.GetVisit().GetDocumentId())

	visit := func() *bookingv1.BookingVisit {
		t.Helper()

		got, err := api.GetBooking(ctx, c.GarageID, booking.GetId())
		require.NoError(t, err)

		list, err := api.ListBookings(ctx, c.GarageID, dateOf(workingDay(1)), next(workingDay(1)), bookingv1.BookingStatus_BOOKING_STATUS_UNSPECIFIED)
		require.NoError(t, err)
		require.Len(t, list.GetData(), 1)
		assert.Equal(t, got.GetVisit().GetStatus(), list.GetData()[0].GetVisit().GetStatus(), "the calendar list says the same")

		return got.GetVisit()
	}

	assert.Equal(t, "waiting", visit().GetStatus())

	order, err := api.GetRepairOrder(ctx, c.GarageID, orderID)
	require.NoError(t, err)

	// A line in progress: the order is in service.
	_, err = api.UpdateRepairOrderLine(ctx, c.GarageID, orderID, order.GetLines()[0].GetId(),
		&repairorderv1.RepairOrderLine{Status: repairorderv1.RepairOrderLineStatus_REPAIR_ORDER_LINE_STATUS_IN_PROGRESS})
	require.NoError(t, err)
	assert.Equal(t, "in_service", visit().GetStatus())

	// Every billable line done: the order is completed, so the visit is done.
	for _, line := range order.GetLines() {
		if line.GetNonBillable() {
			continue
		}

		_, err = api.UpdateRepairOrderLine(ctx, c.GarageID, orderID, line.GetId(),
			&repairorderv1.RepairOrderLine{Status: repairorderv1.RepairOrderLineStatus_REPAIR_ORDER_LINE_STATUS_COMPLETED})
		require.NoError(t, err)
	}

	assert.Equal(t, "done", visit().GetStatus())

	// The repair order finds its booking.
	from, err := api.GetBookingByDocument(ctx, c.GarageID, toRepairOrder, orderID)
	require.NoError(t, err)
	assert.Equal(t, booking.GetId(), from.GetId())

	_, err = api.GetBookingByDocument(ctx, c.GarageID, toQuote, orderID)
	fixture.RequireAPIError(t, err, http.StatusNotFound, "NOT_FOUND")

	_, err = api.GetBookingByDocument(ctx, c.GarageID, toRepairOrder, uuid.NewString())
	fixture.RequireAPIError(t, err, http.StatusNotFound, "NOT_FOUND")

	_, err = api.GetBookingByDocument(ctx, c.GarageID, bookingv1.BookingDocumentType_BOOKING_DOCUMENT_TYPE_UNSPECIFIED, orderID)
	fixture.RequireAPIError(t, err, http.StatusUnprocessableEntity, "VALIDATION_ERROR")

	_, err = api.GetBookingByDocument(ctx, c.GarageID, toRepairOrder, "not-an-id")
	fixture.RequireAPIError(t, err, http.StatusUnprocessableEntity, "VALIDATION_ERROR")
}

// Scenario: E2E-BKG-037 (partial): a booking converted to a quote shows the quote's status
// until the quote becomes a repair order, then follows the order; the quote and the
// order made from it both find the booking.
func TestAQuoteThatBecomesAnOrderIsFollowedThroughIt(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	c := newConversion(t, "bkg037-quote")
	api := c.Owner.API

	_, err := api.UpdateGarage(ctx, c.GarageID, &tenantv1.Garage{
		DefaultQuoteApprovalMode: commonv1.QuoteApprovalMode_QUOTE_APPROVAL_MODE_MANUAL,
	}, "default_quote_approval_mode")
	require.NoError(t, err)

	booking := c.book(t, at(workingDay(1), 10, 0))
	converted, err := c.convert(t, booking.GetId(), toQuote)
	require.NoError(t, err)

	quoteID := converted.GetConvertedToId()

	status := func() *bookingv1.BookingVisit {
		t.Helper()

		got, err := api.GetBooking(ctx, c.GarageID, booking.GetId())
		require.NoError(t, err)
		require.NotNil(t, got.GetVisit())

		return got.GetVisit()
	}

	assert.Equal(t, "draft", status().GetStatus())

	_, err = api.SendQuote(ctx, c.GarageID, quoteID)
	require.NoError(t, err)
	assert.Equal(t, "sent", status().GetStatus())

	quote, err := api.GetQuote(ctx, c.GarageID, quoteID)
	require.NoError(t, err)

	var decisions []*quotev1.QuoteLineDecisionInput

	for _, line := range quote.GetLines() {
		if !line.GetNonBillable() {
			decisions = append(decisions, &quotev1.QuoteLineDecisionInput{LineId: line.GetId(), Approved: true})
		}
	}

	_, err = api.RecordQuoteDecision(ctx, c.GarageID, quoteID, decisions...)
	require.NoError(t, err)
	assert.Equal(t, "approved", status().GetStatus())

	order, err := api.ConvertQuote(ctx, c.GarageID, quoteID)
	require.NoError(t, err)

	v := status()
	assert.Equal(t, toRepairOrder, v.GetDocumentType(), "the quote became an order: its progress is the order's")
	assert.Equal(t, order.GetRepairOrderId(), v.GetDocumentId())
	assert.Equal(t, "waiting", v.GetStatus())

	for _, doc := range []struct {
		kind bookingv1.BookingDocumentType
		id   string
	}{{toQuote, quoteID}, {toRepairOrder, order.GetRepairOrderId()}} {
		from, err := api.GetBookingByDocument(ctx, c.GarageID, doc.kind, doc.id)
		require.NoError(t, err, doc.kind)
		assert.Equal(t, booking.GetId(), from.GetId(), doc.kind)
	}
}
