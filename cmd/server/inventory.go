package main

import (
	"context"
	"errors"
	"time"

	inventoryHandler "github.com/viettechno/vietgara-backend/internal/inventory/handler"
	inventoryRepository "github.com/viettechno/vietgara-backend/internal/inventory/repository"
	inventoryUsecase "github.com/viettechno/vietgara-backend/internal/inventory/usecase"
	"github.com/viettechno/vietgara-backend/internal/platform/audit"
	platformdb "github.com/viettechno/vietgara-backend/internal/platform/db"
	"github.com/viettechno/vietgara-backend/internal/platform/feature"
	"github.com/viettechno/vietgara-backend/internal/platform/numbering"
	"github.com/viettechno/vietgara-backend/internal/platform/outbox"
)

// inventoryModule is the wired Inventory module (FRD 3.7): stock on hand
// and movements, goods receipt documents with average cost (FR-INV-06/07),
// the usual suppliers of a part (FR-INV-19) and the stock issue of each
// repair order (FR-INV-20), kept by the repair_order.* consumers.
type inventoryModule struct {
	server *inventoryHandler.Server
	uc     *inventoryUsecase.InventoryUseCase
	repo   *inventoryRepository.PostgresRepository
}

func buildInventory(
	pool *platformdb.Pool, events *outbox.EventPublisher, parts inventoryUsecase.PartCatalogue,
	garages inventoryUsecase.Garages, directory inventoryUsecase.Directory, auditLog *audit.Logger, features feature.Checker,
) *inventoryModule {
	repo := inventoryRepository.NewPostgresRepository(pool).WithEvents(events)
	uc := inventoryUsecase.NewInventoryUseCase(inventoryUsecase.Dependencies{
		Repo: repo, Parts: parts, Events: events, Garages: garages, Directory: directory,
		Sequences: numbering.NewSequencer(pool), Audit: auditLog, Features: features,
	})

	return &inventoryModule{server: inventoryHandler.NewServer(uc), uc: uc, repo: repo}
}

// stockCountAdvisor lets the License module ask every garage of an owner to
// count its stock when a plan change brings inventory back (Release 12.1). It
// joins the plan change's transaction and, per garage, switches to the
// garage's scope for the Inventory use case.
type stockCountAdvisor struct {
	garages interface {
		OwnerGarageIDs(ctx context.Context, ownerUserID string) ([]string, error)
	}
	tx        *platformdb.TxManager
	inventory *inventoryUsecase.InventoryUseCase
}

var errNoPlanChangeTransaction = errors.New("a stock count recommendation must be written in the transaction of the plan change")

func (a stockCountAdvisor) RecommendStockCount(ctx context.Context, ownerUserID string, since time.Time) error {
	if !platformdb.InTransaction(ctx) {
		return errNoPlanChangeTransaction
	}

	ids, err := a.garages.OwnerGarageIDs(ctx, ownerUserID)
	if err != nil {
		return err
	}

	for _, id := range ids {
		scope := platformdb.ScopeFromContext(ctx).Garage(id)

		err := a.tx.WithTransaction(ctx, scope, func(ctx context.Context) error {
			return a.inventory.RecommendStockCount(ctx, id, since)
		})
		if err != nil {
			return err
		}
	}

	return nil
}
