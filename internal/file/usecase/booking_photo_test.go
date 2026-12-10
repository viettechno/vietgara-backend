package usecase_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/file/domain"
	"github.com/viettechno/vietgara-backend/internal/platform/access"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
)

const bookingID = "44444444-4444-4444-4444-444444444444"

func TestStoreBookingPhoto(t *testing.T) {
	t.Parallel()

	t.Run("stores a private photo of an existing booking", func(t *testing.T) {
		t.Parallel()

		e := newEnv(t)

		var stored domain.File

		e.entities.EXPECT().EntityExists(mock.Anything, garageID, "booking", bookingID).Return(true, nil)
		e.storage.EXPECT().PutPrivate(mock.Anything, mock.Anything, "image/png", png).Return(nil)
		e.files.EXPECT().Create(mock.Anything, mock.Anything).Run(func(_ context.Context, f *domain.File) { stored = *f }).Return(nil)

		require.NoError(t, e.uc.StoreBookingPhoto(t.Context(), garageID, bookingID, png, "image/png"))
		assert.Equal(t, domain.KindBookingPhoto, stored.Kind)
		assert.Equal(t, "booking", stored.EntityType)
		assert.Equal(t, bookingID, stored.EntityID)
		assert.Regexp(t, `^garages/`+garageID+`/booking_photo/`+bookingID+`/[0-9a-f-]{36}\.png$`, stored.Key)
		assert.Nil(t, stored.CreatedBy, "a visitor is no user")
	})

	t.Run("refuses a file that is no photo, a booking that is not there, and a store that fails", func(t *testing.T) {
		t.Parallel()

		e := newEnv(t)
		assertAppError(t, e.uc.StoreBookingPhoto(t.Context(), garageID, bookingID, png, "application/pdf"), apperror.CodeInvalidArgument)
		assertAppError(t, e.uc.StoreBookingPhoto(t.Context(), garageID, bookingID, []byte("not an image"), "image/png"), apperror.CodeInvalidArgument)
		assertAppError(t, e.uc.StoreBookingPhoto(t.Context(), garageID, bookingID, make([]byte, 5<<20+1), "image/png"), apperror.CodeInvalidArgument)

		e = newEnv(t)
		e.entities.EXPECT().EntityExists(mock.Anything, garageID, "booking", bookingID).Return(false, nil)
		assertAppError(t, e.uc.StoreBookingPhoto(t.Context(), garageID, bookingID, png, "image/png"), apperror.CodeInvalidArgument)
	})

	t.Run("a booking photo is uploaded through the booking, not the file service", func(t *testing.T) {
		t.Parallel()

		rule := domain.Rules[domain.KindBookingPhoto]
		assert.True(t, rule.AttachedByModule)
		assert.False(t, rule.Public)
		assert.Equal(t, access.BookingRead, rule.Read, "staff view the photos with booking.read")
		assert.Equal(t, 5<<20, rule.MaxBytes)
		assert.True(t, domain.KindBookingPhoto.IsValid())
	})
}

func TestBookingPhotoIDsAndDeletion(t *testing.T) {
	t.Parallel()

	e := newEnv(t)
	e.files.EXPECT().ListByEntity(mock.Anything, garageID, domain.KindBookingPhoto, []string{bookingID}).
		Return([]*domain.File{{ID: "f-1"}, {ID: "f-2"}}, nil)

	ids, err := e.uc.BookingPhotoIDs(t.Context(), garageID, bookingID)
	require.NoError(t, err)
	assert.Equal(t, []string{"f-1", "f-2"}, ids)

	e = newEnv(t)
	e.files.EXPECT().ListByEntity(mock.Anything, garageID, domain.KindBookingPhoto, mock.Anything).Return(nil, errBoom)

	_, err = e.uc.BookingPhotoIDs(t.Context(), garageID, bookingID)
	assertAppError(t, err, apperror.CodeInternal)

	e = newEnv(t)
	require.NoError(t, e.uc.DeleteBookingPhotos(t.Context(), garageID, nil), "nothing to delete is nothing to ask")

	e = newEnv(t)
	e.files.EXPECT().SoftDeleteByEntity(mock.Anything, garageID, domain.KindBookingPhoto, []string{bookingID}).
		Return([]*domain.File{{ID: "f-1", Key: "k-1"}, {ID: "f-2", Key: "k-2"}}, nil)
	e.storage.EXPECT().Delete(mock.Anything, "k-1").Return(nil)
	e.storage.EXPECT().Delete(mock.Anything, "k-2").Return(errBoom) // logged, not returned: the row is gone already
	require.NoError(t, e.uc.DeleteBookingPhotos(t.Context(), garageID, []string{bookingID}))

	e = newEnv(t)
	e.files.EXPECT().SoftDeleteByEntity(mock.Anything, garageID, domain.KindBookingPhoto, mock.Anything).Return(nil, errBoom)
	assertAppError(t, e.uc.DeleteBookingPhotos(t.Context(), garageID, []string{bookingID}), apperror.CodeInternal)
}
