package booking_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	bookingv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/booking/v1"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/viettechno/vietgara-backend/testing/blackbox/client"
	"github.com/viettechno/vietgara-backend/testing/blackbox/env"
	"github.com/viettechno/vietgara-backend/testing/blackbox/fixture"
	"github.com/viettechno/vietgara-backend/testing/blackbox/internal/token"
)

// visitor is a person with no user who books on the public page.
type visitor struct {
	Name  string
	Email string
	Phone string
	Plate string
}

var plates = newCounter(100)

func newVisitor(t *testing.T, label string) *visitor {
	t.Helper()

	return &visitor{
		Name: "QA Visitor " + label, Email: fixture.UniqueEmail(t, "visitor."+label), Phone: fixture.UniquePhone(),
		Plate: fmt.Sprintf("30F-%03d.%02d", plates.next()%1000, plates.next()%100),
	}
}

// codeSubject is a fragment of the subject of the code e-mail, in Vietnamese
// (the default) and in English.
var codeSubjects = []string{"Mã xác nhận lịch hẹn", "Your booking code"}

// publicRequest is the visitor's booking of the kit's job at start.
func (k *kit) publicRequest(v *visitor, start time.Time) *bookingv1.CreatePublicBookingRequest {
	return &bookingv1.CreatePublicBookingRequest{
		Slug: k.Slug, Contact: &bookingv1.BookingContact{Name: v.Name, Email: v.Email, Phone: v.Phone}, VehiclePlate: v.Plate,
		JobIds: []string{k.JobID}, StartsAt: timestamppb.New(start), Description: "Brake noise",
	}
}

// submit sends the visitor's booking as an anonymous caller from a fresh address.
func (k *kit) submit(t *testing.T, v *visitor, start time.Time) (*bookingv1.CreatePublicBookingResponse, error) {
	t.Helper()

	return fixture.Anonymous(t).CreatePublicBooking(t.Context(), k.publicRequest(v, start))
}

// mustSubmit is submit that must succeed.
func (k *kit) mustSubmit(t *testing.T, v *visitor, start time.Time) *bookingv1.CreatePublicBookingResponse {
	t.Helper()

	created, err := k.submit(t, v, start)
	require.NoError(t, err)

	return created
}

// codesTo counts the code e-mails sent to the address.
func codesTo(t *testing.T, address string) int {
	t.Helper()

	total := 0

	for _, fragment := range codeSubjects {
		n, err := fixture.Mailpit(t).Count(t.Context(), address, fragment)
		require.NoError(t, err)

		total += n
	}

	return total
}

// codeOf waits for the n-th code e-mail to the address and returns its code.
func codeOf(t *testing.T, address string, n int) string {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	for codesTo(t, address) < n {
		select {
		case <-ctx.Done():
			t.Fatalf("code e-mail %d to %s did not arrive", n, address)
		case <-time.After(250 * time.Millisecond):
		}
	}

	msg, err := fixture.Mailpit(t).WaitForMatching(ctx, address, func(m *client.Message) bool {
		for _, fragment := range codeSubjects {
			if strings.Contains(m.Subject, fragment) {
				return true
			}
		}

		return false
	})
	require.NoError(t, err)

	code, err := msg.OTP()
	require.NoError(t, err)

	return code
}

// mustVerify verifies the booking with the code that was e-mailed.
func mustVerify(t *testing.T, v *visitor, created *bookingv1.CreatePublicBookingResponse) *bookingv1.VerifyPublicBookingResponse {
	t.Helper()

	verified, err := fixture.Anonymous(t).VerifyPublicBooking(t.Context(), created.GetId(), codeOf(t, v.Email, 1))
	require.NoError(t, err)

	return verified
}

// visit is a visitor's booking, verified: the booking's id and the verification.
func (k *kit) visit(t *testing.T, v *visitor, start time.Time) (string, *bookingv1.VerifyPublicBookingResponse) {
	t.Helper()

	created := k.mustSubmit(t, v, start)

	return created.GetId(), mustVerify(t, v, created)
}

// manageTokenOf makes the token of a booking with the key of the stubbed stack,
// as the backend would for a booking that is verified; for one that is not, it
// is the token the page would show if there were one.
func manageTokenOf(t *testing.T, bookingID string) string {
	t.Helper()

	key := env.Get(t).BookingManageKey
	if key == "" {
		t.Skip("needs the manage key of the stubbed stack (BLACKBOX_BOOKING_MANAGE_KEY)")
	}

	made, err := token.Manage([]byte(key), bookingID)
	require.NoError(t, err)

	return made
}
