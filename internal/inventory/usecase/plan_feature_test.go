package usecase_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/inventory/domain"
	"github.com/viettechno/vietgara-backend/internal/inventory/usecase"
	"github.com/viettechno/vietgara-backend/internal/platform/feature"
)

type planChecker struct{ includes bool }

func (p planChecker) HasFeature(context.Context, string, feature.Feature) (bool, error) {
	return p.includes, nil
}

// onPlan is the use case over fresh mocks for a garage whose plan includes
// inventory or not. Any call a test does not expect fails it.
func onPlan(t *testing.T, includes bool) (*usecase.InventoryUseCase, *deps) {
	t.Helper()

	_, d := newBareUseCase(t)
	d.Repo.EXPECT().DraftLines(mock.Anything, mock.Anything, mock.Anything).Return(nil, nil).Maybe()

	return usecase.NewInventoryUseCase(usecase.Dependencies{
		Repo: d.Repo, Parts: d.Parts, Events: d.Events, Garages: d.Garages, Directory: d.Directory,
		Sequences: d.Sequences, Audit: d.Audit, Features: planChecker{includes: includes}, Now: func() time.Time { return now },
	}), d
}

// While the plan excludes inventory the repair order consumers reserve and
// issue nothing new, and release what was reserved before (Release 12.1).
func TestInventoryUseCase_RepairOrderEventsWithoutInventory(t *testing.T) {
	t.Parallel()

	t.Run("a new order reserves nothing", func(t *testing.T) {
		t.Parallel()

		uc, _ := onPlan(t, false)
		require.NoError(t, uc.HandleRepairOrderCreated(t.Context(), orderEvent(orderPayload(partID, "2"))))
	})

	t.Run("a line added to an order without an issue creates none", func(t *testing.T) {
		t.Parallel()

		uc, d := onPlan(t, false)
		d.Repo.EXPECT().FindStockIssueByRepairOrder(mock.Anything, garageID, repairOrderID, true).
			Return(nil, domain.ErrStockIssueNotFound).Once()

		require.NoError(t, uc.HandleRepairOrderLinesChanged(t.Context(), orderEvent(orderPayload(partID, "2"))))
	})

	t.Run("a reduced line releases the difference", func(t *testing.T) {
		t.Parallel()

		uc, d := onPlan(t, false)
		d.Parts.EXPECT().Parts(mock.Anything, garageID, []string{partID}).Return([]usecase.PartInfo{samplePart()}, nil).Once()
		d.Repo.EXPECT().FindStockIssueByRepairOrder(mock.Anything, garageID, repairOrderID, true).
			Return(draftIssue(issueLine("l1", partID, "5")), nil).Once()
		d.Repo.EXPECT().ReplaceIssueLines(mock.Anything, mock.MatchedBy(func(i *domain.StockIssue) bool {
			return len(i.Lines) == 1 && i.Lines[0].Quantity == "2" && i.Lines[0].ID == "l1" && i.Lines[0].RepairOrderLineID == roLineID
		})).Return(nil).Once()

		require.NoError(t, uc.HandleRepairOrderLinesChanged(t.Context(), orderEvent(orderPayload(partID, "2"))))
	})

	t.Run("a raised line and a new line reserve nothing more", func(t *testing.T) {
		t.Parallel()

		uc, d := onPlan(t, false)
		d.Parts.EXPECT().Parts(mock.Anything, garageID, mock.Anything).Return([]usecase.PartInfo{samplePart()}, nil).Once()
		d.Repo.EXPECT().FindStockIssueByRepairOrder(mock.Anything, garageID, repairOrderID, true).
			Return(draftIssue(issueLine("l1", partID, "2")), nil).Once()

		// The same line at 5, and a second line the issue does not have: the
		// issue stays as it is (no ReplaceIssueLines is expected).
		payload := []byte(`{"repair_order_id":"` + repairOrderID + `","repair_order_number":"LSC-1","part_lines":[` +
			`{"line_id":"` + roLineID + `","item_ref_id":"` + partID + `","quantity":"5"},` +
			`{"line_id":"88888888-8888-8888-8888-888888888888","item_ref_id":"` + partID + `","quantity":"1"}]}`)

		require.NoError(t, uc.HandleRepairOrderLinesChanged(t.Context(), orderEvent(payload)))
	})

	t.Run("a raised line keeps its reservation and drops the line that was added", func(t *testing.T) {
		t.Parallel()

		uc, d := onPlan(t, false)
		d.Parts.EXPECT().Parts(mock.Anything, garageID, mock.Anything).Return([]usecase.PartInfo{samplePart()}, nil).Once()

		other := issueLine("l2", partID, "3")
		other.RepairOrderLineID = "99999999-9999-9999-9999-999999999999"

		// The issue holds two lines; the order now has the first one raised and
		// the second one gone.
		d.Repo.EXPECT().FindStockIssueByRepairOrder(mock.Anything, garageID, repairOrderID, true).
			Return(draftIssue(issueLine("l1", partID, "2"), other), nil).Once()
		d.Repo.EXPECT().ReplaceIssueLines(mock.Anything, mock.MatchedBy(func(i *domain.StockIssue) bool {
			return len(i.Lines) == 1 && i.Lines[0].ID == "l1" && i.Lines[0].Quantity == "2"
		})).Return(nil).Once()

		require.NoError(t, uc.HandleRepairOrderLinesChanged(t.Context(), orderEvent(orderPayload(partID, "5"))))
	})

	t.Run("a removed line releases its reservation", func(t *testing.T) {
		const noLines = `{"repair_order_id":"` + repairOrderID + `","repair_order_number":"LSC-1","part_lines":[]}`

		t.Parallel()

		uc, d := onPlan(t, false)
		d.Repo.EXPECT().FindStockIssueByRepairOrder(mock.Anything, garageID, repairOrderID, true).
			Return(draftIssue(issueLine("l1", partID, "2")), nil).Once()
		d.Parts.EXPECT().Parts(mock.Anything, garageID, mock.Anything).Return(nil, nil).Maybe()
		d.Repo.EXPECT().ReplaceIssueLines(mock.Anything, mock.MatchedBy(func(i *domain.StockIssue) bool { return len(i.Lines) == 0 })).Return(nil).Once()

		require.NoError(t, uc.HandleRepairOrderLinesChanged(t.Context(), orderEvent([]byte(noLines))))
	})
}

func TestInventoryUseCase_RepairOrderEventsWithoutInventoryRelease(t *testing.T) {
	t.Parallel()

	t.Run("a posted issue is left alone", func(t *testing.T) {
		t.Parallel()

		uc, d := onPlan(t, false)
		posted := draftIssue()
		posted.Status = domain.StockIssuePosted
		d.Repo.EXPECT().FindStockIssueByRepairOrder(mock.Anything, garageID, repairOrderID, true).Return(posted, nil).Once()

		require.NoError(t, uc.HandleRepairOrderLinesChanged(t.Context(), orderEvent(orderPayload(partID, "5"))))
	})

	t.Run("a cancelled order releases its reservation", func(t *testing.T) {
		t.Parallel()

		uc, d := onPlan(t, false)
		d.Repo.EXPECT().FindStockIssueByRepairOrder(mock.Anything, garageID, repairOrderID, true).
			Return(draftIssue(issueLine("l1", partID, "2")), nil).Once()
		d.Repo.EXPECT().SaveStockIssue(mock.Anything, mock.MatchedBy(func(i *domain.StockIssue) bool {
			return i.Status == domain.StockIssueCancelled
		})).Return(nil).Once()

		require.NoError(t, uc.HandleRepairOrderCancelled(t.Context(), orderEvent(orderPayload(partID, "2"))))
	})

	t.Run("a closed order with a reservation posts it", func(t *testing.T) {
		t.Parallel()

		uc, d := onPlan(t, false)
		d.Repo.EXPECT().FindStockIssueByRepairOrder(mock.Anything, garageID, repairOrderID, true).
			Return(draftIssue(issueLine("l1", partID, "2")), nil).Once()
		expectPosting(d, "2", "10000")

		require.NoError(t, uc.HandleRepairOrderClosed(t.Context(), orderEvent(orderPayload(partID, "2"))))
	})

	t.Run("a closed order without an issue gets none", func(t *testing.T) {
		t.Parallel()

		uc, d := onPlan(t, false)
		d.Repo.EXPECT().FindStockIssueByRepairOrder(mock.Anything, garageID, repairOrderID, true).
			Return(nil, domain.ErrStockIssueNotFound).Once()

		require.NoError(t, uc.HandleRepairOrderClosed(t.Context(), orderEvent(orderPayload(partID, "2"))))
	})
}

// With inventory in the plan the created event reserves as before.
func TestInventoryUseCase_RepairOrderEventsWithInventory(t *testing.T) {
	t.Parallel()

	uc, d := onPlan(t, true)
	expectNewIssue(d)
	d.Repo.EXPECT().CreateStockIssue(mock.Anything, mock.Anything).Return(true, nil).Once()

	require.NoError(t, uc.HandleRepairOrderCreated(t.Context(), orderEvent(orderPayload(partID, "2"))))
}
