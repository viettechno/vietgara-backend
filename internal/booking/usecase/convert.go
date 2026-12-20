package usecase

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
	"github.com/viettechno/vietgara-backend/internal/platform/access"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
)

// ConvertRequest is the input of Convert.
type ConvertRequest struct {
	GarageID  string
	BookingID string
	ActorID   string
	// Target is domain.DocumentQuote or domain.DocumentRepairOrder.
	Target string
}

// targetPermission is what the caller needs besides booking.write to create the
// document of target (LLD 12.7, D8): the RPC policy is fixed per method, so the
// use case checks it from the caller's access.
func targetPermission(target string) (access.Permission, bool) {
	switch target {
	case domain.DocumentQuote:
		return access.QuoteWrite, true
	case domain.DocumentRepairOrder:
		return access.RepairOrderWrite, true
	default:
		return "", false
	}
}

// Convert turns a confirmed or arrived booking into a quote or repair order
// (FR-BKG-07, D8, LLD 12.9). The document is created for the booking's customer
// and vehicle in the caller's transaction, so a refusal of the plan's daily limit
// (or any other failure) leaves the booking as it was; the row lock on the
// booking serializes two conversions, and the second is refused with
// BOOKING_ALREADY_CONVERTED. A confirmed booking arrives with the conversion.
func (uc *UseCase) Convert(ctx context.Context, req ConvertRequest) (BookingView, error) {
	perm, ok := targetPermission(req.Target)
	if !ok {
		return BookingView{}, apperror.Validation("target", apperror.IssueRequired, "target is QUOTE or REPAIR_ORDER")
	}

	if caller, ok := access.FromContext(ctx); !ok || !caller.Has(perm) {
		return BookingView{}, apperror.New(apperror.CodePermissionDenied, "missing permission "+string(perm))
	}

	b, err := uc.find(ctx, req.GarageID, req.BookingID, true)
	if err != nil {
		return BookingView{}, err
	}

	if err := b.CheckConvertible(); err != nil {
		return BookingView{}, toAppError("convert booking", err)
	}

	// A deactivated customer is refused until staff reactivate them (D7); a booking
	// is converted for a customer, which a verified or staff booking always has.
	if b.CustomerID == nil {
		return BookingView{}, toAppError("convert booking", domain.ErrCustomerNotFound)
	}

	if err := uc.requireActiveCustomer(ctx, b); err != nil {
		return BookingView{}, toAppError("convert booking", err)
	}

	vehicleID, err := uc.vehicleOf(ctx, b, req.ActorID)
	if err != nil {
		return BookingView{}, toAppError("convert booking", err)
	}

	technicianID, err := uc.technicianToCarry(ctx, b)
	if err != nil {
		return BookingView{}, toAppError("convert booking", err)
	}

	documentID, err := uc.documents.Create(ctx, DocumentRequest{
		GarageID: b.GarageID, ActorID: req.ActorID, Type: req.Target, CustomerID: *b.CustomerID, VehicleID: vehicleID,
		JobIDs: b.JobIDs, Note: strings.TrimSpace(b.Description), TechnicianID: technicianID,
	})
	if err != nil {
		return BookingView{}, toAppError("convert booking", err)
	}

	before := bookingAudit(b)

	if err := b.Convert(req.Target, documentID, uc.now()); err != nil {
		return BookingView{}, toAppError("convert booking", err)
	}

	b.VehicleID = &vehicleID

	return uc.save(ctx, req.GarageID, req.ActorID, ActionConverted, b, before, func(b *domain.Booking) error {
		return uc.publish(ctx, EventConverted, req.ActorID, "", b)
	})
}

// vehicleOf returns the booking's vehicle, which must be active. A public
// booking whose plate was not linked to a vehicle (it belongs to another
// customer, or a deactivated one) takes the customer's vehicle of that plate,
// created when they have none; the customer module refuses a plate another
// customer owns.
func (uc *UseCase) vehicleOf(ctx context.Context, b *domain.Booking, actorID string) (string, error) {
	if b.VehicleID != nil {
		v, err := uc.customers.Vehicle(ctx, b.GarageID, *b.VehicleID)
		if err != nil {
			return "", err
		}

		if !v.Active {
			return "", domain.ErrVehicleInactive
		}

		return v.ID, nil
	}

	v, err := uc.customers.VehicleByPlate(ctx, b.GarageID, actorID, *b.CustomerID, b.VehiclePlate)
	if err != nil {
		return "", err
	}

	return v.ID, nil
}

// ByDocument returns the booking that was converted to the quote or repair order,
// for the "From booking" link of their screens (D14, FR-BKG-11). A repair order
// made from a quote that came from a booking finds that booking too.
func (uc *UseCase) ByDocument(ctx context.Context, garageID, documentType, documentID string) (BookingView, error) {
	if documentType != domain.DocumentQuote && documentType != domain.DocumentRepairOrder {
		return BookingView{}, apperror.Validation("type", apperror.IssueRequired, "type is QUOTE or REPAIR_ORDER")
	}

	if _, err := uuid.Parse(documentID); err != nil {
		return BookingView{}, apperror.Validation("id", apperror.IssueInvalid, "id is the id of a quote or repair order")
	}

	b, err := uc.repo.FindBookingByDocument(ctx, garageID, documentType, documentID)
	if err != nil && errors.Is(err, domain.ErrBookingNotFound) && documentType == domain.DocumentRepairOrder {
		b, err = uc.byQuoteOf(ctx, garageID, documentID)
	}

	if err != nil {
		return BookingView{}, toAppError("find booking by document", err)
	}

	return uc.viewOf(ctx, garageID, b)
}

// byQuoteOf finds the booking of the quote a repair order was made from.
func (uc *UseCase) byQuoteOf(ctx context.Context, garageID, repairOrderID string) (*domain.Booking, error) {
	quoteID, err := uc.visits.SourceQuote(ctx, garageID, repairOrderID)
	if err != nil {
		return nil, err
	}

	if quoteID == "" {
		return nil, domain.ErrBookingNotFound
	}

	return uc.repo.FindBookingByDocument(ctx, garageID, domain.DocumentQuote, quoteID)
}

// technicianToCarry is the booking's technician when they are still the owner or an
// active member of the staff, whom a labor line can be assigned to; otherwise none
// is carried (the person may have left the staff since the booking was made).
func (uc *UseCase) technicianToCarry(ctx context.Context, b *domain.Booking) (string, error) {
	if b.TechnicianID == nil {
		return "", nil
	}

	active, err := uc.staff.Active(ctx, b.GarageID, *b.TechnicianID)
	if err != nil || !active {
		return "", err
	}

	return *b.TechnicianID, nil
}
