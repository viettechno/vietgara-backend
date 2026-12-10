package usecase

import (
	"context"

	"github.com/viettechno/vietgara-backend/internal/customer/domain"
)

// ListFilter selects one page of records matching Query.
type ListFilter struct {
	Query  string
	Limit  int
	Offset int
	// IncludeInactive also lists deactivated records (FR-CAT-07); pickers
	// leave it off.
	IncludeInactive bool
}

// VehicleFilter narrows a vehicle listing to one customer when CustomerID
// is set.
type VehicleFilter struct {
	ListFilter

	CustomerID string
}

// CustomerRepository defines the persistence contract for customers. Every
// method only sees live (not soft-deleted) rows of the given garage.
type CustomerRepository interface {
	// Create inserts c; a duplicate phone returns domain.ErrPhoneTaken and a
	// duplicate e-mail, without regard to case, domain.ErrEmailTaken.
	Create(ctx context.Context, c *domain.Customer) error
	// FindByID returns domain.ErrCustomerNotFound when absent.
	FindByID(ctx context.Context, garageID, customerID string) (*domain.Customer, error)
	// Update persists the editable fields of c; a duplicate phone returns
	// domain.ErrPhoneTaken and a duplicate e-mail domain.ErrEmailTaken.
	Update(ctx context.Context, c *domain.Customer) error
	// List returns one page of customers, newest first, and the total count.
	List(ctx context.Context, garageID string, filter ListFilter) ([]*domain.Customer, int, error)
	// SoftDelete returns domain.ErrCustomerNotFound when absent.
	SoftDelete(ctx context.Context, garageID, customerID, deletedBy string) error
	// SetActive deactivates or reactivates a customer, or returns
	// domain.ErrCustomerNotFound.
	SetActive(ctx context.Context, garageID, customerID string, active bool, updatedBy string) error
	// Anonymize erases the personal data of the customer, of its vehicles and
	// of its tax profiles, and ends its link to a user; it returns what it
	// changed, or domain.ErrCustomerNotFound.
	Anonymize(ctx context.Context, garageID, customerID, actorID string) (domain.AnonymizedCounts, error)
	// FindByEmail returns the live customer of the garage, active or not, whose
	// e-mail is email (compared without case), or domain.ErrCustomerNotFound.
	FindByEmail(ctx context.Context, garageID, email string) (*domain.Customer, error)
	// FindByPhone returns the live customer of the garage with the phone, or
	// domain.ErrCustomerNotFound.
	FindByPhone(ctx context.Context, garageID, phone string) (*domain.Customer, error)
	// InsertIfEmailFree inserts c unless another live customer of the garage has
	// its e-mail (ON CONFLICT DO NOTHING), and says whether it did. A phone that
	// another customer has returns domain.ErrPhoneTaken, with the transaction
	// still usable: the insert runs in a savepoint that is rolled back.
	InsertIfEmailFree(ctx context.Context, c *domain.Customer) (bool, error)
	// InactiveIDs returns the ids among customerIDs of the garage's live
	// customers that are deactivated.
	InactiveIDs(ctx context.Context, garageID string, customerIDs []string) ([]string, error)
}

// VehicleRepository defines the persistence contract for vehicles. Every
// method only sees live (not soft-deleted) rows of the given garage.
type VehicleRepository interface {
	// Create inserts v; a duplicate plate returns domain.ErrLicensePlateTaken.
	Create(ctx context.Context, v *domain.Vehicle) error
	// FindByID returns domain.ErrVehicleNotFound when absent.
	FindByID(ctx context.Context, garageID, vehicleID string) (*domain.Vehicle, error)
	// Update persists the editable fields of v; a duplicate plate returns
	// domain.ErrLicensePlateTaken.
	Update(ctx context.Context, v *domain.Vehicle) error
	// List returns one page of vehicles, newest first, and the total count.
	List(ctx context.Context, garageID string, filter VehicleFilter) ([]*domain.Vehicle, int, error)
	// SoftDelete returns domain.ErrVehicleNotFound when absent.
	SoftDelete(ctx context.Context, garageID, vehicleID, deletedBy string) error
	// SoftDeleteByCustomer soft-deletes every vehicle of a customer.
	SoftDeleteByCustomer(ctx context.Context, garageID, customerID, deletedBy string) error
	// SetActive deactivates or reactivates a vehicle, or returns
	// domain.ErrVehicleNotFound.
	SetActive(ctx context.Context, garageID, vehicleID string, active bool, updatedBy string) error
	// IDsByCustomer returns the ids of a customer's live vehicles.
	IDsByCustomer(ctx context.Context, garageID, customerID string) ([]string, error)
	// FindByPlateKey returns the live vehicle of the garage, of any customer,
	// whose plate has the key (domain.LicensePlateKey), or
	// domain.ErrVehicleNotFound.
	FindByPlateKey(ctx context.Context, garageID, key string) (*domain.Vehicle, error)
	// InsertIfPlateFree inserts v unless a live vehicle of the garage has its
	// plate (ON CONFLICT DO NOTHING), and says whether it did.
	InsertIfPlateFree(ctx context.Context, v *domain.Vehicle) (bool, error)
}

// UsageChecker tells whether other modules' live documents (quotes, repair
// orders and, through them, settlements) still refer to a customer or a
// vehicle, which decides between deleting and deactivating it (FR-CAT-07).
// It is implemented in cmd/server over the modules that own the documents,
// so this module imports none of them.
type UsageChecker interface {
	// CustomerInUse reports a live document of the customer, or of one of
	// the customer's vehicles (vehicleIDs).
	CustomerInUse(ctx context.Context, garageID, customerID string, vehicleIDs []string) (bool, error)
	// VehicleInUse reports a live document of the vehicle.
	VehicleInUse(ctx context.Context, garageID, vehicleID string) (bool, error)
	// VehiclesInUse answers VehicleInUse for several vehicles at once: the
	// ids among vehicleIDs that a live document refers to.
	VehiclesInUse(ctx context.Context, garageID string, vehicleIDs []string) (map[string]bool, error)
}
