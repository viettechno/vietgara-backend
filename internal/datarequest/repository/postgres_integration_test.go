//go:build integration

package repository_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	customerDomain "github.com/viettechno/vietgara-backend/internal/customer/domain"
	customerRepository "github.com/viettechno/vietgara-backend/internal/customer/repository"
	"github.com/viettechno/vietgara-backend/internal/datarequest/domain"
	"github.com/viettechno/vietgara-backend/internal/datarequest/repository"
	"github.com/viettechno/vietgara-backend/internal/datarequest/usecase"
	notificationRepository "github.com/viettechno/vietgara-backend/internal/notification/repository"
	platformdb "github.com/viettechno/vietgara-backend/internal/platform/db"
	"github.com/viettechno/vietgara-backend/internal/platform/db/pgtest"
)

type world struct {
	t         *testing.T
	pg        *pgtest.Postgres
	pool      *platformdb.Pool
	txm       *platformdb.TxManager
	requests  *repository.PostgresRepository
	customers *customerRepository.PostgresCustomerRepository
	owner     string
	garage    string
	other     string
	customer  string
	vehicle   string
}

func newWorld(t *testing.T) *world {
	t.Helper()

	pg := pgtest.StartMigrated(t)
	w := &world{
		t: t, pg: pg, owner: uuid.NewString(), garage: uuid.NewString(), other: uuid.NewString(), customer: uuid.NewString(), vehicle: uuid.NewString(),
	}

	w.exec(`INSERT INTO users (id, email, full_name) VALUES ($1, 'owner@x.test', 'Owner')`, w.owner)
	w.exec(`INSERT INTO garages (id, user_id, name) VALUES ($1, $3, 'Gara A'), ($2, $3, 'Gara B')`, w.garage, w.other, w.owner)

	w.pool = pg.AppPool(t)
	w.txm = platformdb.NewTxManager(w.pool)
	w.requests = repository.NewPostgresRepository(w.pool)
	w.customers = customerRepository.NewPostgresCustomerRepository(w.pool)

	return w
}

func (w *world) exec(query string, args ...any) {
	w.t.Helper()

	_, err := w.pg.Admin.ExecContext(w.t.Context(), query, args...)
	require.NoError(w.t, err)
}

func (w *world) in(garage string, fn func(ctx context.Context)) {
	w.t.Helper()

	require.NoError(w.t, w.txm.WithTransaction(w.t.Context(), platformdb.Scope{UserID: w.owner, GarageID: garage}, func(ctx context.Context) error {
		fn(ctx)

		return nil
	}))
}

// seed adds a customer with an e-mail, a phone, a vehicle, a tax profile, a link, a notification log row and a receivable.
func (w *world) seed(garage, customer, email string) (vehicle string) {
	w.t.Helper()

	vehicle = uuid.NewString()

	w.exec(`INSERT INTO customers (id, garage_id, full_name, phone, email, address) VALUES ($1, $2, 'An Nguyen', $4, $3, '1 Le Loi')`,
		customer, garage, email, "09"+customer[:8])
	w.exec(`INSERT INTO vehicles (id, garage_id, customer_id, license_plate, vin, engine_number) VALUES ($1, $2, $3, $4, 'VIN123', 'ENG1')`,
		vehicle, garage, customer, "51A-"+customer[:5])
	w.exec(`INSERT INTO customer_tax_profiles (garage_id, customer_id, kind, legal_name, tax_id, address, invoice_email, is_default)
		VALUES ($1, $2, 'company', 'Cty An', '0301234567', '1 Le Loi', 'ketoan@an.test', true)`, garage, customer)
	w.exec(`INSERT INTO customer_user_links (garage_id, customer_id, user_id, status, channel, linked_at) VALUES ($1, $2, $3, 'linked', 'otp', now())`,
		garage, customer, w.owner)
	w.exec(`INSERT INTO notification_log (id, channel, template, recipient, status, garage_id, customer_id, type)
		VALUES ($1, 'email', 'payment_received', $2, 'sent', $3, $4, 'payment_received')`, uuid.NewString(), email, garage, customer)

	return vehicle
}

func TestAnonymize_ErasesPersonalDataAndKeepsTheRest(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	vehicle := w.seed(w.garage, w.customer, "an@x.test")
	bystander := uuid.NewString()
	w.seed(w.garage, bystander, "other@x.test")

	var counts customerDomain.AnonymizedCounts

	w.in(w.garage, func(ctx context.Context) {
		var err error

		counts, err = w.customers.Anonymize(ctx, w.garage, w.customer, w.owner)
		require.NoError(t, err)

		// Again: it is gone as far as this operation is concerned.
		_, err = w.customers.Anonymize(ctx, w.garage, w.customer, w.owner)
		require.ErrorIs(t, err, customerDomain.ErrCustomerNotFound)
	})

	assert.Equal(t, customerDomain.AnonymizedCounts{Customers: 1, Vehicles: 1, TaxProfiles: 1}, counts)

	var (
		name                       string
		phone, mail, address       *string
		active                     bool
		anonymizedAt               *time.Time
		plate                      string
		vin, engine                *string
		legal                      string
		taxID, invoiceEmail, taddr *string
		linkStatus                 string
	)

	require.NoError(t, w.pg.Admin.QueryRowContext(t.Context(), `SELECT full_name, phone, email, address, is_active, anonymized_at FROM customers WHERE id = $1`, w.customer).
		Scan(&name, &phone, &mail, &address, &active, &anonymizedAt))
	assert.Equal(t, customerDomain.AnonymizedName, name)
	assert.Nil(t, phone)
	assert.Nil(t, mail)
	assert.Nil(t, address)
	assert.False(t, active)
	assert.NotNil(t, anonymizedAt)

	require.NoError(t, w.pg.Admin.QueryRowContext(t.Context(), `SELECT license_plate, vin, engine_number FROM vehicles WHERE id = $1`, vehicle).Scan(&plate, &vin, &engine))
	assert.Equal(t, customerDomain.AnonymizedPlatePrefix, plate[:len(customerDomain.AnonymizedPlatePrefix)])
	assert.Nil(t, vin)
	assert.Nil(t, engine)

	require.NoError(t, w.pg.Admin.QueryRowContext(t.Context(), `SELECT legal_name, tax_id, address, invoice_email FROM customer_tax_profiles WHERE customer_id = $1`, w.customer).
		Scan(&legal, &taxID, &taddr, &invoiceEmail))
	assert.Equal(t, customerDomain.AnonymizedName, legal)
	assert.Nil(t, taxID)
	assert.Nil(t, taddr)
	assert.Nil(t, invoiceEmail)

	require.NoError(t, w.pg.Admin.QueryRowContext(t.Context(), `SELECT status::text FROM customer_user_links WHERE customer_id = $1`, w.customer).Scan(&linkStatus))
	assert.Equal(t, "unlinked", linkStatus)

	// The bystander is untouched.
	require.NoError(t, w.pg.Admin.QueryRowContext(t.Context(), `SELECT full_name FROM customers WHERE id = $1`, bystander).Scan(&name))
	assert.Equal(t, "An Nguyen", name)

	// The anonymized customer no longer appears under its old e-mail.
	w.in(w.garage, func(ctx context.Context) {
		refs, err := w.customers.FindByEmailAcrossGarages(ctx, "an@x.test")
		require.NoError(t, err)
		assert.Empty(t, refs)

		refs, err = w.customers.FindByEmailAcrossGarages(ctx, "other@x.test")
		require.NoError(t, err)
		assert.Len(t, refs, 1)

		c, err := w.customers.FindByID(ctx, w.garage, w.customer)
		require.NoError(t, err)
		assert.True(t, c.IsAnonymized())

		err = w.customers.SetActive(ctx, w.garage, w.customer, true, w.owner)
		require.ErrorIs(t, err, customerDomain.ErrCustomerNotFound, "an anonymized customer cannot be reactivated")
	})
}

func TestRequests_AreStoredPerGarage(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	w.seed(w.garage, w.customer, "an@x.test")

	id := uuid.NewString()

	w.in(w.garage, func(ctx context.Context) {
		r := &domain.Request{
			ID: id, GarageID: w.garage, CustomerID: w.customer, Type: domain.TypeCorrect, Status: domain.StatusPending, Source: domain.SourceStaff,
			Details: "my phone", RequestedBy: &w.owner, RequestedAt: time.Now().UTC(),
		}
		require.NoError(t, w.requests.Create(ctx, r))

		got, err := w.requests.FindForUpdate(ctx, w.garage, id)
		require.NoError(t, err)
		assert.Equal(t, "my phone", got.Details)

		now := time.Now().UTC()
		got.Status, got.Outcome, got.CompletedAt, got.CompletedBy = domain.StatusCompleted, "Changed phone to 0912345678", &now, &w.owner
		require.NoError(t, w.requests.Save(ctx, got))

		items, total, err := w.requests.List(ctx, w.garage, usecase.Filter{CustomerID: w.customer, Status: domain.StatusCompleted, Limit: 10})
		require.NoError(t, err)
		assert.Equal(t, 1, total)
		assert.Equal(t, "Changed phone to 0912345678", items[0].Outcome)

		waiting := &domain.Request{
			ID: uuid.NewString(), GarageID: w.garage, CustomerID: w.customer, Type: domain.TypeCorrect, Status: domain.StatusPending, Source: domain.SourcePublic,
			Details: "change my plate", RequestedAt: time.Now().UTC(),
		}
		require.NoError(t, w.requests.Create(ctx, waiting))

		require.NoError(t, w.requests.ClearDetails(ctx, w.garage, w.customer))

		closed, err := w.requests.Find(ctx, w.garage, waiting.ID)
		require.NoError(t, err)
		assert.Equal(t, domain.StatusRejected, closed.Status, "a correction still waiting has nothing left to correct")
		assert.Empty(t, closed.Details)
		assert.NotNil(t, closed.CompletedAt)

		again, err := w.requests.Find(ctx, w.garage, id)
		require.NoError(t, err)
		assert.Empty(t, again.Details, "anonymizing clears what the person asked to correct")
		assert.Equal(t, "Cleared when the customer was anonymized", again.Outcome, "a correction's outcome may repeat what was corrected")

		numbers, err := w.requests.Numbers(ctx, w.garage, w.customer)
		require.NoError(t, err)
		assert.Equal(t, usecase.DocumentNumbers{Quotes: []string{}, RepairOrders: []string{}, Settlements: []string{}, PaymentVouchers: []string{}}, numbers)
	})

	// Another garage sees none of it.
	w.in(w.other, func(ctx context.Context) {
		_, err := w.requests.Find(ctx, w.other, id)
		require.ErrorIs(t, err, domain.ErrRequestNotFound)

		_, total, err := w.requests.List(ctx, w.other, usecase.Filter{Limit: 10})
		require.NoError(t, err)
		assert.Zero(t, total)
	})
}

func TestConfirmations_WorkOnceAndExpire(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	ctx := t.Context()
	now := time.Now().UTC()

	confirmation := func(hash, email string, expires, created time.Time) *domain.Confirmation {
		return &domain.Confirmation{
			ID: uuid.NewString(), Email: email, Type: domain.TypeDelete, Details: "d", Locale: "vi", TokenHash: hash, SourceHash: "src",
			ExpiresAt: expires, CreatedAt: created,
		}
	}

	require.NoError(t, w.requests.CreateConfirmation(ctx, confirmation("live", "An@X.test", now.Add(time.Hour), now)))
	require.NoError(t, w.requests.CreateConfirmation(ctx, confirmation("stale", "an@x.test", now.Add(-time.Hour), now.Add(-25*time.Hour))))
	require.NoError(t, w.requests.CreateConfirmation(ctx, confirmation("old", "old@x.test", now.Add(-time.Hour), now.Add(-8*24*time.Hour))))

	n, err := w.requests.CountByEmail(ctx, "AN@x.test", now.Add(-time.Hour))
	require.NoError(t, err)
	assert.Equal(t, 1, n, "the count ignores case and counts only the last hour")

	n, err = w.requests.CountBySource(ctx, "src", now.Add(-48*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, 2, n)

	got, err := w.requests.Consume(ctx, "live", now)
	require.NoError(t, err)
	assert.Equal(t, "An@X.test", got.Email)
	assert.Equal(t, domain.TypeDelete, got.Type)

	_, err = w.requests.Consume(ctx, "live", now)
	require.ErrorIs(t, err, domain.ErrTokenInvalid, "a link works once")

	_, err = w.requests.Consume(ctx, "stale", now)
	require.ErrorIs(t, err, domain.ErrTokenInvalid, "an expired link does not")

	_, err = w.requests.Consume(ctx, "unknown", now)
	require.ErrorIs(t, err, domain.ErrTokenInvalid)

	purged, err := w.requests.PurgeExpired(ctx, now)
	require.NoError(t, err)
	assert.Equal(t, 2, purged, "the two whose link expired; the live one was consumed")
}

func TestFindByEmail_ReachesEveryGarage(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	other := uuid.NewString()

	w.seed(w.garage, w.customer, "Shared@X.test")
	w.seed(w.other, other, "shared@x.test")

	refs, err := w.customers.FindByEmailAcrossGarages(t.Context(), "SHARED@x.test")
	require.NoError(t, err)
	require.Len(t, refs, 2)
	assert.ElementsMatch(t, []string{w.garage, w.other}, []string{refs[0].GarageID, refs[1].GarageID})
}

func TestAnonymizedCustomerKeepsItsVehiclesAndProfilesLocked(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	vehicle := w.seed(w.garage, w.customer, "an@x.test")
	vehicles := customerRepository.NewPostgresVehicleRepository(w.pool)
	profiles := customerRepository.NewPostgresTaxProfileRepository(w.pool)

	var profileID string

	w.in(w.garage, func(ctx context.Context) {
		list, err := profiles.List(ctx, w.garage, w.customer, true)
		require.NoError(t, err)
		require.Len(t, list, 1)

		profileID = list[0].ID

		// Before: a vehicle and a profile can be changed.
		v, err := vehicles.FindByID(ctx, w.garage, vehicle)
		require.NoError(t, err)

		v.VIN = new("NEWVIN")
		require.NoError(t, vehicles.Update(ctx, v))

		_, err = w.customers.Anonymize(ctx, w.garage, w.customer, w.owner)
		require.NoError(t, err)
	})

	w.in(w.garage, func(ctx context.Context) {
		v, err := vehicles.FindByID(ctx, w.garage, vehicle)
		require.NoError(t, err)

		v.VIN, v.LicensePlate = new("REAL-VIN"), "51A-999.99"
		require.ErrorIs(t, vehicles.Update(ctx, v), customerDomain.ErrVehicleNotFound, "the erasure cannot be written back")
		require.ErrorIs(t, vehicles.SetActive(ctx, w.garage, vehicle, true, w.owner), customerDomain.ErrVehicleNotFound)

		p, err := profiles.FindByID(ctx, w.garage, w.customer, profileID)
		require.NoError(t, err)

		p.TaxID = new("0301234567")
		require.ErrorIs(t, profiles.Update(ctx, p), customerDomain.ErrTaxProfileNotFound)
		require.ErrorIs(t, profiles.SetActive(ctx, w.garage, w.customer, profileID, true, w.owner), customerDomain.ErrTaxProfileNotFound)
	})

	var vin *string

	require.NoError(t, w.pg.Admin.QueryRowContext(t.Context(), `SELECT vin FROM vehicles WHERE id = $1`, vehicle).Scan(&vin))
	assert.Nil(t, vin)
}

func TestAnonymizedCustomerCannotBeUpdated(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	w.seed(w.garage, w.customer, "an@x.test")

	w.in(w.garage, func(ctx context.Context) {
		stale, err := w.customers.FindByID(ctx, w.garage, w.customer)
		require.NoError(t, err)

		_, err = w.customers.Anonymize(ctx, w.garage, w.customer, w.owner)
		require.NoError(t, err)

		// A form opened before the erasure is saved after it.
		stale.FullName, stale.Email = "An Nguyen", new("an@x.test")
		require.ErrorIs(t, w.customers.Update(ctx, stale), customerDomain.ErrCustomerNotFound)
	})

	var name string

	require.NoError(t, w.pg.Admin.QueryRowContext(t.Context(), `SELECT full_name FROM customers WHERE id = $1`, w.customer).Scan(&name))
	assert.Equal(t, customerDomain.AnonymizedName, name)
}

func TestNotificationLogRowsLoseTheirRecipientAndErrorText(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	w.seed(w.garage, w.customer, "an@x.test")
	w.exec(`INSERT INTO notification_log (id, channel, template, recipient, status, error, garage_id, customer_id, type)
		VALUES ($1, 'email', 'payment_received', 'an@x.test', 'failed', 'mailbox an@x.test not found', $2, $3, 'payment_received')`, uuid.NewString(), w.garage, w.customer)

	log := notificationRepository.NewPostgresRepository(w.pool)

	w.in(w.garage, func(ctx context.Context) {
		require.NoError(t, log.ClearRecipients(ctx, w.garage, w.customer))
	})

	var leftover int

	require.NoError(t, w.pg.Admin.QueryRowContext(t.Context(),
		`SELECT count(*) FROM notification_log WHERE customer_id = $1 AND (recipient <> '' OR coalesce(error, '') <> '')`, w.customer).Scan(&leftover))
	assert.Zero(t, leftover)
}

// A view request lists what was made for the customer, not what their vehicle
// has since or had before (FR-CUS-05, FR-CUS-09).
func TestNumbers_FollowTheCustomerNotTheVehicle(t *testing.T) {
	w := newWorld(t)
	seller, buyer, order, settlement := w.customer, uuid.NewString(), uuid.NewString(), uuid.NewString()
	vehicle := w.seed(w.garage, seller, "seller@x.test")
	w.seed(w.garage, buyer, "buyer@x.test")

	w.exec(`INSERT INTO repair_orders (id, garage_id, vehicle_id, customer_id, customer_name, vehicle_license_plate, number)
		VALUES ($1, $2, $3, $4, 'An', '51A', 'LSC-1')`, order, w.garage, vehicle, seller)
	w.exec(`INSERT INTO settlements (id, garage_id, repair_order_id, vehicle_license_plate, customer_name, number, total_amount)
		VALUES ($1, $2, $3, '51A', 'An', 'QT-1', 1000)`, settlement, w.garage, order)
	w.exec(`UPDATE vehicles SET customer_id = $1 WHERE id = $2`, buyer, vehicle)

	w.in(w.garage, func(ctx context.Context) {
		sold, err := w.requests.Numbers(ctx, w.garage, seller)
		require.NoError(t, err)
		assert.Equal(t, []string{"LSC-1"}, sold.RepairOrders)
		assert.Equal(t, []string{"QT-1"}, sold.Settlements)

		bought, err := w.requests.Numbers(ctx, w.garage, buyer)
		require.NoError(t, err)
		assert.Empty(t, bought.RepairOrders)
		assert.Empty(t, bought.Settlements)
	})
}
