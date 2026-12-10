package usecase_test

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/notification/domain"
	"github.com/viettechno/vietgara-backend/internal/notification/usecase"
	"github.com/viettechno/vietgara-backend/internal/platform/feature"
)

// planChecker is the plan of a garage: it excludes the features listed, fails
// when err is set, and remembers which features it was asked about.
type planChecker struct {
	excluded []feature.Feature
	err      error

	mu    sync.Mutex
	asked []feature.Feature
}

func (c *planChecker) HasFeature(_ context.Context, _ string, f feature.Feature) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.asked = append(c.asked, f)

	return !slices.Contains(c.excluded, f), c.err
}

// onPlan is the use case of d with a plan that excludes the given features.
func onPlan(d *garageDeps, c *planChecker) *usecase.NotificationUseCase {
	return usecase.NewNotificationUseCase(usecase.Deps{
		Mailer: d.Mailer, Users: d.Users, Log: d.Log, Settings: d.Settings, Suppressions: d.Suppressions, Customers: d.Customers,
		Garages: d.Garages, Staff: d.Staff, Receipts: d.Receipts, Tx: d.Tx, OptOutKey: []byte("test-key"), BaseURL: "https://app.example.com/",
		Features: c, Bookings: d.Bookings,
	})
}

// The e-mails of a feature the plan excludes are skipped and logged as skipped,
// like a type the garage switched off; core e-mails never ask the plan.
func TestEmailsOfAnExcludedFeatureAreSkipped(t *testing.T) {
	t.Parallel()

	stock := `{"part_id":"part-1","part_name":"Lọc dầu","sku":"LD-01","quantity":"3","threshold":"4"}`

	t.Run("low stock needs inventory", func(t *testing.T) {
		t.Parallel()

		_, d := newGarageUseCase(t)
		c := &planChecker{excluded: []feature.Feature{feature.Inventory}}
		uc := onPlan(d, c)
		d.garageReads(domain.Settings{})
		d.Staff.EXPECT().Recipients(mock.Anything, garageID, []string(nil), "inventory.write").Return([]usecase.UserInfo{staffLan()}, nil).Once()
		rows := d.logged()

		require.NoError(t, uc.HandleStockLow(t.Context(), event(garageID, "stock.low", stock)))
		require.Len(t, *rows, 1)
		assert.Equal(t, domain.StatusSkipped, (*rows)[0].Status)
		assert.Equal(t, domain.SkipDisabled, (*rows)[0].SkipReason)
		assert.Equal(t, domain.TypeLowStock, (*rows)[0].Type)
		assert.Equal(t, []feature.Feature{feature.Inventory}, c.asked)
	})

	t.Run("low stock is sent when the plan has inventory", func(t *testing.T) {
		t.Parallel()

		_, d := newGarageUseCase(t)
		uc := onPlan(d, &planChecker{excluded: []feature.Feature{feature.Reports, feature.Receivables}})
		d.garageReads(domain.Settings{})
		d.Staff.EXPECT().Recipients(mock.Anything, garageID, []string(nil), "inventory.write").Return([]usecase.UserInfo{staffLan()}, nil).Once()
		d.notSuppressed("lan@example.com")
		d.sentMessage()
		d.logged()

		require.NoError(t, uc.HandleStockLow(t.Context(), event(garageID, "stock.low", stock)))
	})

	t.Run("a payment reminder needs receivables", func(t *testing.T) {
		t.Parallel()

		_, d := newGarageUseCase(t)
		uc := onPlan(d, &planChecker{excluded: []feature.Feature{feature.Receivables}})
		d.garageReads(domain.Settings{})
		d.Customers.EXPECT().Get(mock.Anything, garageID, customerID).Return(customerAn(), nil).Once()
		rows := d.logged()

		res, err := uc.PaymentReminder(t.Context(), usecase.PaymentReminderRequest{
			GarageID: garageID, CustomerID: customerID, ReceivableID: "rec-1", Number: "QT-0001", Remaining: 600_000,
			DueDate: time.Date(2026, 11, 17, 0, 0, 0, 0, time.UTC), DaysOverdue: 3,
		})
		require.NoError(t, err)
		assert.False(t, res.Sent)
		assert.Equal(t, "DISABLED", res.Reason)
		require.Len(t, *rows, 1)
		assert.Equal(t, domain.StatusSkipped, (*rows)[0].Status)
	})

	t.Run("a core e-mail does not ask the plan", func(t *testing.T) {
		t.Parallel()

		_, d := newGarageUseCase(t)
		c := &planChecker{excluded: feature.Catalogue}
		uc := onPlan(d, c)
		d.garageReads(domain.Settings{})
		d.Customers.EXPECT().Get(mock.Anything, garageID, customerID).Return(customerAn(), nil).Once()
		d.notSuppressed("customer.an@example.com")
		d.sentMessage()
		d.logged()

		assert.True(t, uc.QuoteReady(t.Context(), usecase.QuoteReadyRequest{
			GarageID: garageID, QuoteID: quoteID, CustomerID: customerID, Number: "BG-001", VehiclePlate: "51A-111.11",
			Total: "1.000.000", ApproveURL: "https://app.example.com/public/quotes/abc",
		}))
		assert.Empty(t, c.asked)
	})

	t.Run("a failed plan lookup lets the e-mail through", func(t *testing.T) {
		t.Parallel()

		_, d := newGarageUseCase(t)
		uc := onPlan(d, &planChecker{excluded: []feature.Feature{feature.Inventory}, err: assert.AnError})
		d.garageReads(domain.Settings{})
		d.Staff.EXPECT().Recipients(mock.Anything, garageID, []string(nil), "inventory.write").Return([]usecase.UserInfo{staffLan()}, nil).Once()
		d.notSuppressed("lan@example.com")
		d.sentMessage()
		d.logged()

		require.NoError(t, uc.HandleStockLow(t.Context(), event(garageID, "stock.low", stock)))
	})
}
