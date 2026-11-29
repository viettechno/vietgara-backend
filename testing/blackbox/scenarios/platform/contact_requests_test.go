package platform_test

import (
	"fmt"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	platformv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/platform/v1"

	"github.com/viettechno/vietgara-backend/testing/blackbox/client"
	"github.com/viettechno/vietgara-backend/testing/blackbox/env"
	"github.com/viettechno/vietgara-backend/testing/blackbox/fixture"
)

const (
	contactRead  = platformv1.PlatformPermission_PLATFORM_PERMISSION_CONTACT_REQUEST_READ
	contactWrite = platformv1.PlatformPermission_PLATFORM_PERMISSION_CONTACT_REQUEST_WRITE
	statusNew    = platformv1.ContactRequestStatus_CONTACT_REQUEST_STATUS_NEW
	handled      = platformv1.ContactRequestStatus_CONTACT_REQUEST_STATUS_HANDLED
)

// findRequest pages through the list until it finds id.
func findRequest(t *testing.T, actor *fixture.Actor, status platformv1.ContactRequestStatus, id string) *platformv1.ContactRequest {
	t.Helper()

	for page := 1; page <= 20; page++ {
		list, err := actor.API.ListContactRequests(t.Context(), status, page, 100)
		require.NoError(t, err)

		for _, r := range list.GetData() {
			if r.GetId() == id {
				return r
			}
		}

		if len(list.GetData()) < 100 {
			break
		}
	}

	return nil
}

// Scenario: E2E-PLT-013: the contact requests of the website are read with
// contact_request.read and handled with contact_request.write (G-34): a
// request sent by the website is listed as new, a member of staff marks it
// handled with a note, a status change keeps the note, the change is in the
// platform audit log, and the request is deleted 12 months after it was sent
// (CS-05).
func TestContactRequestsForPlatformStaff(t *testing.T) {
	t.Parallel()

	cfg := env.Get(t)
	if cfg.ContactKey == "" {
		t.Skip("BLACKBOX_CONTACT_KEY is not set: the contact endpoint cannot be called")
	}

	ctx := t.Context()
	admin := fixture.PlatformAdmin(t)
	reader := fixture.NewVerifiedOwner(t, "plt013r")
	writer := fixture.NewVerifiedOwner(t, "plt013w")

	visitor := fmt.Sprintf("203.0.113.%d", time.Now().UnixNano()%250+1)
	id, err := admin.API.SendContactRequest(ctx, cfg.ContactKey, visitor, client.ContactRequestInput{
		Name: "QA Khách PLT013", GarageName: "QA Gara PLT013", Phone: "0938038621", Message: "Muốn xem demo", Consent: true, Locale: "vi",
	})
	require.NoError(t, err)

	_, err = reader.API.ListContactRequests(ctx, statusNew, 1, 20)
	fixture.RequireAPIError(t, err, http.StatusForbidden, "PLATFORM_PERMISSION_REQUIRED")

	got := findRequest(t, admin, statusNew, id)
	require.NotNil(t, got, "the new request is listed for a platform admin")
	assert.Equal(t, statusNew, got.GetStatus())
	assert.WithinDuration(t, got.GetCreatedAt().AsTime().AddDate(1, 0, 0), got.GetDeleteAt().AsTime(), time.Second, "kept 12 months")
	assert.Nil(t, got.GetUpdatedAt(), "no member of staff changed it yet")

	newTeam(t, "contact readers", contactRead).join(t, admin, reader)
	newTeam(t, "contact writers", contactWrite).join(t, admin, writer)

	require.NotNil(t, findRequest(t, reader, statusNew, id), "read is enough to list")

	note := "Đã gọi lại, hẹn demo"
	_, err = reader.API.UpdateContactRequest(ctx, id, handled, &note)
	fixture.RequireAPIError(t, err, http.StatusForbidden, "PLATFORM_PERMISSION_REQUIRED")

	updated, err := writer.API.UpdateContactRequest(ctx, id, handled, &note)
	require.NoError(t, err)
	assert.Equal(t, handled, updated.GetStatus())
	assert.Equal(t, note, updated.GetNote())
	assert.NotEmpty(t, updated.GetUpdatedByName())
	assert.NotNil(t, updated.GetUpdatedAt())

	require.NotNil(t, findRequest(t, writer, handled, id), "write includes read")

	reopened, err := writer.API.UpdateContactRequest(ctx, id, statusNew, nil)
	require.NoError(t, err)
	assert.Equal(t, note, reopened.GetNote(), "a status change keeps the note")

	_, err = writer.API.UpdateContactRequest(ctx, id, platformv1.ContactRequestStatus_CONTACT_REQUEST_STATUS_UNSPECIFIED, nil)
	fixture.RequireAPIError(t, err, http.StatusUnprocessableEntity, "VALIDATION_ERROR")

	_, err = writer.API.UpdateContactRequest(ctx, "00000000-0000-0000-0000-000000000000", handled, nil)
	fixture.RequireAPIError(t, err, http.StatusNotFound, "")

	log, err := admin.API.ListPlatformAuditLog(ctx, url.Values{"action": {"contact_request."}, "pageSize": {"100"}})
	require.NoError(t, err)

	var changes int

	for _, e := range log.GetData() {
		if e.GetEntityId() == id && e.GetAction() == "contact_request.updated" {
			changes++

			for _, state := range []string{e.GetBeforeJson(), e.GetAfterJson()} {
				assert.NotContains(t, state, "0938", "the log keeps how it was handled, not the visitor's details")
				assert.NotContains(t, state, note, "nor the note's text")
			}
		}
	}

	assert.Equal(t, 2, changes, "both changes are in the platform audit log")
}
