package usecase_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/dataimport/domain"
	"github.com/viettechno/vietgara-backend/internal/dataimport/template"
	"github.com/viettechno/vietgara-backend/internal/dataimport/usecase"
)

// A plan without inventory cannot import stock: the goods receipt and stock
// count types are refused with FEATURE_NOT_IN_PLAN, and so is the opening stock
// of a parts file. Importing parts themselves stays core (Release 12.1).
func TestImportRequiresInventoryForStockTypes(t *testing.T) {
	noInventory := allPermissions
	noInventory.InventoryExcluded = true

	for _, typ := range []domain.Type{domain.TypeGoodsReceipts, domain.TypeStockCounts} {
		t.Run(string(typ), func(t *testing.T) {
			uc, d := newDeps(t)
			d.reader.sheet = sheet(typ)

			_, err := uc.Preview(t.Context(), usecase.Request{
				GarageID: garageID, ActorID: actorID, Type: typ, FileName: "f.xlsx", Content: []byte("xlsx"), Permissions: noInventory,
			})
			require.Equal(t, "FEATURE_NOT_IN_PLAN", reasonOf(t, err), "preview")

			_, err = uc.Confirm(t.Context(), usecase.Request{
				GarageID: garageID, ActorID: actorID, Type: typ, FileName: "f.xlsx", Content: []byte("xlsx"), Permissions: noInventory,
			})
			require.Equal(t, "FEATURE_NOT_IN_PLAN", reasonOf(t, err), "confirm")
		})
	}
}

func TestPartsImportWithoutInventory(t *testing.T) {
	noInventory := allPermissions
	noInventory.InventoryExcluded = true

	t.Run("parts without opening stock are core", func(t *testing.T) {
		uc, d := newDeps(t)
		d.reader.sheet = sheet(domain.TypeParts, partRow())
		catalogueState{}.expect(d)

		p := preview(t, uc, domain.TypeParts, []byte("xlsx"), noInventory)
		require.True(t, p.CanConfirm)
	})

	t.Run("opening stock needs inventory", func(t *testing.T) {
		uc, d := newDeps(t)

		row := partRow()
		row[template.ColOpeningQuantity] = "5"
		d.reader.sheet = sheet(domain.TypeParts, row)

		p := preview(t, uc, domain.TypeParts, []byte("xlsx"), noInventory)
		require.False(t, p.CanConfirm)
		require.Equal(t, domain.CodeFeatureNotInPlan, codeOf(t, p, 0))
		require.Equal(t, template.ColOpeningQuantity, p.Errors[0].Column)
	})
}
