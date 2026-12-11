package usecase

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"

	"github.com/viettechno/vietgara-backend/internal/customer/domain"
	"github.com/viettechno/vietgara-backend/pkg/email"
	"github.com/viettechno/vietgara-backend/pkg/phone"
)

// WalkInRequest is a visitor whose e-mail was verified (Booking, LLD 12.6): the
// name and the phone are only typed.
type WalkInRequest struct {
	GarageID string
	FullName string
	// Email is verified; Phone may be empty.
	Email  string
	Phone  string
	Locale string
}

// WalkInResult is the customer a verified visitor is matched to.
type WalkInResult struct {
	Customer *domain.Customer
	Created  bool
	// PhoneOwnerID is the customer that owns the typed phone, set when it was
	// left off the new customer (D35).
	PhoneOwnerID string
}

// ResolveWalkIn finds the garage's customer with the verified e-mail, or creates a
// walk-in customer (FR-CUS-01, LLD 12.6 D7). The e-mail decides: a customer with
// it is reused as it is, deactivated or not, and nothing of the visitor is written
// over it. Otherwise a customer is inserted with ON CONFLICT DO NOTHING on the
// e-mail index and selected again if another request won, so two verifications of
// one e-mail end on one customer. An unverified phone never takes over a profile:
// when another customer has it, the new customer gets no phone and the result
// names the owner for staff.
func (uc *CustomerUseCase) ResolveWalkIn(ctx context.Context, req WalkInRequest) (*WalkInResult, error) {
	const op = "resolve walk-in customer"

	normalized, err := email.Normalize(req.Email)
	if err != nil {
		return nil, toAppError(op, err)
	}

	if existing, err := uc.customers.FindByEmail(ctx, req.GarageID, normalized); err == nil {
		return &WalkInResult{Customer: existing}, nil
	} else if !errors.Is(err, domain.ErrCustomerNotFound) {
		return nil, toAppError(op, err)
	}

	c, err := uc.newWalkIn(req, normalized)
	if err != nil {
		return nil, toAppError(op, err)
	}

	res := &WalkInResult{Customer: c, Created: true}

	inserted, err := uc.customers.InsertIfEmailFree(ctx, c)
	if errors.Is(err, domain.ErrPhoneTaken) {
		res.PhoneOwnerID, c.Phone = uc.phoneOwner(ctx, req.GarageID, req.Phone), nil
		inserted, err = uc.customers.InsertIfEmailFree(ctx, c)
	}

	if err != nil {
		return nil, toAppError(op, err)
	}

	if !inserted {
		// Another request took the e-mail first: end on its customer.
		existing, err := uc.customers.FindByEmail(ctx, req.GarageID, normalized)
		if err != nil {
			return nil, toAppError(op, err)
		}

		return &WalkInResult{Customer: existing}, nil
	}

	return res, nil
}

// newWalkIn builds the customer, with the phone when it is usable.
func (uc *CustomerUseCase) newWalkIn(req WalkInRequest, normalizedEmail string) (*domain.Customer, error) {
	c := &domain.Customer{ID: uuid.NewString(), GarageID: req.GarageID, IsActive: true}

	locale := req.Locale
	address := normalizedEmail
	fields := customerFields{FullName: &req.FullName, Email: &address, Locale: &locale}

	if v := strings.TrimSpace(req.Phone); v != "" {
		fields.Phone = &v
	}

	if err := fields.apply(c); err != nil {
		return nil, err
	}

	c.RecordConsent(false, uc.opts.now().UTC(), "")

	return c, nil
}

// phoneOwner returns the id of the customer that owns the phone, empty when it
// cannot be found.
func (uc *CustomerUseCase) phoneOwner(ctx context.Context, garageID, rawPhone string) string {
	normalized, err := phone.Normalize(rawPhone)
	if err != nil {
		return ""
	}

	owner, err := uc.customers.FindByPhone(ctx, garageID, normalized)
	if err != nil {
		return ""
	}

	return owner.ID
}

// ResolveByPlate finds the vehicle with the plate among the garage's, or creates
// it for the customer (LLD 12.6). It returns nil when another customer's vehicle
// has the plate, or when the customer's own vehicle was deactivated: a plate
// identifies one vehicle in a garage, and the booking keeps the plate as typed.
// A deactivated vehicle is neither linked nor reactivated here, as the staff path
// refuses it too (ErrVehicleInactive of Booking).
func (uc *VehicleUseCase) ResolveByPlate(ctx context.Context, garageID, customerID, plate string) (*domain.Vehicle, error) {
	const op = "resolve vehicle by plate"

	normalized, err := domain.NormalizeLicensePlate(plate)
	if err != nil {
		return nil, toAppError(op, err)
	}

	key := domain.LicensePlateKey(normalized)

	// usable is the vehicle when it is the customer's and active, else nil.
	usable := func(v *domain.Vehicle) *domain.Vehicle {
		if v.CustomerID != customerID || !v.IsActive {
			return nil
		}

		return v
	}

	own := func() (*domain.Vehicle, error) {
		v, err := uc.vehicles.FindByPlateKey(ctx, garageID, key)
		if errors.Is(err, domain.ErrVehicleNotFound) {
			return nil, nil //nolint:nilnil // no vehicle has the plate
		}

		if err != nil {
			return nil, toAppError(op, err)
		}

		return usable(v), nil
	}

	if existing, err := uc.vehicles.FindByPlateKey(ctx, garageID, key); err == nil {
		return usable(existing), nil
	} else if !errors.Is(err, domain.ErrVehicleNotFound) {
		return nil, toAppError(op, err)
	}

	v := &domain.Vehicle{ID: uuid.NewString(), GarageID: garageID, CustomerID: customerID, LicensePlate: normalized}

	inserted, err := uc.vehicles.InsertIfPlateFree(ctx, v)
	if err != nil {
		return nil, toAppError(op, err)
	}

	if !inserted {
		return own()
	}

	return v, nil
}
