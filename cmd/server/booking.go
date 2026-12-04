package main

import (
	"context"
	"errors"
	"strings"

	bookingDomain "github.com/viettechno/vietgara-backend/internal/booking/domain"
	bookingHandler "github.com/viettechno/vietgara-backend/internal/booking/handler"
	bookingRepository "github.com/viettechno/vietgara-backend/internal/booking/repository"
	bookingUsecase "github.com/viettechno/vietgara-backend/internal/booking/usecase"
	catalogueUsecase "github.com/viettechno/vietgara-backend/internal/catalogue/usecase"
	customerDomain "github.com/viettechno/vietgara-backend/internal/customer/domain"
	customerUsecase "github.com/viettechno/vietgara-backend/internal/customer/usecase"
	"github.com/viettechno/vietgara-backend/internal/platform/audit"
	tenantRepo "github.com/viettechno/vietgara-backend/internal/tenant/repository"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
)

// bookingModule is the wired Booking module (HLD module #19, Release 14.0): the
// settings and holidays, the slots and the staff side of bookings.
type bookingModule struct {
	uc       *bookingUsecase.UseCase
	settings *bookingHandler.SettingsServer
	server   *bookingHandler.Server
}

func buildBooking(
	repo *bookingRepository.PostgresRepository,
	garages *tenantRepo.PostgresGarageRepository,
	customers *customerUsecase.CustomerUseCase,
	vehicles *customerUsecase.VehicleUseCase,
	catalogue *catalogueUsecase.UseCase,
	auditLog *audit.Logger,
) *bookingModule {
	uc := bookingUsecase.New(bookingUsecase.Deps{
		Repo:      repo,
		Garages:   bookingGarages{garages: garages},
		Customers: bookingCustomers{customers: customers, vehicles: vehicles},
		Jobs:      bookingJobs{jobs: catalogue},
		Audit:     auditLog,
	})

	return &bookingModule{uc: uc, settings: bookingHandler.NewSettingsServer(uc), server: bookingHandler.NewServer(uc)}
}

// bookingGarages gives Booking the garage's time zone.
type bookingGarages struct {
	garages *tenantRepo.PostgresGarageRepository
}

func (a bookingGarages) Timezone(ctx context.Context, garageID string) (string, error) {
	garage, err := a.garages.FindByID(ctx, garageID)
	if err != nil {
		return "", err
	}

	return garage.Timezone, nil
}

// bookingJobs gives Booking the job catalogue: a booking names active jobs.
type bookingJobs struct {
	jobs *catalogueUsecase.UseCase
}

func (a bookingJobs) CheckActive(ctx context.Context, garageID string, ids []string) error {
	for _, id := range ids {
		job, err := a.jobs.GetJob(ctx, garageID, id)
		if appErr, ok := apperror.As(err); ok && appErr.Code == apperror.CodeNotFound {
			return bookingDomain.ErrJobNotFound
		}

		if err != nil {
			return err
		}

		if !job.IsActive {
			return bookingDomain.ErrJobInactive
		}
	}

	return nil
}

// bookingCustomers gives Booking the customers and vehicles of the garage, and
// creates the walk-in customer of a manual booking (FR-CUS-01).
type bookingCustomers struct {
	customers *customerUsecase.CustomerUseCase
	vehicles  *customerUsecase.VehicleUseCase
}

func (a bookingCustomers) Customer(ctx context.Context, garageID, customerID string) (bookingUsecase.CustomerView, error) {
	c, err := a.customers.Get(ctx, garageID, customerID)
	if isNotFound(err) {
		return bookingUsecase.CustomerView{}, bookingDomain.ErrCustomerNotFound
	}

	if err != nil {
		return bookingUsecase.CustomerView{}, err
	}

	return customerView(c), nil
}

func (a bookingCustomers) Vehicle(ctx context.Context, garageID, vehicleID string) (bookingUsecase.VehicleView, error) {
	v, err := a.vehicles.Get(ctx, garageID, vehicleID)
	if isNotFound(err) {
		return bookingUsecase.VehicleView{}, bookingDomain.ErrVehicleNotFound
	}

	if err != nil {
		return bookingUsecase.VehicleView{}, err
	}

	return bookingUsecase.VehicleView{ID: v.ID, CustomerID: v.CustomerID, Plate: v.LicensePlate, Active: v.IsActive}, nil
}

func (a bookingCustomers) CreateWalkIn(ctx context.Context, garageID, actorID string, c bookingUsecase.Contact) (bookingUsecase.CustomerView, error) {
	req := customerUsecase.CreateCustomerRequest{GarageID: garageID, ActorID: actorID, FullName: c.Name}

	if c.Phone != "" {
		req.Phone = &c.Phone
	}

	if c.Email != "" {
		req.Email = &c.Email
	}

	created, err := a.customers.Create(ctx, req)
	if err != nil {
		return bookingUsecase.CustomerView{}, err
	}

	return customerView(created), nil
}

// VehicleByPlate finds the customer's vehicle by its plate, ignoring
// separators and case, and creates it when the customer has none.
func (a bookingCustomers) VehicleByPlate(
	ctx context.Context, garageID, actorID, customerID, plate string,
) (bookingUsecase.VehicleView, error) {
	key := customerDomain.LicensePlateKey(plate)

	for page := 1; ; page++ {
		res, err := a.vehicles.List(ctx, customerUsecase.ListVehiclesRequest{
			Page: page, PageSize: customerUsecase.MaxPageSize,
			GarageID: garageID, CustomerID: customerID, IncludeInactive: true,
		})
		if err != nil {
			return bookingUsecase.VehicleView{}, err
		}

		for _, v := range res.Items {
			if customerDomain.LicensePlateKey(v.LicensePlate) != key {
				continue
			}

			if !v.IsActive {
				return bookingUsecase.VehicleView{}, bookingDomain.ErrVehicleInactive
			}

			return bookingUsecase.VehicleView{ID: v.ID, CustomerID: v.CustomerID, Plate: v.LicensePlate, Active: true}, nil
		}

		if len(res.Items) == 0 || page*res.PageSize >= res.Total {
			break
		}
	}

	v, err := a.vehicles.Create(ctx, customerUsecase.CreateVehicleRequest{
		GarageID: garageID, ActorID: actorID, CustomerID: customerID, LicensePlate: strings.TrimSpace(plate),
	})
	if err != nil {
		return bookingUsecase.VehicleView{}, err
	}

	return bookingUsecase.VehicleView{ID: v.ID, CustomerID: v.CustomerID, Plate: v.LicensePlate, Active: true}, nil
}

func customerView(c *customerDomain.Customer) bookingUsecase.CustomerView {
	return bookingUsecase.CustomerView{ID: c.ID, Name: c.FullName, Email: c.Email, Phone: c.Phone, Locale: c.Locale, Active: c.IsActive}
}

func isNotFound(err error) bool {
	var appErr *apperror.AppError

	return errors.As(err, &appErr) && appErr.Code == apperror.CodeNotFound
}
