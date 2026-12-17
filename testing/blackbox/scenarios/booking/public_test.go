package booking_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	bookingv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/booking/v1"
	customerv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/customer/v1"
	licensev1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/license/v1"
	notificationv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/notification/v1"
	tenantv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/tenant/v1"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/viettechno/vietgara-backend/testing/blackbox/client"
	"github.com/viettechno/vietgara-backend/testing/blackbox/env"
	"github.com/viettechno/vietgara-backend/testing/blackbox/fixture"
	"github.com/viettechno/vietgara-backend/testing/blackbox/timeshift"
)

// staffBooking reads the booking as the garage's owner.
func (k *kit) staffBooking(t *testing.T, id string) *bookingv1.Booking {
	t.Helper()

	b, err := k.Owner.API.GetBooking(t.Context(), k.GarageID, id)
	require.NoError(t, err)

	return b
}

// mailTo waits for an e-mail to the address whose subject has the fragment.
func mailTo(t *testing.T, address, fragment string) *client.Message {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	msg, err := fixture.Mailpit(t).WaitForMatching(ctx, address, func(m *client.Message) bool { return strings.Contains(m.Subject, fragment) })
	require.NoError(t, err, "an e-mail to %s with %q in its subject", address, fragment)

	return msg
}

// Scenario: E2E-BKG-013: a visitor books on the public page, verifies the code
// and the garage sees a requested booking; the customer and the staff are told
// by e-mail, and the customer's link manages the booking.
func TestAVisitorBooksAndTheGarageSeesARequest(t *testing.T) {
	t.Parallel()

	k := newKit(t, "bkg013")
	v := newVisitor(t, "bkg013")
	day := workingDay(0)
	start := at(day, 10, 0)
	before := time.Now()

	created := k.mustSubmit(t, v, start)
	assert.NotEmpty(t, created.GetId())
	assert.WithinDuration(t, before.Add(15*time.Minute), created.GetHoldExpiresAt().AsTime(), time.Minute, "the slot is held for 15 minutes")
	assert.WithinDuration(t, before.Add(10*time.Minute), created.GetCodeExpiresAt().AsTime(), time.Minute, "the code is valid for 10 minutes")
	assert.True(t, created.GetResendAvailableAt().AsTime().After(before))

	mail := mailTo(t, v.Email, "Mã xác nhận lịch hẹn")
	code, err := mail.OTP()
	require.NoError(t, err)
	assert.Contains(t, mail.Text, "10 phút", "the code e-mail is in Vietnamese by default, valid 10 minutes")

	verified, err := fixture.Anonymous(t).VerifyPublicBooking(t.Context(), created.GetId(), code)
	require.NoError(t, err)
	assert.Equal(t, requested, verified.GetStatus())
	assert.NotEmpty(t, verified.GetManageToken())
	assert.Equal(t, v.Name, verified.GetBooking().GetContactName())
	assert.Equal(t, "Blackbox bkg013", verified.GetBooking().GetGarage().GetName())

	got := k.staffBooking(t, created.GetId())
	assert.Equal(t, requested, got.GetStatus())
	assert.Equal(t, bookingv1.BookingSource_BOOKING_SOURCE_PUBLIC, got.GetSource())
	assert.Equal(t, v.Name, got.GetContactName())
	assert.Equal(t, strings.ToUpper(v.Plate), got.GetVehiclePlate())
	assert.Equal(t, []string{k.JobID}, got.GetJobIds())
	assert.NotEmpty(t, got.GetCustomerId(), "a walk-in customer was made at the verification")
	assert.NotEmpty(t, got.GetVehicleId())
	assert.Equal(t, "email", got.GetReminderChannel())

	list, err := k.Owner.API.ListBookings(t.Context(), k.GarageID, dateOf(day), next(day), requested)
	require.NoError(t, err)
	require.Len(t, list.GetData(), 1)

	// The customer is told it was received, with the link of the manage page.
	received := mailTo(t, v.Email, "Đã nhận yêu cầu đặt lịch")
	assert.Contains(t, received.Text, "/b/m#"+verified.GetManageToken())
	assert.Contains(t, received.Text, "báo giá", "the final price comes from the quote")
	assert.Equal(t, "Blackbox bkg013", received.From.Name, "the garage's name, from the platform's address")

	// The owner is told a request waits.
	staff := mailTo(t, k.Owner.Email, "New booking request")
	assert.Contains(t, staff.Subject, v.Name)

	// The manage page opens from the token in the body.
	page, err := fixture.Anonymous(t).GetPublicBooking(t.Context(), verified.GetManageToken())
	require.NoError(t, err)
	assert.Equal(t, requested, page.GetStatus())
	assert.False(t, page.GetReadOnly())
}

// Scenario: E2E-BKG-014: two visitors book the same garage, which confirms by
// itself: two walk-in customers appear, each with the e-mail and phone typed,
// and the staff are told of each booking.
func TestTwoVisitorsGetTwoWalkInCustomers(t *testing.T) {
	t.Parallel()

	k := newKit(t, "bkg014")
	s := shopSettings(k.Slug)
	yes := true
	s.AutoConfirm = &yes
	k.saveSettings(t, s)

	lan, minh := newVisitor(t, "bkg014.lan"), newVisitor(t, "bkg014.minh")
	day := workingDay(0)

	idLan, _ := k.visit(t, lan, at(day, 9, 0))
	idMinh, _ := k.visit(t, minh, at(day, 11, 0))

	customers := map[string]string{}

	for id, v := range map[string]*visitor{idLan: lan, idMinh: minh} {
		b := k.staffBooking(t, id)
		assert.Equal(t, confirmed, b.GetStatus(), "auto-confirm")
		require.NotEmpty(t, b.GetCustomerId())

		c, err := k.Owner.API.GetCustomer(t.Context(), k.GarageID, b.GetCustomerId())
		require.NoError(t, err)
		assert.Equal(t, v.Name, c.GetFullName())
		assert.Equal(t, strings.ToLower(v.Email), c.GetEmail())
		assert.NotEmpty(t, c.GetPhone())

		customers[id] = c.GetId()
	}

	assert.NotEqual(t, customers[idLan], customers[idMinh], "one customer per visitor")

	mailTo(t, lan.Email, "đã được xác nhận")
	mailTo(t, k.Owner.Email, "New booking confirmed: "+lan.Name)
}

// Scenario: E2E-BKG-015: an unverified booking holds its slot for 15 minutes
// and then frees it; verifying after the hold is refused with
// BOOKING_HOLD_EXPIRED and no customer is made.
func TestAnUnverifiedBookingHoldsItsSlotThenFreesIt(t *testing.T) {
	t.Parallel()

	k := newKit(t, "bkg015")
	s := shopSettings(k.Slug)
	s.CapacityPerSlot = 1
	k.saveSettings(t, s)

	a, b := newVisitor(t, "bkg015.a"), newVisitor(t, "bkg015.b")
	day := workingDay(0)
	start := at(day, 10, 0)
	anonymous := fixture.Anonymous(t)

	held := k.mustSubmit(t, a, start)

	free := func() []string {
		res, err := anonymous.ListPublicSlots(t.Context(), k.Slug, dateOf(day), next(day))
		require.NoError(t, err)

		var starts []string
		for _, s := range res.GetData() {
			starts = append(starts, s.GetStartsAt().AsTime().In(ict).Format("15:04"))
		}

		return starts
	}

	assert.NotContains(t, free(), "10:00", "the hold takes the only place")

	_, err := k.submit(t, b, start)
	fixture.RequireAPIError(t, err, http.StatusConflict, "BOOKING_SLOT_FULL")
	assert.NotEmpty(t, client.AsAPIError(err).Details, "the next free starts")

	timeshift.BookingHoldEnded(t, held.GetId())

	assert.Contains(t, free(), "10:00", "the slot is free again")

	_, err = anonymous.VerifyPublicBooking(t.Context(), held.GetId(), codeOf(t, a.Email, 1))
	fixture.RequireAPIError(t, err, http.StatusGone, "BOOKING_HOLD_EXPIRED")

	found, err := k.Owner.API.LookupCustomers(t.Context(), k.GarageID, "", strings.ToLower(a.Email))
	require.NoError(t, err)
	assert.Empty(t, found.GetData(), "no customer was made for the visitor")
}

// Scenario: E2E-BKG-016 (partial): the code: five wrong attempts lock it and the
// right code is then refused too, a new code waits for the resend interval and
// replaces the old one. The code that is older than 10 minutes is not waited for.
func TestTheCodeLocksAfterFiveWrongAttemptsAndResendWaits(t *testing.T) {
	t.Parallel()

	k := newKit(t, "bkg016")
	v := newVisitor(t, "bkg016")
	anonymous := fixture.Anonymous(t)
	created := k.mustSubmit(t, v, at(workingDay(0), 10, 0))
	first := codeOf(t, v.Email, 1)

	wrong := "000000"
	if first == wrong {
		wrong = "111111"
	}

	for attempt := 1; attempt <= 4; attempt++ {
		_, err := anonymous.VerifyPublicBooking(t.Context(), created.GetId(), wrong)
		fixture.RequireAPIError(t, err, http.StatusUnprocessableEntity, "OTP_INVALID")
	}

	_, err := anonymous.VerifyPublicBooking(t.Context(), created.GetId(), wrong)
	fixture.RequireAPIError(t, err, http.StatusTooManyRequests, "OTP_TOO_MANY_ATTEMPTS")

	_, err = anonymous.VerifyPublicBooking(t.Context(), created.GetId(), first)
	fixture.RequireAPIError(t, err, http.StatusTooManyRequests, "OTP_TOO_MANY_ATTEMPTS")

	// A resend straight after the first code answers with the time to wait.
	_, err = anonymous.ResendBookingCode(t.Context(), created.GetId())
	fixture.RequireAPIError(t, err, http.StatusTooManyRequests, "OTP_RESEND_TOO_SOON")
	require.NotNil(t, client.AsAPIError(err))
	require.NotEmpty(t, client.AsAPIError(err).Details)
	assert.Equal(t, "resendAvailableAt", client.AsAPIError(err).Details[0].Field)

	time.Sleep(3500 * time.Millisecond) // the stubbed stack waits 3 seconds, production 30

	resent, err := anonymous.ResendBookingCode(t.Context(), created.GetId())
	require.NoError(t, err)
	assert.True(t, resent.GetCodeExpiresAt().AsTime().After(time.Now()))

	second := codeOf(t, v.Email, 2)

	if second != first {
		_, err = anonymous.VerifyPublicBooking(t.Context(), created.GetId(), first)
		fixture.RequireAPIError(t, err, http.StatusUnprocessableEntity, "OTP_INVALID") // the old code stopped working
	}

	verified, err := anonymous.VerifyPublicBooking(t.Context(), created.GetId(), second)
	require.NoError(t, err, "a new code starts again with its attempts")
	assert.Equal(t, requested, verified.GetStatus())
}

// The caps against e-mail bombing (the decision of 2026-12-10): a booking has at
// most 4 codes (the first and 3 resends), and an address at most 6 codes in an
// hour across garages: past either, nothing is sent and no booking is left
// behind (BOOKING_CODE_LIMIT).
func TestCodesAreCappedPerBookingAndPerAddress(t *testing.T) {
	t.Parallel()

	garageA, garageB := newKit(t, "bkg038a"), newKit(t, "bkg038b")
	day := workingDay(0)
	anonymous := fixture.Anonymous(t)

	// Per booking: the first code and 3 resends, then the 5th is refused.
	one := newVisitor(t, "bkg038.booking")
	created := garageA.mustSubmit(t, one, at(day, 10, 0))

	for resend := 2; resend <= 4; resend++ {
		time.Sleep(3500 * time.Millisecond)

		_, err := anonymous.ResendBookingCode(t.Context(), created.GetId())
		require.NoError(t, err, "code %d", resend)
		codeOf(t, one.Email, resend)
	}

	time.Sleep(3500 * time.Millisecond)

	_, err := anonymous.ResendBookingCode(t.Context(), created.GetId())
	fixture.RequireAPIError(t, err, http.StatusTooManyRequests, "BOOKING_CODE_LIMIT")
	assert.Equal(t, 4, codesTo(t, one.Email), "the fifth code was not sent")

	// A refused resend is not a sent code: two more refusals on the full booking
	// leave the address 2 of its 6, so another garage still takes it (D49).
	for range 2 {
		_, err = anonymous.ResendBookingCode(t.Context(), created.GetId())
		fixture.RequireAPIError(t, err, http.StatusTooManyRequests, "BOOKING_CODE_LIMIT")
	}

	verified, err := anonymous.VerifyPublicBooking(t.Context(), created.GetId(), codeOf(t, one.Email, 4))
	require.NoError(t, err, "the booking kept its hold, and its last code works")
	assert.Equal(t, requested, verified.GetStatus())

	garageB.mustSubmit(t, one, at(workingDay(6), 10, 0))
	assert.Equal(t, 5, codesTo(t, one.Email), "only the 5 codes that were sent count")

	// Per address: 6 codes in the hour across two garages, the 7th create is refused.
	many := newVisitor(t, "bkg038.address")

	for i := range 3 {
		garageA.mustSubmit(t, many, at(workingDay(i+1), 10, 0))
		garageB.mustSubmit(t, many, at(workingDay(i+1), 10, 0))
	}

	assert.Equal(t, 6, codesTo(t, many.Email))

	pendingBefore := timeshift.BookingsInDatabase(t, garageA.GarageID)

	_, err = garageA.submit(t, many, at(workingDay(5), 10, 0))
	fixture.RequireAPIError(t, err, http.StatusTooManyRequests, "BOOKING_CODE_LIMIT")

	_, err = garageB.submit(t, many, at(workingDay(5), 10, 0))
	fixture.RequireAPIError(t, err, http.StatusTooManyRequests, "BOOKING_CODE_LIMIT")

	assert.Equal(t, 6, codesTo(t, many.Email), "no e-mail was sent")
	assert.Equal(t, pendingBefore, timeshift.BookingsInDatabase(t, garageA.GarageID), "the refused create left no pending booking")
}

// Scenario: E2E-BKG-017: the third open booking of one e-mail at one garage is
// refused at create, and no pending booking remains; another garage accepts it.
func TestTheThirdOpenBookingAtOneGarageIsRefused(t *testing.T) {
	t.Parallel()

	one, two := newKit(t, "bkg017a"), newKit(t, "bkg017b")
	v := newVisitor(t, "bkg017")

	_, _ = one.visitWith(t, v, at(workingDay(0), 10, 0), 1)
	_, _ = one.visitWith(t, v, at(workingDay(1), 10, 0), 2)

	before := timeshift.BookingsInDatabase(t, one.GarageID)

	_, err := one.submit(t, v, at(workingDay(2), 10, 0))
	fixture.RequireAPIError(t, err, http.StatusConflict, "BOOKING_LIMIT_GARAGE")
	assert.Equal(t, before, timeshift.BookingsInDatabase(t, one.GarageID), "no pending booking remains")

	// The limit is per garage.
	created := two.mustSubmit(t, v, at(workingDay(2), 10, 0))
	assert.NotEmpty(t, created.GetId())
}

// visitWith is visit for a visitor whose n-th code e-mail is the one of this
// booking: the visitor books more than once.
func (k *kit) visitWith(t *testing.T, v *visitor, start time.Time, n int) (string, *bookingv1.VerifyPublicBookingResponse) {
	t.Helper()

	created := k.mustSubmit(t, v, start)

	verified, err := fixture.Anonymous(t).VerifyPublicBooking(t.Context(), created.GetId(), codeOf(t, v.Email, n))
	require.NoError(t, err)

	return created.GetId(), verified
}

// Scenario: E2E-BKG-018: the sixth open booking of one e-mail across garages is
// refused at create; and a booking created before the fifth was open is refused
// with the same error when its code is entered after the limit is reached.
func TestTheSixthOpenBookingAcrossGaragesIsRefused(t *testing.T) {
	t.Parallel()

	kits := []*kit{newKit(t, "bkg018a"), newKit(t, "bkg018b"), newKit(t, "bkg018c"), newKit(t, "bkg018d")}
	v := newVisitor(t, "bkg018")
	n := 0

	open := func(k *kit, day int) {
		n++
		_, _ = k.visitWith(t, v, at(workingDay(day), 10, 0), n)
	}

	// Two at the first garage, two at the second, one at the third: five.
	open(kits[0], 0)
	open(kits[0], 1)
	open(kits[1], 0)
	open(kits[1], 1)

	// A booking of the fourth garage is submitted while four are open.
	waiting := kits[3].mustSubmit(t, v, at(workingDay(0), 10, 0))
	n++
	waitingCode := codeOf(t, v.Email, n)

	open(kits[2], 0) // the fifth

	_, err := kits[3].submit(t, v, at(workingDay(2), 10, 0))
	fixture.RequireAPIError(t, err, http.StatusConflict, "BOOKING_LIMIT_PLATFORM")

	_, err = fixture.Anonymous(t).VerifyPublicBooking(t.Context(), waiting.GetId(), waitingCode)
	fixture.RequireAPIError(t, err, http.StatusConflict, "BOOKING_LIMIT_PLATFORM")
}

// Scenario: E2E-BKG-019: a burst turns on the captcha: the 21st creation at a
// garage within 10 minutes, and the sixth from one address within an hour, are
// answered 428 CAPTCHA_REQUIRED until the Turnstile token is sent.
func TestABurstTurnsOnTheCaptcha(t *testing.T) {
	t.Parallel()

	byGarage, byAddress := newKit(t, "bkg019a"), newKit(t, "bkg019b")

	for _, k := range []*kit{byGarage, byAddress} {
		s := shopSettings(k.Slug)
		s.CapacityPerSlot = 50
		k.saveSettings(t, s)
	}

	day := workingDay(0)
	start := at(day, 10, 0)

	// Part A: 20 creations from twenty addresses are answered normally.
	for i := range 20 {
		v := newVisitor(t, "bkg019.a")
		v.Plate = "30F-" + strings.Repeat("0", 3) + string(rune('A'+i%26))

		_, err := byGarage.submit(t, v, start)
		require.NoError(t, err, "creation %d", i+1)
	}

	late := newVisitor(t, "bkg019.late")

	_, err := byGarage.submit(t, late, start)
	fixture.RequireAPIError(t, err, http.StatusPreconditionRequired, "CAPTCHA_REQUIRED")

	req := byGarage.publicRequest(late, start)
	req.CaptchaToken = "fail"

	_, err = fixture.Anonymous(t).CreatePublicBooking(t.Context(), req)
	fixture.RequireAPIError(t, err, http.StatusPreconditionRequired, "CAPTCHA_REQUIRED")

	req.CaptchaToken = "pass" // the stub of Cloudflare's test key

	_, err = fixture.Anonymous(t).CreatePublicBooking(t.Context(), req)
	require.NoError(t, err, "with the widget solved the creation goes through")

	// Part B: one address; the garage is not captcha'd for the others.
	n := int(time.Now().UnixNano() % 65000) // an address no earlier run pinned: the burst is counted for an hour
	pinned := fixture.Anonymous(t).WithClientIP(fmt.Sprintf("198.19.%d.%d", n/256, n%256))

	for i := range 5 {
		v := newVisitor(t, "bkg019.b")
		v.Plate = "30G-" + strings.Repeat("0", 3) + string(rune('A'+i))

		_, err := pinned.CreatePublicBooking(t.Context(), byAddress.publicRequest(v, start))
		require.NoError(t, err, "creation %d from the address", i+1)
	}

	sixth := newVisitor(t, "bkg019.sixth")

	_, err = pinned.CreatePublicBooking(t.Context(), byAddress.publicRequest(sixth, start))
	fixture.RequireAPIError(t, err, http.StatusPreconditionRequired, "CAPTCHA_REQUIRED")

	_, err = byAddress.submit(t, sixth, start) // another address
	require.NoError(t, err, "the garage itself is not captcha'd for other addresses")
}

// Scenario: E2E-BKG-020: a verified e-mail of an existing customer reuses that
// customer and the vehicle of the plate; nothing of the customer changes.
func TestAVerifiedEmailReusesTheCustomer(t *testing.T) {
	t.Parallel()

	k := newKit(t, "bkg020")
	ctx := t.Context()
	email, phone := fixture.UniqueEmail(t, "bkg020.an"), fixture.UniquePhone()

	an, err := k.Owner.API.CreateCustomer(ctx, k.GarageID, &customerv1.Customer{FullName: "An Nguyen", Email: &email, Phone: &phone, PersonalDataConsent: true})
	require.NoError(t, err)

	vios, err := k.Owner.API.CreateVehicle(ctx, k.GarageID, &customerv1.Vehicle{CustomerId: an.GetId(), LicensePlate: "51A-111.20"})
	require.NoError(t, err)

	v := &visitor{Name: "Someone Else", Email: strings.ToUpper(email), Phone: fixture.UniquePhone(), Plate: "51a 111.20"}
	id, _ := k.visit(t, v, at(workingDay(0), 10, 0))

	b := k.staffBooking(t, id)
	assert.Equal(t, an.GetId(), b.GetCustomerId(), "the verified e-mail finds the customer")
	assert.Equal(t, vios.GetId(), b.GetVehicleId(), "and the plate finds the vehicle")
	assert.Empty(t, b.GetPhoneConflictCustomerId())

	after, err := k.Owner.API.GetCustomer(ctx, k.GarageID, an.GetId())
	require.NoError(t, err)
	assert.Equal(t, "An Nguyen", after.GetFullName(), "the typed name is not written over")
	assert.Equal(t, an.GetPhone(), after.GetPhone(), "the typed phone is not written over")
	assert.Equal(t, strings.ToLower(email), after.GetEmail())
}

// Scenario: E2E-BKG-021: a typed phone that belongs to another customer is not
// attached; the booking is flagged for staff with that customer.
func TestATypedPhoneOfAnotherCustomerIsFlagged(t *testing.T) {
	t.Parallel()

	k := newKit(t, "bkg021")
	ctx := t.Context()
	phone := fixture.UniquePhone()

	an, err := k.Owner.API.CreateCustomer(ctx, k.GarageID, &customerv1.Customer{FullName: "An Nguyen", Phone: &phone, PersonalDataConsent: true})
	require.NoError(t, err)

	v := newVisitor(t, "bkg021")
	v.Phone = phone

	id, _ := k.visit(t, v, at(workingDay(0), 10, 0))

	b := k.staffBooking(t, id)
	assert.Equal(t, an.GetId(), b.GetPhoneConflictCustomerId(), "the flag names the owner of the phone")
	require.NotEmpty(t, b.GetCustomerId())
	assert.NotEqual(t, an.GetId(), b.GetCustomerId(), "the booking is not attached to the other customer")

	made, err := k.Owner.API.GetCustomer(ctx, k.GarageID, b.GetCustomerId())
	require.NoError(t, err)
	assert.Equal(t, v.Name, made.GetFullName())
	assert.Empty(t, made.GetPhone(), "the new customer has no phone")

	other, err := k.Owner.API.GetCustomer(ctx, k.GarageID, an.GetId())
	require.NoError(t, err)
	assert.NotEmpty(t, other.GetPhone(), "the other customer keeps the phone")
}

// Scenario: E2E-BKG-044: a verified e-mail that matches a deactivated customer
// stays requested under auto-confirm, is flagged, and the customer is not
// reactivated; staff cannot confirm until they reactivate the customer.
func TestADeactivatedCustomerKeepsTheBookingRequested(t *testing.T) {
	t.Parallel()

	k := newKit(t, "bkg044")
	s := shopSettings(k.Slug)
	yes := true
	s.AutoConfirm = &yes
	k.saveSettings(t, s)

	ctx := t.Context()
	email, phone := fixture.UniqueEmail(t, "bkg044.deact"), fixture.UniquePhone()

	deact, err := k.Owner.API.CreateCustomer(ctx, k.GarageID, &customerv1.Customer{FullName: "QA Customer Deact", Email: &email, Phone: &phone, PersonalDataConsent: true})
	require.NoError(t, err)

	vehicle, err := k.Owner.API.CreateVehicle(ctx, k.GarageID, &customerv1.Vehicle{CustomerId: deact.GetId(), LicensePlate: "31G-044.44"})
	require.NoError(t, err)

	// A booking refers to the customer, so deleting it deactivates it.
	_, err = k.Owner.API.WithIdempotencyKey(uuid.NewString()).CreateBooking(ctx, k.GarageID, &bookingv1.CreateBookingRequest{
		CustomerId: deact.GetId(), VehicleId: vehicle.GetId(), JobIds: []string{k.JobID}, StartsAt: timestamppb.New(at(workingDay(3), 10, 0)),
	})
	require.NoError(t, err)
	require.NoError(t, k.Owner.API.DeleteCustomer(ctx, k.GarageID, deact.GetId()))

	v := &visitor{Name: "QA Customer Deact", Email: email, Phone: phone, Plate: "31G-044.44"}
	id, verified := k.visit(t, v, at(workingDay(0), 10, 0))
	assert.Equal(t, requested, verified.GetStatus(), "auto-confirm is skipped")

	b := k.staffBooking(t, id)
	assert.Equal(t, requested, b.GetStatus())
	assert.Equal(t, deact.GetId(), b.GetCustomerId(), "linked to the deactivated customer")
	assert.True(t, b.GetCustomerDeactivated(), "flagged for staff")

	still, err := k.Owner.API.GetCustomer(ctx, k.GarageID, deact.GetId())
	require.NoError(t, err)
	assert.False(t, still.GetIsActive(), "not reactivated")

	_, err = k.Owner.API.ConfirmBooking(ctx, k.GarageID, id)
	fixture.RequireAPIError(t, err, http.StatusConflict, "CUSTOMER_INACTIVE")

	_, err = k.Owner.API.ActivateCustomer(ctx, k.GarageID, deact.GetId())
	require.NoError(t, err)

	got, err := k.Owner.API.ConfirmBooking(ctx, k.GarageID, id)
	require.NoError(t, err)
	assert.Equal(t, confirmed, got.GetStatus())
	assert.False(t, got.GetCustomerDeactivated())
}

// Scenario: E2E-BKG-022: the public page shows free starts only: the slot list
// holds start times and nothing else, and the job list has no price while the
// reference prices are off.
func TestThePublicPageShowsFreeStartsOnly(t *testing.T) {
	t.Parallel()

	k := newKit(t, "bkg022")
	day := workingDay(0)

	// One of the two places at 10:00 is taken.
	k.mustBook(t, at(day, 10, 0))

	res, err := fixture.Anonymous(t).ListPublicSlots(t.Context(), k.Slug, dateOf(day), next(day))
	require.NoError(t, err)

	tens := 0

	for _, s := range res.GetData() {
		if s.GetStartsAt().AsTime().Equal(at(day, 10, 0)) {
			tens++
		}
	}

	assert.Equal(t, 1, tens, "10:00 is listed once")
	assert.Equal(t, "Asia/Ho_Chi_Minh", res.GetTimezone())

	// The raw answer has start times and no other field of a slot.
	raw := getRaw(t, "/api/v1/public/booking-pages/"+k.Slug+"/slots?from="+dateOf(day)+"&to="+next(day))
	for _, field := range []string{"taken", "capacity", "endsAt", "name", "phone"} {
		assert.NotContains(t, raw, `"`+field+`"`, "a public slot has no %s", field)
	}

	page, err := fixture.Anonymous(t).GetPublicBookingPage(t.Context(), k.Slug)
	require.NoError(t, err)
	assert.False(t, page.GetShowReferencePrices())
	require.NotEmpty(t, page.GetJobs())

	for _, j := range page.GetJobs() {
		assert.Nil(t, j.LaborPrice, "no price while reference prices are off")
		assert.NotEmpty(t, j.GetName())
		assert.NotZero(t, j.GetDurationMinutes())
	}

	assert.EqualValues(t, 120, page.GetRules().GetMinLeadMinutes())
	assert.EqualValues(t, 30, page.GetRules().GetMaxAdvanceDays())
}

// getRaw reads a public path and returns the body.
func getRaw(t *testing.T, path string) string {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, env.Get(t).APIURL+path, http.NoBody)
	require.NoError(t, err)

	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)

	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))

	return string(body)
}

// Scenario: E2E-BKG-023: a page that cannot take bookings answers the same way
// in every case: booking switched off, a plan without booking, an unknown slug.
func TestAPageThatCannotTakeBookingsAnswersTheSame(t *testing.T) {
	t.Parallel()

	off, noPlan := newKit(t, "bkg023off"), newKit(t, "bkg023plan")

	s := shopSettings(off.Slug)
	no := false
	s.Enabled = &no
	off.saveSettings(t, s)

	switchToPlan(t, noPlan.Owner, "bkg023-no-booking", licensev1.Feature_FEATURE_BOOKING)

	slugs := map[string]string{"switched off": off.Slug, "plan without booking": noPlan.Slug, "unknown slug": "no-such-garage-xyz"}
	day := workingDay(0)

	var message string

	for name, slug := range slugs {
		anonymous := fixture.Anonymous(t)

		_, err := anonymous.GetPublicBookingPage(t.Context(), slug)
		fixture.RequireAPIError(t, err, http.StatusNotFound, "BOOKING_PAGE_NOT_FOUND")

		_, slotsErr := anonymous.ListPublicSlots(t.Context(), slug, dateOf(day), next(day))
		fixture.RequireAPIError(t, slotsErr, http.StatusNotFound, "BOOKING_PAGE_NOT_FOUND")

		if message == "" {
			message = client.AsAPIError(err).Message
		}

		assert.Equal(t, message, client.AsAPIError(err).Message, "%s: the same body for every case", name)
		assert.Equal(t, message, client.AsAPIError(slotsErr).Message, name)
	}

	v := newVisitor(t, "bkg023")
	_, err := noPlan.submit(t, v, at(day, 10, 0))
	fixture.RequireAPIError(t, err, http.StatusNotFound, "BOOKING_PAGE_NOT_FOUND")
}

// Scenario: E2E-BKG-024: the manage page works from its token, which travels in
// the body, a forged token is not found, and the booking is read-only once it
// started.
func TestTheManagePageWorksFromItsTokenAndIsReadOnlyAfterTheStart(t *testing.T) {
	t.Parallel()

	k := newKit(t, "bkg024")
	v := newVisitor(t, "bkg024")
	id, verified := k.visit(t, v, at(workingDay(0), 10, 0))
	anonymous := fixture.Anonymous(t)

	page, err := anonymous.GetPublicBooking(t.Context(), verified.GetManageToken())
	require.NoError(t, err)
	assert.Equal(t, id, page.GetId())
	assert.Equal(t, requested, page.GetStatus())
	assert.Equal(t, []string{k.JobID}, jobIDsOf(page))
	assert.Equal(t, "Asia/Ho_Chi_Minh", page.GetTimezone())
	assert.Equal(t, k.Slug, page.GetGarage().GetSlug())
	assert.False(t, page.GetReadOnly())
	assert.True(t, page.GetCanAddPhoto())

	forged := []byte(verified.GetManageToken())
	forged[len(forged)-1] ^= 1 // one character of the HMAC changes

	_, err = anonymous.GetPublicBooking(t.Context(), string(forged))
	fixture.RequireAPIError(t, err, http.StatusNotFound, "BOOKING_PAGE_NOT_FOUND")

	_, err = anonymous.GetPublicBooking(t.Context(), "nothing")
	fixture.RequireAPIError(t, err, http.StatusNotFound, "BOOKING_PAGE_NOT_FOUND")

	timeshift.BookingStartedAgo(t, id)

	page, err = anonymous.GetPublicBooking(t.Context(), verified.GetManageToken())
	require.NoError(t, err)
	assert.True(t, page.GetReadOnly(), "no action once the start has passed")
	assert.False(t, page.GetCanAddPhoto())
}

func jobIDsOf(b *bookingv1.PublicBooking) []string {
	ids := make([]string, 0, len(b.GetJobs()))
	for _, j := range b.GetJobs() {
		ids = append(ids, j.GetId())
	}

	return ids
}

// image makes a file of n bytes that a content sniffer reads as the type.
func image(contentType string, n int) []byte {
	var head []byte

	switch contentType {
	case "image/jpeg":
		head = []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00}
	case "image/png":
		head = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1A, '\n'}
	default:
		head = []byte("%PDF-1.4\n")
	}

	return append(head, bytes.Repeat([]byte{0x01}, n-len(head))...)
}

// Scenario: E2E-BKG-025: photos are refused before verification and accepted
// after it, within the limits: JPEG, PNG or WebP of at most 5 MB, three of them.
func TestPhotosAreRefusedBeforeVerificationAndLimitedAfterIt(t *testing.T) {
	t.Parallel()

	k := newKit(t, "bkg025")
	v := newVisitor(t, "bkg025")
	anonymous := fixture.Anonymous(t)
	created := k.mustSubmit(t, v, at(workingDay(0), 10, 0))

	// Before the verification the booking has no manage link; one forged with
	// the key of the stubbed stack opens nothing.
	err := anonymous.AddBookingPhoto(t.Context(), manageTokenOf(t, created.GetId()), "image/jpeg", image("image/jpeg", 1<<20))
	fixture.RequireAPIError(t, err, http.StatusNotFound, "BOOKING_PAGE_NOT_FOUND")

	verified := mustVerify(t, v, created)
	manage := verified.GetManageToken()

	require.NoError(t, anonymous.AddBookingPhoto(t.Context(), manage, "image/jpeg", image("image/jpeg", 1<<20)))

	refused := func(err error) {
		t.Helper()

		apiErr := client.AsAPIError(err)
		require.NotNil(t, apiErr, "%v", err)
		assert.Contains(t, []int{http.StatusUnprocessableEntity, http.StatusRequestEntityTooLarge}, apiErr.Status, apiErr.Error())
	}

	refused(anonymous.AddBookingPhoto(t.Context(), manage, "image/png", image("image/png", 6<<20)))
	refused(anonymous.AddBookingPhoto(t.Context(), manage, "application/pdf", image("application/pdf", 1<<10)))
	refused(anonymous.AddBookingPhoto(t.Context(), manage, "image/jpeg", []byte("not an image at all")))

	require.NoError(t, anonymous.AddBookingPhoto(t.Context(), manage, "image/png", image("image/png", 2<<20)))
	require.NoError(t, anonymous.AddBookingPhoto(t.Context(), manage, "image/jpeg", image("image/jpeg", 1<<10)))

	err = anonymous.AddBookingPhoto(t.Context(), manage, "image/jpeg", image("image/jpeg", 1<<10))
	fixture.RequireAPIError(t, err, http.StatusConflict, "BOOKING_PHOTO_LIMIT")

	page, err := anonymous.GetPublicBooking(t.Context(), manage)
	require.NoError(t, err)
	assert.EqualValues(t, 3, page.GetPhotoCount())
	assert.False(t, page.GetCanAddPhoto())

	b := k.staffBooking(t, created.GetId())
	require.Len(t, b.GetPhotoFileIds(), 3, "the photos show on the booking, view only")

	url, err := k.Owner.API.GetFileURL(t.Context(), k.GarageID, b.GetPhotoFileIds()[0])
	require.NoError(t, err)
	assert.NotEmpty(t, url.GetUrl())
}

// Scenario: E2E-BKG-038 (partial): the booking e-mail types are settings that a
// garage can switch off, essential ones among them, and the code e-mail is not:
// it is no setting, and cannot be switched off.
func TestTheCodeEmailIsNoSetting(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	k := newKit(t, "bkg038")

	settings, err := k.Owner.API.GetNotificationSettings(ctx, k.GarageID)
	require.NoError(t, err)

	types := map[notificationv1.NotificationType]*notificationv1.NotificationTypeSetting{}
	for _, s := range settings.GetTypes() {
		types[s.GetType()] = s
	}

	for _, typ := range []notificationv1.NotificationType{
		notificationv1.NotificationType_NOTIFICATION_TYPE_BOOKING_RECEIVED, notificationv1.NotificationType_NOTIFICATION_TYPE_BOOKING_CONFIRMED,
		notificationv1.NotificationType_NOTIFICATION_TYPE_BOOKING_REJECTED,
	} {
		require.Contains(t, types, typ)
		assert.True(t, types[typ].GetEssential(), "%s is essential: the marketing opt-out does not stop it", typ)
		assert.Equal(t, notificationv1.NotificationAudience_NOTIFICATION_AUDIENCE_CUSTOMER, types[typ].GetAudience())
	}

	require.Contains(t, types, notificationv1.NotificationType_NOTIFICATION_TYPE_BOOKING_NEW_STAFF)
	assert.NotContains(t, types, notificationv1.NotificationType_NOTIFICATION_TYPE_BOOKING_CODE, "the code e-mail is no setting")

	_, err = k.Owner.API.UpdateNotificationSettings(ctx, k.GarageID, "",
		&notificationv1.NotificationTypeSetting{Type: notificationv1.NotificationType_NOTIFICATION_TYPE_BOOKING_CODE, Enabled: false})
	require.Error(t, err, "the verification e-mail cannot be switched off")
	assert.Equal(t, http.StatusUnprocessableEntity, client.AsAPIError(err).Status)

	// A type switched off is skipped, and the code still goes.
	_, err = k.Owner.API.UpdateNotificationSettings(ctx, k.GarageID, "",
		&notificationv1.NotificationTypeSetting{Type: notificationv1.NotificationType_NOTIFICATION_TYPE_BOOKING_RECEIVED, Enabled: false})
	require.NoError(t, err)

	v := newVisitor(t, "bkg038")
	k.visit(t, v, at(workingDay(0), 10, 0))
	assert.Equal(t, 1, codesTo(t, v.Email), "the code e-mail was sent")

	time.Sleep(3 * time.Second) // the received e-mail would have gone by now

	n, err := fixture.Mailpit(t).Count(ctx, v.Email, "Đã nhận yêu cầu đặt lịch")
	require.NoError(t, err)
	assert.Zero(t, n, "the switched-off type was not sent")
}

// Scenario: E2E-BKG-039 (partial): unverified bookings are removed an hour after
// their hold ended, and not before.
func TestUnverifiedBookingsAreRemovedAnHourAfterTheirHold(t *testing.T) {
	t.Parallel()

	k := newKit(t, "bkg039")
	day := workingDay(0)

	recent := k.mustSubmit(t, newVisitor(t, "bkg039.recent"), at(day, 9, 0))
	old := k.mustSubmit(t, newVisitor(t, "bkg039.old"), at(day, 10, 0))

	timeshift.BookingHoldEnded(t, recent.GetId())
	timeshift.BookingHoldEndedAgo(t, old.GetId(), 2)

	require.Eventually(t, func() bool { return !timeshift.BookingExists(t, old.GetId()) }, 20*time.Second, 500*time.Millisecond,
		"the hourly job (every 2 seconds on this stack) deleted the booking whose hold ended two hours ago")
	assert.True(t, timeshift.BookingExists(t, recent.GetId()), "still inside the hour after the hold")
}

// Scenario: E2E-BKG-026: the owner page lists only the garages that take
// bookings, and only an owner sets it.
func TestTheOwnerPageListsOnlyTheGaragesThatTakeBookings(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	k := newKit(t, "bkg026")
	anonymous := fixture.Anonymous(t)

	switchToPlan(t, k.Owner, "bkg026-two-garages")

	second, err := k.Owner.API.CreateGarage(ctx, &tenantv1.Garage{Name: "Blackbox bkg026 second"})
	require.NoError(t, err)

	slug := "own-" + strings.ToLower(strings.ReplaceAll(k.Slug, "qa-", ""))

	page, err := k.Owner.API.UpdateBookingOwnerPage(ctx, slug)
	require.NoError(t, err)
	assert.Equal(t, slug, page.GetSlug())

	got, err := k.Owner.API.GetBookingOwnerPage(ctx)
	require.NoError(t, err)
	assert.Equal(t, slug, got.GetSlug())
	require.Len(t, got.GetGarages(), 1)

	list, err := anonymous.GetPublicBookingOwnerPage(ctx, slug)
	require.NoError(t, err)
	require.Len(t, list.GetGarages(), 1, "the garage with booking off is not listed")
	assert.Equal(t, "Blackbox bkg026", list.GetGarages()[0].GetName())
	assert.Equal(t, k.Slug, list.GetGarages()[0].GetSlug())

	// Booking on at the second garage: both are listed.
	secondSlug := "qa-" + strings.ToLower(second.GetId()[:13])

	_, err = k.Owner.API.UpdateBookingSettings(ctx, second.GetId(), shopSettings(secondSlug))
	require.NoError(t, err)

	list, err = anonymous.GetPublicBookingOwnerPage(ctx, slug)
	require.NoError(t, err)
	assert.Len(t, list.GetGarages(), 2)

	_, err = anonymous.GetPublicBookingOwnerPage(ctx, "no-such-owner-page")
	fixture.RequireAPIError(t, err, http.StatusNotFound, "BOOKING_PAGE_NOT_FOUND")

	// A slug of another owner is taken; staff do not have a page.
	other, _ := fixture.NewTrialOwner(t, "bkg026other")

	_, err = other.API.UpdateBookingOwnerPage(ctx, slug)
	fixture.RequireAPIError(t, err, http.StatusConflict, "ALREADY_EXISTS")

	manager := k.AddStaff(t, "Manager")
	_, err = manager.API.UpdateBookingOwnerPage(ctx, "staff-page")
	fixture.RequireAPIError(t, err, http.StatusForbidden, "OWNER_ONLY")

	// An empty slug removes the page.
	removed, err := k.Owner.API.UpdateBookingOwnerPage(ctx, "")
	require.NoError(t, err)
	assert.Empty(t, removed.GetSlug())

	_, err = anonymous.GetPublicBookingOwnerPage(ctx, slug)
	fixture.RequireAPIError(t, err, http.StatusNotFound, "BOOKING_PAGE_NOT_FOUND")
}

// Scenario: E2E-BKG-049: reference prices: the garage's switch decides whether a
// labor price shows on the public page and in the bookable jobs; a save that
// leaves the switch out keeps it; the confirmation e-mail says the final price
// comes from the quote.
func TestReferencePricesFollowTheGaragesSwitch(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	k := newKit(t, "bkg049")
	anonymous := fixture.Anonymous(t)

	priceOf := func(jobs []*bookingv1.BookableJob) *int64 {
		t.Helper()

		for _, j := range jobs {
			if j.GetId() == k.JobID {
				return j.LaborPrice
			}
		}

		t.Fatal("the job is not listed")

		return nil
	}

	page, err := anonymous.GetPublicBookingPage(ctx, k.Slug)
	require.NoError(t, err)
	assert.Nil(t, priceOf(page.GetJobs()), "off by default: no price")

	jobs, err := k.Owner.API.ListBookableJobs(ctx, k.GarageID)
	require.NoError(t, err)
	assert.Nil(t, priceOf(jobs))

	on := shopSettings(k.Slug)
	yes := true
	on.ShowReferencePrices = &yes

	saved := k.saveSettings(t, on)
	assert.True(t, saved.GetShowReferencePrices())

	page, err = anonymous.GetPublicBookingPage(ctx, k.Slug)
	require.NoError(t, err)
	assert.True(t, page.GetShowReferencePrices())
	require.NotNil(t, priceOf(page.GetJobs()))
	assert.EqualValues(t, 200000, *priceOf(page.GetJobs()), "the labor price, as a reference")

	jobs, err = k.Owner.API.ListBookableJobs(ctx, k.GarageID)
	require.NoError(t, err)
	require.NotNil(t, priceOf(jobs))

	// An older client saves without the field: the switch stays on.
	left := shopSettings(k.Slug)
	kept := k.saveSettings(t, left)
	assert.True(t, kept.GetShowReferencePrices(), "a save without the field keeps the stored value")

	// The confirmation e-mail says where the final price comes from.
	auto := shopSettings(k.Slug)
	auto.AutoConfirm = &yes
	k.saveSettings(t, auto)

	v := newVisitor(t, "bkg049")
	k.visit(t, v, at(workingDay(0), 10, 0))

	confirmation := mailTo(t, v.Email, "đã được xác nhận")
	assert.Contains(t, confirmation.Text, "báo giá")
	assert.NotContains(t, confirmation.Text, "200.000", "no price in the e-mail")

	// Cleaning up: the switch off again, and an explicit false does it.
	off := shopSettings(k.Slug)
	no := false
	off.ShowReferencePrices = &no
	assert.False(t, k.saveSettings(t, off).GetShowReferencePrices())

	page, err = anonymous.GetPublicBookingPage(ctx, k.Slug)
	require.NoError(t, err)
	assert.Nil(t, priceOf(page.GetJobs()))
}

// Scenario: E2E-BKG-050: a staff user with booking.read and booking.write and no
// quote.read lists the bookable jobs, with names and durations and no price,
// and makes a manual booking for a walk-in contact.
func TestAStaffUserWithoutQuoteReadCreatesABooking(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	k := newKit(t, "bkg050")

	r, err := k.Owner.API.CreateRole(ctx, &tenantv1.Role{
		Name:        "QA Booking Desk " + uuid.NewString()[:6],
		Permissions: []tenantv1.Permission{tenantv1.Permission_PERMISSION_BOOKING_READ, tenantv1.Permission_PERMISSION_BOOKING_WRITE},
	})
	require.NoError(t, err)

	g, err := k.Owner.API.CreateStaffGroup(ctx, k.GarageID, &tenantv1.StaffGroup{Name: r.GetName(), RoleId: r.GetId()})
	require.NoError(t, err)

	desk := k.AddStaff(t, g.GetName())

	jobs, err := desk.API.ListBookableJobs(ctx, k.GarageID)
	require.NoError(t, err, "the jobs list loads without quote.read")
	require.NotEmpty(t, jobs)
	assert.NotEmpty(t, jobs[0].GetName())
	assert.NotZero(t, jobs[0].GetDurationMinutes())
	assert.Nil(t, jobs[0].LaborPrice, "no price while the reference prices are off")

	email := fixture.UniqueEmail(t, "bkg050.walkin")
	created, err := desk.API.WithIdempotencyKey(uuid.NewString()).CreateBooking(ctx, k.GarageID, &bookingv1.CreateBookingRequest{
		Contact: &bookingv1.BookingContact{Name: "QA Walk-in 050", Email: email, Phone: fixture.UniquePhone()}, VehiclePlate: "51C-050.50",
		JobIds: []string{k.JobID}, StartsAt: timestamppb.New(at(workingDay(0), 10, 0)),
	})
	require.NoError(t, err, "booking.write alone creates the walk-in customer and the booking")
	assert.Equal(t, confirmed, created.GetStatus())

	// The user still has no access to quotes.
	_, err = desk.API.ListQuotes(ctx, k.GarageID)
	fixture.RequireAPIError(t, err, http.StatusForbidden, "PERMISSION_DENIED")

	// A booking made by staff, confirmed, is told to the customer by e-mail.
	mailTo(t, strings.ToLower(email), "đã được xác nhận")
}
