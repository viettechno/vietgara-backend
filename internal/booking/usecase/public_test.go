package usecase_test

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
	"github.com/viettechno/vietgara-backend/internal/booking/repository"
	"github.com/viettechno/vietgara-backend/internal/booking/usecase"
	"github.com/viettechno/vietgara-backend/internal/mocks"
	"github.com/viettechno/vietgara-backend/internal/platform/audit"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
)

const slug = "qa-gara"

var (
	otpSecret  = []byte("otp-secret-otp-secret-otp-secret")
	contactKey = []byte("contact-key-contact-key-contact!")
	ipKey      = []byte("ip-key-ip-key-ip-key-ip-key-ip-k")
)

type publicEnv struct {
	*deps

	Tx       *mocks.MockBookingTransactor
	Pages    *mocks.MockBookingPages
	Resolver *mocks.MockBookingCustomerResolver
	OTPs     *mocks.MockBookingOTPStore
	Mailer   *mocks.MockBookingCodeMailer
	Captcha  *mocks.MockBookingCaptcha
	Bursts   *mocks.MockBookingBursts
	Owners   *mocks.MockBookingOwners
}

func newPublic(t *testing.T) (*usecase.PublicUseCase, *usecase.UseCase, *publicEnv) {
	t.Helper()

	e := &publicEnv{
		Tx: mocks.NewMockBookingTransactor(t), Pages: mocks.NewMockBookingPages(t), Resolver: mocks.NewMockBookingCustomerResolver(t),
		OTPs: mocks.NewMockBookingOTPStore(t), Mailer: mocks.NewMockBookingCodeMailer(t), Captcha: mocks.NewMockBookingCaptcha(t),
		Bursts: mocks.NewMockBookingBursts(t), Owners: mocks.NewMockBookingOwners(t),
	}

	e.deps = &deps{
		Repo: mocks.NewMockBookingRepository(t), Garages: mocks.NewMockBookingGarageReader(t), Customers: mocks.NewMockBookingCustomers(t),
		Jobs: mocks.NewMockBookingJobs(t), Audit: mocks.NewMockBookingAuditLogger(t), Events: mocks.NewMockBookingEventPublisher(t),
		Photos: mocks.NewMockBookingPhotos(t), Documents: mocks.NewMockBookingDocumentCreator(t), Visits: mocks.NewMockBookingVisitStatusReader(t),
		Staff: mocks.NewMockBookingTechnicians(t),
	}
	e.readsBays()

	e.Tx.EXPECT().InGarage(mock.Anything, mock.Anything, mock.Anything).
		RunAndReturn(func(ctx context.Context, _ string, fn func(context.Context) error) error { return fn(ctx) }).Maybe()
	e.Tx.EXPECT().Run(mock.Anything, mock.Anything).
		RunAndReturn(func(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) }).Maybe()
	e.Audit.EXPECT().Record(mock.Anything, mock.Anything).Return(nil).Maybe()
	// A code is within its caps unless a test says otherwise.
	isCodeKey := mock.MatchedBy(func(k string) bool { return strings.HasPrefix(k, "codes-") })
	e.Bursts.EXPECT().TryHit(mock.Anything, isCodeKey, mock.Anything, mock.Anything).Return("token", true, nil).Maybe()
	e.Bursts.EXPECT().Release(mock.Anything, isCodeKey, mock.Anything).Return(nil).Maybe()
	e.Bursts.EXPECT().Hit(mock.Anything, isCodeKey, mock.Anything).Return(1, nil).Maybe()
	e.Garages.EXPECT().Timezone(mock.Anything, garageID).Return(zoneName, nil).Maybe()
	// An address can receive e-mail unless a test says otherwise.
	e.Mailer.EXPECT().Deliverable(mock.Anything, mock.Anything).Return(true, nil).Maybe()

	staff := usecase.New(usecase.Deps{
		Repo: e.Repo, Garages: e.Garages, Customers: e.Customers, Jobs: e.Jobs, Audit: e.Audit, Events: e.Events, Photos: e.Photos,
		Owners: e.Owners, Technicians: e.Staff, Documents: e.Documents, Visits: e.Visits, ManageKey: manageKey, ContactKey: contactKey,
		Now: func() time.Time { return now },
	})

	public := usecase.NewPublic(usecase.PublicDeps{
		UseCase: staff, Tx: e.Tx, Pages: e.Pages, Resolver: e.Resolver, OTPs: e.OTPs, Mailer: e.Mailer, Captcha: e.Captcha, Bursts: e.Bursts,
		OTPSecret: otpSecret, ContactKey: contactKey, IPKey: ipKey, NormalizePlate: normalizePlate,
	})

	return public, staff, e
}

// normalizePlate stands for the Customer module's normalizer, which cmd/server
// wires: upper-case, inner spaces collapsed, at least 4 letters or digits.
func normalizePlate(plate string) (string, error) {
	p := strings.ToUpper(strings.Join(strings.Fields(plate), " "))
	if len(strings.Trim(p, "-. ")) < 4 {
		return "", &domain.FieldError{Field: "vehiclePlate", Issue: apperror.IssueInvalid, Message: "vehiclePlate is invalid"}
	}

	return p, nil
}

func card() usecase.PageGarage {
	return usecase.PageGarage{Name: "Gara Anh Minh", Address: "1 Le Loi", Phone: "0901234567", Timezone: zoneName, Bookable: true}
}

func openSettings() domain.Settings {
	s := shop()
	s.Enabled, s.Slug = true, slug

	return s
}

// pageOpen expects the lookups that make a garage's page available.
func (e *publicEnv) pageOpen(s domain.Settings) {
	e.Pages.EXPECT().Page(mock.Anything, garageID).Return(card(), nil)
	e.Repo.EXPECT().GetSettings(mock.Anything, garageID).Return(s, nil)
}

func (e *publicEnv) slugKnown() {
	e.Repo.EXPECT().FindGarageBySlug(mock.Anything, slug).Return(garageID, nil)
}

func (e *publicEnv) captchaOff() { e.Captcha.EXPECT().Enabled().Return(false) }

func visitor() usecase.PublicCreateRequest {
	return usecase.PublicCreateRequest{
		Slug: slug, Contact: usecase.Contact{Name: " QA Visitor Hoa ", Email: " Visitor@Example.TEST ", Phone: "0933000013"},
		VehiclePlate: "29b-130.13", JobIDs: []string{jobID}, StartsAt: at(1, 10, 0), Description: " Brake noise ", Locale: "en",
		ClientIP: "203.0.113.7",
	}
}

func hashOf(email string) []byte { return domain.ContactHash(contactKey, email) }

// expectCreateBody expects what a creation does inside the garage's transaction,
// up to the limits.
func (e *publicEnv) expectLocksAndSlot(taken int) {
	e.Jobs.EXPECT().CheckActive(mock.Anything, garageID, []string{jobID}).Return(nil)
	e.Repo.EXPECT().LockContact(mock.Anything, hashOf("visitor@example.test")).Return(nil)
	e.Repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).Return(nil)
	e.Repo.EXPECT().BlockedOverlapping(mock.Anything, garageID, mock.Anything, mock.Anything).Return(nil, nil)
	e.Repo.EXPECT().HeldIntervals(mock.Anything, garageID, is(at(1, 10, 0)), is(at(1, 11, 0)), is(now), "").Return(held(taken), nil)
}

func TestPublicCreateHoldsTheSlotAndSendsTheCode(t *testing.T) {
	t.Parallel()

	public, _, e := newPublic(t)
	e.slugKnown()
	e.captchaOff()
	e.pageOpen(openSettings())
	e.expectLocksAndSlot(1)
	e.Repo.EXPECT().CountOpen(mock.Anything, garageID, hashOf("visitor@example.test"), "", is(now)).Return(1, nil)
	e.Repo.EXPECT().CountOpenPlatform(mock.Anything, hashOf("visitor@example.test"), "", is(now)).Return(4, nil)

	var created *domain.Booking

	e.Repo.EXPECT().CreateBooking(mock.Anything, mock.Anything).Run(func(_ context.Context, b *domain.Booking) { created = b }).Return(nil)

	var stored *domain.OTP

	e.OTPs.EXPECT().Put(mock.Anything, mock.Anything, mock.Anything).Run(func(_ context.Context, _ string, otp *domain.OTP) { stored = otp }).Return(nil)

	var mail usecase.CodeMail

	e.Mailer.EXPECT().SendCode(mock.Anything, mock.Anything).Run(func(_ context.Context, m usecase.CodeMail) { mail = m }).Return(nil)

	got, err := public.Create(t.Context(), visitor())
	require.NoError(t, err)

	require.NotNil(t, created)
	assert.Equal(t, created.ID, got.BookingID)
	assert.Equal(t, domain.StatusPendingVerification, created.Status)
	assert.Equal(t, domain.SourcePublic, created.Source)
	assert.Equal(t, "QA Visitor Hoa", created.ContactName)
	assert.Equal(t, "visitor@example.test", *created.ContactEmail)
	assert.Equal(t, "+84933000013", *created.ContactPhone)
	assert.Equal(t, "29B-130.13", created.VehiclePlate, "normalized like a vehicle's plate")
	assert.Equal(t, "Brake noise", created.Description)
	assert.Equal(t, "en", created.Locale)
	assert.Equal(t, hashOf("visitor@example.test"), created.ContactHash)
	assert.Nil(t, created.CustomerID, "no customer is made before the e-mail is verified")
	assert.True(t, created.StartsAt.Equal(at(1, 10, 0)))
	assert.True(t, got.HoldExpiresAt.Equal(now.Add(15*time.Minute)))
	assert.True(t, got.Challenge.ExpiresAt.Equal(now.Add(10*time.Minute)))
	assert.True(t, got.Challenge.ResendAt.Equal(now.Add(30*time.Second)))

	assert.Equal(t, "visitor@example.test", mail.Email)
	assert.Equal(t, "en", mail.Locale)
	assert.Equal(t, 10, mail.Minutes)
	assert.Equal(t, created.ID, mail.BookingID)
	assert.True(t, stored.Matches(otpSecret, created.ID, mail.Code), "what is kept is the HMAC of the code that was mailed")
}

func TestPublicCreateRefusesBadInput(t *testing.T) {
	t.Parallel()

	for field, change := range map[string]func(*usecase.PublicCreateRequest){
		"contact.name":  func(r *usecase.PublicCreateRequest) { r.Contact.Name = "  " },
		"contact.email": func(r *usecase.PublicCreateRequest) { r.Contact.Email = "" },
		"contact.phone": func(r *usecase.PublicCreateRequest) { r.Contact.Phone = "12" },
		"vehiclePlate":  func(r *usecase.PublicCreateRequest) { r.VehiclePlate = "x" },
		"jobIds":        func(r *usecase.PublicCreateRequest) { r.JobIDs = nil },
		"description":   func(r *usecase.PublicCreateRequest) { r.Description = string(make([]rune, 1001)) },
		"startsAt":      func(r *usecase.PublicCreateRequest) { r.StartsAt = time.Time{} },
	} {
		public, _, _ := newPublic(t)
		req := visitor()
		change(&req)

		_, err := public.Create(t.Context(), req)
		requireField(t, err, field)
	}

	public, _, _ := newPublic(t)
	req := visitor()
	req.Contact.Email = "not-an-email"

	_, err := public.Create(t.Context(), req)
	requireField(t, err, "contact.email")

	req = visitor()
	req.Contact.Name = string(make([]rune, 101))
	req.Contact.Name = "a" + req.Contact.Name

	_, err = public.Create(t.Context(), req)
	requireField(t, err, "contact.name")
}

func TestEveryPageThatCannotTakeBookingsAnswersTheSame(t *testing.T) {
	t.Parallel()

	closed := func(change func(*usecase.PageGarage, *domain.Settings)) (*usecase.PublicUseCase, *publicEnv) {
		public, _, e := newPublic(t)
		page, settings := card(), openSettings()
		change(&page, &settings)

		e.Pages.EXPECT().Page(mock.Anything, garageID).Return(page, nil)
		e.Repo.EXPECT().GetSettings(mock.Anything, garageID).Return(settings, nil)
		e.slugKnown()

		return public, e
	}

	for name, change := range map[string]func(*usecase.PageGarage, *domain.Settings){
		"inactive, locked or plan without booking": func(p *usecase.PageGarage, _ *domain.Settings) { p.Bookable = false },
		"switched off": func(_ *usecase.PageGarage, s *domain.Settings) { s.Enabled = false },
		"no slug":      func(_ *usecase.PageGarage, s *domain.Settings) { s.Slug = "" },
	} {
		public, _ := closed(change)

		_, err := public.GetPage(t.Context(), slug)
		requireApp(t, err, apperror.CodeNotFound, usecase.ReasonPageNotFound)

		public, _ = closed(change)

		_, err = public.ListSlots(t.Context(), slug, "2026-12-03", "2026-12-04", nil)
		requireApp(t, err, apperror.CodeNotFound, usecase.ReasonPageNotFound)

		public, e := closed(change)
		e.captchaOff()

		_, err = public.Create(t.Context(), visitor())
		requireApp(t, err, apperror.CodeNotFound, usecase.ReasonPageNotFound)

		_ = name
	}

	// An unknown or malformed slug is the same answer.
	public, _, e := newPublic(t)
	e.Repo.EXPECT().FindGarageBySlug(mock.Anything, "no-such-garage").Return("", domain.ErrPageNotFound)

	_, err := public.GetPage(t.Context(), "No-Such-Garage")
	requireApp(t, err, apperror.CodeNotFound, usecase.ReasonPageNotFound)

	public, _, _ = newPublic(t)
	_, err = public.GetPage(t.Context(), "x y")
	requireApp(t, err, apperror.CodeNotFound, usecase.ReasonPageNotFound)

	// A lookup that fails is a failure, not a missing page.
	public, _, e = newPublic(t)
	e.Repo.EXPECT().FindGarageBySlug(mock.Anything, slug).Return("", errBoom)

	_, err = public.GetPage(t.Context(), slug)
	requireApp(t, err, apperror.CodeInternal, "")
}

//nolint:funlen // one table of cases, read top to bottom
func TestPublicCreateRefusals(t *testing.T) {
	t.Parallel()

	t.Run("a full slot lists the next free starts", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		e.slugKnown()
		e.captchaOff()
		e.pageOpen(openSettings())
		e.expectLocksAndSlot(2)
		e.Repo.EXPECT().HeldIntervals(mock.Anything, garageID, mock.Anything, mock.Anything, mock.Anything, "").Return(nil, nil)

		_, err := public.Create(t.Context(), visitor())
		requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonSlotFull)
		assert.NotEmpty(t, asApp(t, err).Details, "the next free starts")
	})

	t.Run("the third open booking at one garage", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		e.slugKnown()
		e.captchaOff()
		e.pageOpen(openSettings())
		e.expectLocksAndSlot(0)
		e.Repo.EXPECT().CountOpen(mock.Anything, garageID, hashOf("visitor@example.test"), "", is(now)).Return(2, nil)

		_, err := public.Create(t.Context(), visitor())
		requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonLimitGarage)
	})

	t.Run("the sixth open booking across garages", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		e.slugKnown()
		e.captchaOff()
		e.pageOpen(openSettings())
		e.expectLocksAndSlot(0)
		e.Repo.EXPECT().CountOpen(mock.Anything, garageID, hashOf("visitor@example.test"), "", is(now)).Return(0, nil)
		e.Repo.EXPECT().CountOpenPlatform(mock.Anything, hashOf("visitor@example.test"), "", is(now)).Return(5, nil)

		_, err := public.Create(t.Context(), visitor())
		requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonLimitPlatform)
	})

	t.Run("a job the page does not offer", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		e.slugKnown()
		e.captchaOff()
		e.pageOpen(openSettings())
		e.Jobs.EXPECT().CheckActive(mock.Anything, garageID, []string{jobID}).Return(domain.ErrJobInactive)

		_, err := public.Create(t.Context(), visitor())
		requireField(t, err, "jobIds")
	})

	t.Run("a start that is not in the customer's slot list", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		e.slugKnown()
		e.captchaOff()
		e.pageOpen(openSettings())
		e.Jobs.EXPECT().CheckActive(mock.Anything, garageID, []string{jobID}).Return(nil)
		e.Repo.EXPECT().LockContact(mock.Anything, mock.Anything).Return(nil)
		e.Repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).Return(nil)
		e.Repo.EXPECT().BlockedOverlapping(mock.Anything, garageID, mock.Anything, mock.Anything).Return(nil, nil)

		req := visitor()
		req.StartsAt = now.Add(30 * time.Minute) // inside the lead time

		_, err := public.Create(t.Context(), req)
		requireField(t, err, "startsAt")
	})

	t.Run("the code could not be sent: the booking stands and no code is kept", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		e.slugKnown()
		e.captchaOff()
		e.pageOpen(openSettings())
		e.expectLocksAndSlot(0)
		e.Repo.EXPECT().CountOpen(mock.Anything, garageID, mock.Anything, "", is(now)).Return(0, nil)
		e.Repo.EXPECT().CountOpenPlatform(mock.Anything, mock.Anything, "", is(now)).Return(0, nil)
		e.Repo.EXPECT().CreateBooking(mock.Anything, mock.Anything).Return(nil)
		e.Mailer.EXPECT().SendCode(mock.Anything, mock.Anything).Return(errBoom) // and no Put is expected: nothing is stored for a code that did not go

		got, err := public.Create(t.Context(), visitor())
		require.NoError(t, err)
		assert.NotEmpty(t, got.BookingID)
	})

	t.Run("a code that cannot be stored leaves the booking as well", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		e.slugKnown()
		e.captchaOff()
		e.pageOpen(openSettings())
		e.expectLocksAndSlot(0)
		e.Repo.EXPECT().CountOpen(mock.Anything, garageID, mock.Anything, "", is(now)).Return(0, nil)
		e.Repo.EXPECT().CountOpenPlatform(mock.Anything, mock.Anything, "", is(now)).Return(0, nil)
		e.Repo.EXPECT().CreateBooking(mock.Anything, mock.Anything).Return(nil)
		e.Mailer.EXPECT().SendCode(mock.Anything, mock.Anything).Return(nil)
		e.OTPs.EXPECT().Put(mock.Anything, mock.Anything, mock.Anything).Return(errBoom)

		got, err := public.Create(t.Context(), visitor())
		require.NoError(t, err)
		assert.NotEmpty(t, got.BookingID)
	})

	t.Run("an address that cannot receive e-mail is refused before anything commits", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		e.slugKnown()
		e.captchaOff()
		e.pageOpen(openSettings())
		e.expectLocksAndSlot(0)
		e.Repo.EXPECT().CountOpen(mock.Anything, garageID, mock.Anything, "", is(now)).Return(0, nil)
		e.Repo.EXPECT().CountOpenPlatform(mock.Anything, mock.Anything, "", is(now)).Return(0, nil)
		e.Repo.EXPECT().CreateBooking(mock.Anything, mock.Anything).Return(nil)
		e.Mailer.ExpectedCalls = nil
		e.Mailer.EXPECT().Deliverable(mock.Anything, "visitor@example.test").Return(false, nil) // and no SendCode is expected

		_, err := public.Create(t.Context(), visitor())
		requireField(t, err, "contact.email")
		assert.Equal(t, "undeliverable", asApp(t, err).Details[0].Issue)
	})

	t.Run("a suppression list that cannot be read fails the creation", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		e.slugKnown()
		e.captchaOff()
		e.pageOpen(openSettings())
		e.expectLocksAndSlot(0)
		e.Repo.EXPECT().CountOpen(mock.Anything, garageID, mock.Anything, "", is(now)).Return(0, nil)
		e.Repo.EXPECT().CountOpenPlatform(mock.Anything, mock.Anything, "", is(now)).Return(0, nil)
		e.Repo.EXPECT().CreateBooking(mock.Anything, mock.Anything).Return(nil)
		e.Mailer.ExpectedCalls = nil
		e.Mailer.EXPECT().Deliverable(mock.Anything, mock.Anything).Return(false, errBoom)

		_, err := public.Create(t.Context(), visitor())
		requireApp(t, err, apperror.CodeInternal, "")
	})
}

func TestPublicCreateSendsTheCodeAfterTheTransactionCommits(t *testing.T) {
	t.Parallel()

	public, _, e := newPublic(t)
	e.slugKnown()
	e.captchaOff()
	e.pageOpen(openSettings())
	e.expectLocksAndSlot(0)
	e.Repo.EXPECT().CountOpen(mock.Anything, garageID, mock.Anything, "", is(now)).Return(0, nil)
	e.Repo.EXPECT().CountOpenPlatform(mock.Anything, mock.Anything, "", is(now)).Return(0, nil)

	var events []string

	e.Tx.ExpectedCalls = nil
	e.Tx.EXPECT().InGarage(mock.Anything, mock.Anything, mock.Anything).
		RunAndReturn(func(ctx context.Context, _ string, fn func(context.Context) error) error {
			events = append(events, "begin")
			err := fn(ctx)

			events = append(events, "end")

			return err
		})
	e.Repo.EXPECT().CreateBooking(mock.Anything, mock.Anything).
		RunAndReturn(func(context.Context, *domain.Booking) error { events = append(events, "insert"); return nil })
	e.Mailer.EXPECT().Deliverable(mock.Anything, mock.Anything).Return(true, nil).Maybe()
	e.Mailer.EXPECT().SendCode(mock.Anything, mock.Anything).
		RunAndReturn(func(context.Context, usecase.CodeMail) error { events = append(events, "send"); return nil })
	e.OTPs.EXPECT().Put(mock.Anything, mock.Anything, mock.Anything).
		RunAndReturn(func(context.Context, string, *domain.OTP) error { events = append(events, "put"); return nil })

	_, err := public.Create(t.Context(), visitor())
	require.NoError(t, err)
	assert.Equal(t, []string{"begin", "insert", "end", "begin", "send", "end", "put"}, events,
		"the booking commits before the e-mail goes, which holds none of its locks")
}

func TestPublicCreateSendsNothingWhenTheBookingDoesNotCommit(t *testing.T) {
	t.Parallel()

	public, _, e := newPublic(t)
	e.slugKnown()
	e.captchaOff()
	e.pageOpen(openSettings())
	e.expectLocksAndSlot(0)
	e.Repo.EXPECT().CountOpen(mock.Anything, garageID, mock.Anything, "", is(now)).Return(0, nil)
	e.Repo.EXPECT().CountOpenPlatform(mock.Anything, mock.Anything, "", is(now)).Return(0, nil)
	e.Repo.EXPECT().CreateBooking(mock.Anything, mock.Anything).Return(nil)

	// The transaction fails as it commits: no SendCode or Put is expected.
	e.Tx.ExpectedCalls = nil
	e.Tx.EXPECT().InGarage(mock.Anything, mock.Anything, mock.Anything).
		RunAndReturn(func(ctx context.Context, _ string, fn func(context.Context) error) error {
			if err := fn(ctx); err != nil {
				return err
			}

			return errBoom
		})

	_, err := public.Create(t.Context(), visitor())
	requireApp(t, err, apperror.CodeInternal, "")
}

//nolint:funlen // one table of cases, read top to bottom
func TestGuardTurnsTheCaptchaOnAfterABurst(t *testing.T) {
	t.Parallel()

	garageKey := "garage:" + garageID
	isIP := mock.MatchedBy(func(k string) bool { return strings.HasPrefix(k, "ip:") })
	notGarage := mock.MatchedBy(func(k string) bool { return k != garageKey && !strings.HasPrefix(k, "codes-") })

	// stopAfterGuard ends the creation right after the guard, at the job check.
	stopAfterGuard := func(e *publicEnv) {
		e.pageOpen(openSettings())
		e.Jobs.EXPECT().CheckActive(mock.Anything, garageID, mock.Anything).Return(errBoom)
	}

	t.Run("a creation within the limits needs no token", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		e.slugKnown()
		e.Captcha.EXPECT().Enabled().Return(true)
		e.Bursts.EXPECT().Hit(mock.Anything, garageKey, 10*time.Minute).Return(3, nil)
		e.Bursts.EXPECT().Hit(mock.Anything, isIP, time.Hour).Return(2, nil)
		e.Bursts.EXPECT().Has(mock.Anything, mock.Anything).Return(false, nil).Twice()
		stopAfterGuard(e)

		_, err := public.Create(t.Context(), visitor())
		requireApp(t, err, apperror.CodeInternal, "")
	})

	t.Run("the 21st creation of a garage in 10 minutes is answered 428", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		e.slugKnown()
		e.Captcha.EXPECT().Enabled().Return(true)
		e.Bursts.EXPECT().Hit(mock.Anything, garageKey, 10*time.Minute).Return(21, nil)
		e.Bursts.EXPECT().Set(mock.Anything, garageKey, time.Hour).Return(nil)
		e.Bursts.EXPECT().Hit(mock.Anything, isIP, time.Hour).Return(1, nil)
		e.Bursts.EXPECT().Has(mock.Anything, garageKey).Return(true, nil)
		e.Bursts.EXPECT().Has(mock.Anything, notGarage).Return(false, nil)

		_, err := public.Create(t.Context(), visitor())
		requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonCaptchaRequired)
	})

	t.Run("the sixth creation from one address in an hour is answered 428, the garage is not captcha'd", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		e.slugKnown()
		e.Captcha.EXPECT().Enabled().Return(true)
		e.Bursts.EXPECT().Hit(mock.Anything, garageKey, 10*time.Minute).Return(1, nil)
		e.Bursts.EXPECT().Has(mock.Anything, garageKey).Return(false, nil)
		e.Bursts.EXPECT().Hit(mock.Anything, isIP, time.Hour).Return(6, nil)
		e.Bursts.EXPECT().Set(mock.Anything, isIP, time.Hour).Return(nil)
		e.Bursts.EXPECT().Has(mock.Anything, isIP).Return(true, nil)

		_, err := public.Create(t.Context(), visitor())
		requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonCaptchaRequired)
	})

	t.Run("a valid token passes while the captcha is on", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		e.slugKnown()
		e.Captcha.EXPECT().Enabled().Return(true)
		e.Bursts.EXPECT().Hit(mock.Anything, mock.Anything, mock.Anything).Return(30, nil)
		e.Bursts.EXPECT().Set(mock.Anything, mock.Anything, time.Hour).Return(nil)
		e.Bursts.EXPECT().Has(mock.Anything, mock.Anything).Return(true, nil)
		e.Captcha.EXPECT().Verify(mock.Anything, "good-token", "203.0.113.7").Return(true, nil)
		stopAfterGuard(e)

		req := visitor()
		req.CaptchaToken = "good-token"

		_, err := public.Create(t.Context(), req)
		requireApp(t, err, apperror.CodeInternal, "") // past the captcha, into the failing job lookup
	})

	t.Run("a bad token, or none, asks again", func(t *testing.T) {
		t.Parallel()

		for name, verify := range map[string]func(*publicEnv){
			"refused": func(e *publicEnv) { e.Captcha.EXPECT().Verify(mock.Anything, "bad", mock.Anything).Return(false, nil) },
			"unreachable": func(e *publicEnv) {
				e.Captcha.EXPECT().Verify(mock.Anything, "bad", mock.Anything).Return(false, errBoom)
			},
		} {
			public, _, e := newPublic(t)
			e.slugKnown()
			e.Captcha.EXPECT().Enabled().Return(true)
			e.Bursts.EXPECT().Hit(mock.Anything, mock.Anything, mock.Anything).Return(1, nil)
			e.Bursts.EXPECT().Has(mock.Anything, mock.Anything).Return(true, nil)
			verify(e)

			req := visitor()
			req.CaptchaToken = "bad"

			_, err := public.Create(t.Context(), req)
			requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonCaptchaRequired)

			_ = name
		}
	})

	t.Run("an unknown address is counted by garage only", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		e.slugKnown()
		e.Captcha.EXPECT().Enabled().Return(true)
		e.Bursts.EXPECT().Hit(mock.Anything, garageKey, mock.Anything).Return(1, nil)
		e.Bursts.EXPECT().Has(mock.Anything, garageKey).Return(false, nil)
		stopAfterGuard(e)

		req := visitor()
		req.ClientIP = ""

		_, err := public.Create(t.Context(), req)
		requireApp(t, err, apperror.CodeInternal, "")
	})

	t.Run("counters that fail let the creation through", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		e.slugKnown()
		e.Captcha.EXPECT().Enabled().Return(true)
		e.Bursts.EXPECT().Hit(mock.Anything, garageKey, mock.Anything).Return(0, errBoom)
		e.Bursts.EXPECT().Hit(mock.Anything, isIP, mock.Anything).Return(0, errBoom)
		stopAfterGuard(e)

		_, err := public.Create(t.Context(), visitor())
		requireApp(t, err, apperror.CodeInternal, "") // not 428: past the guard, into the failing job lookup
	})

	t.Run("a flag that cannot be read, or set, still counts the creation that is over the limit", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		e.slugKnown()
		e.Captcha.EXPECT().Enabled().Return(true)
		e.Bursts.EXPECT().Hit(mock.Anything, garageKey, mock.Anything).Return(25, nil)
		e.Bursts.EXPECT().Set(mock.Anything, garageKey, time.Hour).Return(errBoom)
		e.Bursts.EXPECT().Hit(mock.Anything, isIP, mock.Anything).Return(7, nil)
		e.Bursts.EXPECT().Set(mock.Anything, isIP, time.Hour).Return(nil)
		e.Bursts.EXPECT().Has(mock.Anything, isIP).Return(false, errBoom)

		_, err := public.Create(t.Context(), visitor())
		requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonCaptchaRequired)
	})

	t.Run("an IPv6 address counts by its /64", func(t *testing.T) {
		t.Parallel()

		var keys []string

		for _, ip := range []string{"2001:db8:1:2:aaaa::1", "2001:db8:1:2:bbbb::9"} {
			public, _, e := newPublic(t)
			e.slugKnown()
			e.Captcha.EXPECT().Enabled().Return(true)
			e.Bursts.EXPECT().Hit(mock.Anything, garageKey, mock.Anything).Return(1, nil)
			e.Bursts.EXPECT().Has(mock.Anything, garageKey).Return(false, nil)
			e.Bursts.EXPECT().Hit(mock.Anything, isIP, time.Hour).
				Run(func(_ context.Context, key string, _ time.Duration) { keys = append(keys, key) }).Return(1, nil)
			e.Bursts.EXPECT().Has(mock.Anything, isIP).Return(false, nil)
			stopAfterGuard(e)

			req := visitor()
			req.ClientIP = ip

			_, _ = public.Create(t.Context(), req)
		}

		require.Len(t, keys, 2)
		assert.Equal(t, keys[0], keys[1])
		assert.NotContains(t, keys[0], "2001", "Redis holds no address")
	})
}

func TestCodesAreCapped(t *testing.T) {
	t.Parallel()

	contactKeyOf := func(email string) string { return "codes-contact:" + hex.EncodeToString(hashOf(email)) }

	t.Run("the fifth code of a booking is refused: no e-mail, the hold stays", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		e.bookingGarage()
		e.pageOpen(openSettings())
		e.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(pending(), nil)
		e.OTPs.EXPECT().Get(mock.Anything, mock.Anything).Return(domain.NewOTP(otpSecret, bookingID, "111111", now.Add(-31*time.Second), domain.OTPResendCooldown), nil)
		e.Bursts.ExpectedCalls = nil
		// Refused by the booking's cap before the address is touched: no other call is
		// expected, so the mock fails the test if the address is hit or a place is
		// given back that was never taken.
		e.Bursts.EXPECT().TryHit(mock.Anything, "codes-booking:"+bookingID, 2*time.Hour, 4).Return("", false, nil)

		_, err := public.ResendCode(t.Context(), bookingID)
		requireApp(t, err, apperror.CodeResourceExhausted, usecase.ReasonCodeLimit)
	})

	t.Run("the fourth code of a booking still goes", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		e.bookingGarage()
		e.pageOpen(openSettings())
		e.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(pending(), nil)
		e.OTPs.EXPECT().Get(mock.Anything, mock.Anything).Return(nil, nil)
		e.Bursts.ExpectedCalls = nil
		e.Bursts.EXPECT().TryHit(mock.Anything, "codes-booking:"+bookingID, 2*time.Hour, 4).Return("b-token", true, nil)
		e.Bursts.EXPECT().TryHit(mock.Anything, contactKeyOf("visitor@example.test"), time.Hour, 6).Return("a-token", true, nil)
		e.OTPs.EXPECT().Put(mock.Anything, mock.Anything, mock.Anything).Return(nil)
		e.Mailer.EXPECT().SendCode(mock.Anything, mock.Anything).Return(nil)

		_, err := public.ResendCode(t.Context(), bookingID)
		require.NoError(t, err)
	})

	t.Run("the seventh code to one address in an hour is refused at create, and no booking is made", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		e.slugKnown()
		e.captchaOff()
		e.pageOpen(openSettings())
		e.expectLocksAndSlot(0)
		e.Repo.EXPECT().CountOpen(mock.Anything, garageID, mock.Anything, "", is(now)).Return(0, nil)
		e.Repo.EXPECT().CountOpenPlatform(mock.Anything, mock.Anything, "", is(now)).Return(0, nil)
		e.Repo.EXPECT().CreateBooking(mock.Anything, mock.Anything).Return(nil)
		e.Bursts.ExpectedCalls = nil
		e.Bursts.EXPECT().TryHit(mock.Anything, mock.MatchedBy(func(k string) bool { return strings.HasPrefix(k, "codes-booking:") }), mock.Anything, 4).Return("b-token", true, nil)
		e.Bursts.EXPECT().TryHit(mock.Anything, contactKeyOf("visitor@example.test"), time.Hour, 6).Return("", false, nil)
		// The place taken in the booking's counter goes back.
		e.Bursts.EXPECT().Release(mock.Anything, mock.MatchedBy(func(k string) bool { return strings.HasPrefix(k, "codes-booking:") }), "b-token").Return(nil)

		_, err := public.Create(t.Context(), visitor())
		requireApp(t, err, apperror.CodeResourceExhausted, usecase.ReasonCodeLimit)
		// The transaction returns the error, so the insert rolls back with it.
	})

	t.Run("counters that fail let the code through", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		e.bookingGarage()
		e.pageOpen(openSettings())
		e.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(pending(), nil)
		e.OTPs.EXPECT().Get(mock.Anything, mock.Anything).Return(nil, nil)
		e.Bursts.ExpectedCalls = nil
		e.Bursts.EXPECT().TryHit(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return("", false, errBoom)
		e.OTPs.EXPECT().Put(mock.Anything, mock.Anything, mock.Anything).Return(nil)
		e.Mailer.EXPECT().SendCode(mock.Anything, mock.Anything).Return(nil)

		_, err := public.ResendCode(t.Context(), bookingID)
		require.NoError(t, err)
	})

	t.Run("the wait between codes is configurable", func(t *testing.T) {
		t.Parallel()

		_, staff, e := newPublic(t)
		public := usecase.NewPublic(usecase.PublicDeps{
			UseCase: staff, Tx: e.Tx, Pages: e.Pages, Resolver: e.Resolver, OTPs: e.OTPs, Mailer: e.Mailer, Captcha: e.Captcha, Bursts: e.Bursts,
			OTPSecret: otpSecret, ContactKey: contactKey, IPKey: ipKey, NormalizePlate: normalizePlate, ResendCooldown: 3 * time.Second,
		})

		e.bookingGarage()
		e.pageOpen(openSettings())
		e.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(pending(), nil)
		e.OTPs.EXPECT().Get(mock.Anything, mock.Anything).Return(nil, nil)
		e.OTPs.EXPECT().Put(mock.Anything, mock.Anything, mock.Anything).Return(nil)
		e.Mailer.EXPECT().SendCode(mock.Anything, mock.Anything).Return(nil)

		got, err := public.ResendCode(t.Context(), bookingID)
		require.NoError(t, err)
		assert.True(t, got.ResendAt.Equal(now.Add(3*time.Second)))
	})
}

const hour = time.Hour

var addressKey = "codes-contact:" + hex.EncodeToString(hashOf("visitor@example.test"))

// used says how many places of a counter are taken, by taking the free ones.
func used(t *testing.T, b *repository.MemoryBursts, key string, window time.Duration, limit int) int {
	t.Helper()

	free := 0

	for {
		_, ok, err := b.TryHit(t.Context(), key, window, limit)
		require.NoError(t, err)

		if !ok {
			return limit - free
		}

		free++
	}
}

// publicWithCounter is a public use case over a real in-memory counter and no
// wait between codes.
func publicWithCounter(t *testing.T) (*usecase.PublicUseCase, *publicEnv, *repository.MemoryBursts) {
	t.Helper()

	_, staff, e := newPublic(t)
	bursts := repository.NewMemoryBursts(nil)
	public := usecase.NewPublic(usecase.PublicDeps{
		UseCase: staff, Tx: e.Tx, Pages: e.Pages, Resolver: e.Resolver, OTPs: e.OTPs, Mailer: e.Mailer, Captcha: e.Captcha, Bursts: bursts,
		OTPSecret: otpSecret, ContactKey: contactKey, IPKey: ipKey, NormalizePlate: normalizePlate,
	})

	return public, e, bursts
}

// resendEnv is publicWithCounter with the garage's page open and a pending
// booking for each id.
func resendEnv(t *testing.T, bookingIDs ...string) (*usecase.PublicUseCase, *publicEnv, *repository.MemoryBursts) {
	t.Helper()

	public, e, bursts := publicWithCounter(t)
	e.pageOpen(openSettings())

	for _, id := range bookingIDs {
		b := pending()
		b.ID = id
		e.Repo.EXPECT().FindGarageOfBooking(mock.Anything, id).Return(garageID, nil)
		e.Repo.EXPECT().FindBooking(mock.Anything, garageID, id, true).Return(b, nil)
	}

	return public, e, bursts
}

// Only a code the mail sender accepted counts against the caps: a refusal, by
// either cap, by the wait between codes or by an address that cannot receive
// e-mail, leaves the counts as they were (decision D49).
func TestOnlyIssuedCodesCount(t *testing.T) {
	t.Parallel()

	t.Run("refused resends of a full booking do not use the address's six", func(t *testing.T) {
		t.Parallel()

		public, e, bursts := resendEnv(t, bookingID)
		e.OTPs.EXPECT().Get(mock.Anything, mock.Anything).Return(nil, nil)
		e.OTPs.EXPECT().Put(mock.Anything, mock.Anything, mock.Anything).Return(nil)
		e.Mailer.EXPECT().SendCode(mock.Anything, mock.Anything).Return(nil)

		// The booking's 4 codes (here all resends) go.
		for range domain.MaxCodesPerBooking {
			_, err := public.ResendCode(t.Context(), bookingID)
			require.NoError(t, err)
		}

		// Every further resend is refused, however often it is tried.
		for range 5 {
			_, err := public.ResendCode(t.Context(), bookingID)
			requireApp(t, err, apperror.CodeResourceExhausted, usecase.ReasonCodeLimit)
		}

		assert.Equal(t, 4, used(t, bursts, addressKey, hour, 100), "the address was counted for the 4 codes sent, not for the refusals")
		assert.Equal(t, 4, used(t, bursts, "codes-booking:"+bookingID, 2*hour, 100))
	})

	t.Run("six codes across bookings go, the seventh is refused and not counted", func(t *testing.T) {
		t.Parallel()

		other := "33333333-3333-3333-3333-333333333333"
		public, e, bursts := resendEnv(t, bookingID, other)
		e.OTPs.EXPECT().Get(mock.Anything, mock.Anything).Return(nil, nil)
		e.OTPs.EXPECT().Put(mock.Anything, mock.Anything, mock.Anything).Return(nil)
		e.Mailer.EXPECT().SendCode(mock.Anything, mock.Anything).Return(nil)

		for range domain.MaxCodesPerBooking {
			_, err := public.ResendCode(t.Context(), bookingID)
			require.NoError(t, err)
		}

		for range domain.MaxCodesPerContact - domain.MaxCodesPerBooking {
			_, err := public.ResendCode(t.Context(), other)
			require.NoError(t, err)
		}

		for range 3 {
			_, err := public.ResendCode(t.Context(), other)
			requireApp(t, err, apperror.CodeResourceExhausted, usecase.ReasonCodeLimit)
		}

		assert.Equal(t, domain.MaxCodesPerContact, used(t, bursts, addressKey, hour, domain.MaxCodesPerContact))
		assert.Equal(t, 2, used(t, bursts, "codes-booking:"+other, 2*hour, 100), "the refused codes did not count for the booking either")
	})

	t.Run("a resend that comes too soon counts nothing", func(t *testing.T) {
		t.Parallel()

		public, e, bursts := resendEnv(t, bookingID)
		e.OTPs.EXPECT().Get(mock.Anything, mock.Anything).Return(domain.NewOTP(otpSecret, bookingID, "111111", now, domain.OTPResendCooldown), nil)

		for range 3 {
			_, err := public.ResendCode(t.Context(), bookingID)
			require.Error(t, err)
		}

		assert.Zero(t, used(t, bursts, addressKey, hour, 100))
		assert.Zero(t, used(t, bursts, "codes-booking:"+bookingID, 2*hour, 100))
	})

	t.Run("an address that cannot receive e-mail counts nothing", func(t *testing.T) {
		t.Parallel()

		public, e, bursts := resendEnv(t, bookingID)
		e.Mailer.ExpectedCalls = nil
		e.Mailer.EXPECT().Deliverable(mock.Anything, mock.Anything).Return(false, nil)
		e.OTPs.EXPECT().Get(mock.Anything, mock.Anything).Return(nil, nil)

		_, err := public.ResendCode(t.Context(), bookingID)
		require.Error(t, err)

		assert.Zero(t, used(t, bursts, addressKey, hour, 100))
		assert.Zero(t, used(t, bursts, "codes-booking:"+bookingID, 2*hour, 100))
	})
}

// A send the mail sender does not accept counts nothing, and the visitor may ask
// again at once.
func TestAFailedSendCountsNothing(t *testing.T) {
	t.Parallel()

	t.Run("a resend whose e-mail is not sent counts nothing and says so", func(t *testing.T) {
		t.Parallel()

		public, e, bursts := resendEnv(t, bookingID)
		e.OTPs.EXPECT().Get(mock.Anything, mock.Anything).Return(nil, nil)
		e.Mailer.EXPECT().SendCode(mock.Anything, mock.Anything).Return(errBoom).Times(domain.MaxCodesPerBooking + 2)

		// More failures than either cap would allow sends: none of them is counted.
		for range domain.MaxCodesPerBooking + 2 {
			_, err := public.ResendCode(t.Context(), bookingID)
			requireApp(t, err, apperror.CodeUnavailable, usecase.ReasonEmailSendFailed)
		}

		assert.Zero(t, used(t, bursts, addressKey, hour, 100))
		assert.Zero(t, used(t, bursts, "codes-booking:"+bookingID, 2*hour, 100))
	})

	t.Run("a send that fails because the address is undeliverable keeps its own answer", func(t *testing.T) {
		t.Parallel()

		public, e, bursts := resendEnv(t, bookingID)
		e.OTPs.EXPECT().Get(mock.Anything, mock.Anything).Return(nil, nil)
		e.Mailer.EXPECT().SendCode(mock.Anything, mock.Anything).
			Return(&domain.FieldError{Field: "contact.email", Issue: "undeliverable", Message: "contact.email cannot receive e-mail"})

		_, err := public.ResendCode(t.Context(), bookingID)
		requireApp(t, err, apperror.CodeInvalidArgument, apperror.ReasonValidation)

		assert.Zero(t, used(t, bursts, addressKey, hour, 100))
	})

	t.Run("a create whose e-mail is not sent counts nothing and may be resent at once", func(t *testing.T) {
		t.Parallel()

		public, e, bursts := publicWithCounter(t)

		e.slugKnown()
		e.captchaOff()
		e.pageOpen(openSettings())
		e.expectLocksAndSlot(0)
		e.Repo.EXPECT().CountOpen(mock.Anything, garageID, mock.Anything, "", is(now)).Return(0, nil)
		e.Repo.EXPECT().CountOpenPlatform(mock.Anything, mock.Anything, "", is(now)).Return(0, nil)
		e.Repo.EXPECT().CreateBooking(mock.Anything, mock.Anything).Return(nil)
		e.Mailer.EXPECT().SendCode(mock.Anything, mock.Anything).Return(errBoom)

		got, err := public.Create(t.Context(), visitor())
		require.NoError(t, err, "the booking is made; the visitor asks for the code again")
		assert.True(t, got.Challenge.ResendAt.Equal(now), "no code was kept, so no wait: %s", got.Challenge.ResendAt)

		assert.Zero(t, used(t, bursts, addressKey, hour, 100))
		assert.Zero(t, used(t, bursts, "codes-booking:"+got.BookingID, 2*hour, 100))
	})

	t.Run("a create whose e-mail is sent keeps the wait", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		e.slugKnown()
		e.captchaOff()
		e.pageOpen(openSettings())
		e.expectLocksAndSlot(0)
		e.Repo.EXPECT().CountOpen(mock.Anything, garageID, mock.Anything, "", is(now)).Return(0, nil)
		e.Repo.EXPECT().CountOpenPlatform(mock.Anything, mock.Anything, "", is(now)).Return(0, nil)
		e.Repo.EXPECT().CreateBooking(mock.Anything, mock.Anything).Return(nil)
		e.Mailer.EXPECT().SendCode(mock.Anything, mock.Anything).Return(nil)
		e.OTPs.EXPECT().Put(mock.Anything, mock.Anything, mock.Anything).Return(nil)

		got, err := public.Create(t.Context(), visitor())
		require.NoError(t, err)
		assert.True(t, got.Challenge.ResendAt.Equal(now.Add(domain.OTPResendCooldown)))
	})
}

func TestPublicListSlotsShowsFreeStartsOnly(t *testing.T) {
	t.Parallel()

	public, _, e := newPublic(t)
	e.slugKnown()
	e.pageOpen(openSettings())
	e.Repo.EXPECT().BlockedOverlapping(mock.Anything, garageID, mock.Anything, mock.Anything).Return(nil, nil)
	e.Repo.EXPECT().HeldIntervals(mock.Anything, garageID, mock.Anything, mock.Anything, is(now), "").Return([]domain.Held{
		{StartsAt: at(1, 10, 0), EndsAt: at(1, 11, 0)},
		{StartsAt: at(1, 10, 0), EndsAt: at(1, 11, 0)},
		{StartsAt: at(1, 9, 0), EndsAt: at(1, 10, 0)},
	}, nil)

	got, err := public.ListSlots(t.Context(), slug, "2026-12-03", "2026-12-04", nil)
	require.NoError(t, err)

	assert.Equal(t, zoneName, got.Timezone)
	require.Len(t, got.Starts, 7, "8 starts, the full 10:00 one left out")

	for _, s := range got.Starts {
		assert.False(t, s.Equal(at(1, 10, 0)))
	}

	public, _, e = newPublic(t)
	e.slugKnown()
	e.pageOpen(openSettings())

	_, err = public.ListSlots(t.Context(), slug, "2026-12-03", "2026-12-30", nil)
	requireField(t, err, "to")

	public, _, e = newPublic(t)
	e.slugKnown()
	e.pageOpen(openSettings())
	e.Repo.EXPECT().BlockedOverlapping(mock.Anything, garageID, mock.Anything, mock.Anything).Return(nil, errBoom)

	_, err = public.ListSlots(t.Context(), slug, "2026-12-03", "2026-12-04", nil)
	requireApp(t, err, apperror.CodeInternal, "")
}

func TestGetPage(t *testing.T) {
	t.Parallel()

	for name, shown := range map[string]bool{"reference prices off": false, "reference prices on": true} {
		public, _, e := newPublic(t)
		e.slugKnown()

		s := openSettings()
		s.ShowReferencePrices = shown
		e.pageOpen(s)
		e.Jobs.EXPECT().Active(mock.Anything, garageID).Return([]usecase.JobView{
			{ID: jobID, Name: "Wheel alignment", Category: "Chassis", DurationMinutes: 60, LaborPrice: 150000},
		}, nil)

		page, err := public.GetPage(t.Context(), " QA-Gara ")
		require.NoError(t, err, name)
		assert.Equal(t, "Gara Anh Minh", page.Garage.Name)
		assert.Equal(t, slug, page.Garage.Slug)
		require.Len(t, page.Jobs, 1)
		assert.Equal(t, shown, page.Settings.ShowReferencePrices)

		if shown {
			require.NotNil(t, page.Jobs[0].LaborPrice, name)
			assert.EqualValues(t, 150000, *page.Jobs[0].LaborPrice)
		} else {
			assert.Nil(t, page.Jobs[0].LaborPrice, "no price while the switch is off")
		}
	}

	public, _, e := newPublic(t)
	e.slugKnown()
	e.pageOpen(openSettings())
	e.Jobs.EXPECT().Active(mock.Anything, garageID).Return(nil, errBoom)

	_, err := public.GetPage(t.Context(), slug)
	requireApp(t, err, apperror.CodeInternal, "")
}

// pending is an unverified booking of the visitor, with a live hold.
func pending() *domain.Booking {
	b := domain.NewPublicBooking(bookingID, garageID, at(1, 10, 0), at(1, 11, 0), now.Add(-5*time.Minute))
	email, phone := "visitor@example.test", "+84933000013"
	b.ContactName, b.ContactEmail, b.ContactPhone, b.ContactHash = "QA Visitor Hoa", &email, &phone, hashOf(email)
	b.VehiclePlate, b.JobIDs, b.Locale = "29B-130.13", []string{jobID}, "en"

	return b
}

func (e *publicEnv) bookingGarage() {
	e.Repo.EXPECT().FindGarageOfBooking(mock.Anything, bookingID).Return(garageID, nil)
}

// storedCode makes the booking have the code 123456 issued at now.
func (e *publicEnv) storedCode(attempts int) *domain.OTP {
	otp := domain.NewOTP(otpSecret, bookingID, "123456", now, domain.OTPResendCooldown)
	otp.Attempts = attempts
	e.OTPs.EXPECT().Get(mock.Anything, domain.OTPKey(bookingID)).Return(otp, nil)

	return otp
}

// expectVerifyLocks expects the reads and locks of a verification, in the order
// of a creation: the contact, then the day.
func (e *publicEnv) expectVerifyLocks(b *domain.Booking) {
	e.bookingGarage()
	e.pageOpen(openSettings())
	e.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(b, nil)
	e.Repo.EXPECT().LockContact(mock.Anything, b.ContactHash).Return(nil)
	e.Repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).Return(nil)

	locked := *b
	e.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(&locked, nil)
}

// expectVerifyChecks expects the capacity and limits checks, the candidate left
// out of the count (D18).
func (e *publicEnv) expectVerifyChecks(b *domain.Booking, atGarage, everywhere int) {
	e.Repo.EXPECT().HeldIntervals(mock.Anything, garageID, is(b.StartsAt), is(b.EndsAt), is(now), bookingID).Return(nil, nil)
	e.Repo.EXPECT().CountOpen(mock.Anything, garageID, b.ContactHash, bookingID, is(now)).Return(atGarage, nil)

	if atGarage < domain.MaxOpenPerGarage {
		e.Repo.EXPECT().CountOpenPlatform(mock.Anything, b.ContactHash, bookingID, is(now)).Return(everywhere, nil)
	}
}

// expectView expects what the manage token and the view read.
func (e *publicEnv) expectView(photos int) {
	e.Pages.EXPECT().Page(mock.Anything, garageID).Return(card(), nil).Maybe()
	e.Jobs.EXPECT().Named(mock.Anything, garageID, []string{jobID}).Return([]usecase.JobView{{ID: jobID, Name: "Wheel alignment"}}, nil)
	e.Photos.EXPECT().Count(mock.Anything, garageID, bookingID).Return(photos, nil)
}

func an2() usecase.Resolved {
	return usecase.Resolved{CustomerID: customerID, VehicleID: vehicleID}
}

//nolint:funlen // one table of cases, read top to bottom
func TestPublicVerify(t *testing.T) {
	t.Parallel()

	token, err := domain.ManageToken(manageKey, bookingID)
	require.NoError(t, err)

	t.Run("a manual garage leaves the booking requested and tells staff", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		b := pending()
		e.expectVerifyLocks(b)
		e.storedCode(0)
		e.expectVerifyChecks(b, 1, 4)
		e.Resolver.EXPECT().Resolve(mock.Anything, usecase.ResolveRequest{
			GarageID: garageID, Name: "QA Visitor Hoa", Email: "visitor@example.test", Phone: "+84933000013", Locale: "en", Plate: "29B-130.13",
		}).Return(usecase.Resolved{CustomerID: customerID, VehicleID: vehicleID, PhoneOwnerID: "other-customer"}, nil)

		var saved *domain.Booking

		e.Repo.EXPECT().SaveBooking(mock.Anything, mock.Anything).Run(func(_ context.Context, b *domain.Booking) { saved = b }).Return(nil)
		e.Events.EXPECT().Publish(mock.Anything, usecase.EventRequested, garageID, "", mock.Anything).Return(nil)
		e.OTPs.EXPECT().Delete(mock.Anything, domain.OTPKey(bookingID)).Return(nil)
		e.expectView(0)

		got, err := public.Verify(t.Context(), bookingID, " 123456 ")
		require.NoError(t, err)

		assert.Equal(t, domain.StatusRequested, got.Status)
		assert.Equal(t, token, got.ManageToken)
		assert.Equal(t, domain.StatusRequested, got.Booking.Status)
		assert.False(t, got.Booking.ReadOnly)
		assert.True(t, got.Booking.CanAddPhoto)
		assert.Equal(t, "Wheel alignment", got.Booking.Jobs[0].Name)

		require.NotNil(t, saved)
		assert.Equal(t, customerID, *saved.CustomerID)
		assert.Equal(t, vehicleID, *saved.VehicleID)
		assert.Equal(t, "other-customer", *saved.PhoneConflictCustomerID, "the flag for staff")
		assert.Equal(t, "+84933000013", *saved.ContactPhone, "what was typed stays on the booking")
		assert.Nil(t, saved.HoldExpiresAt)
	})

	t.Run("auto-confirm confirms it, and says where from", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		b := pending()
		settings := openSettings()
		settings.AutoConfirm = true

		e.bookingGarage()
		e.Pages.EXPECT().Page(mock.Anything, garageID).Return(card(), nil)
		e.Repo.EXPECT().GetSettings(mock.Anything, garageID).Return(settings, nil)
		e.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, mock.Anything).Return(b, nil)
		e.Repo.EXPECT().LockContact(mock.Anything, b.ContactHash).Return(nil)
		e.Repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).Return(nil)
		e.storedCode(0)
		e.expectVerifyChecks(b, 0, 0)
		e.Resolver.EXPECT().Resolve(mock.Anything, mock.Anything).Return(an2(), nil)
		e.Repo.EXPECT().SaveBooking(mock.Anything, mock.Anything).Return(nil)
		e.Events.EXPECT().Publish(mock.Anything, usecase.EventConfirmed, garageID, "", mock.MatchedBy(func(p any) bool {
			raw, _ := json.Marshal(p)

			return strings.Contains(string(raw), `"origin":"public_verify"`) && !strings.Contains(string(raw), "visitor@") &&
				!strings.Contains(string(raw), "QA Visitor") && !strings.Contains(string(raw), "29B")
		})).Return(nil)
		e.OTPs.EXPECT().Delete(mock.Anything, mock.Anything).Return(nil)
		e.expectView(1)

		got, err := public.Verify(t.Context(), bookingID, "123456")
		require.NoError(t, err)
		assert.Equal(t, domain.StatusConfirmed, got.Status)
	})

	t.Run("a deactivated customer, or no-shows under the rule, keep it requested", func(t *testing.T) {
		t.Parallel()

		for name, tc := range map[string]struct {
			resolved  usecase.Resolved
			noShows   int
			manual    bool
			countedNS bool
		}{
			"deactivated":              {resolved: usecase.Resolved{CustomerID: customerID, Deactivated: true}},
			"two no-shows, rule on":    {resolved: an2(), noShows: 2, manual: true, countedNS: true},
			"one no-show, rule on":     {resolved: an2(), noShows: 1, manual: true, countedNS: true},
			"two no-shows, rule off":   {resolved: an2(), noShows: 2},
			"deactivated with no rule": {resolved: usecase.Resolved{CustomerID: customerID, Deactivated: true}, manual: true},
		} {
			public, _, e := newPublic(t)
			b := pending()
			settings := openSettings()
			settings.AutoConfirm, settings.ManualAfterNoShows = true, tc.manual

			e.bookingGarage()
			e.Pages.EXPECT().Page(mock.Anything, garageID).Return(card(), nil)
			e.Repo.EXPECT().GetSettings(mock.Anything, garageID).Return(settings, nil)
			e.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, mock.Anything).Return(b, nil)
			e.Repo.EXPECT().LockContact(mock.Anything, b.ContactHash).Return(nil)
			e.Repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).Return(nil)
			e.storedCode(0)
			e.expectVerifyChecks(b, 0, 0)
			e.Resolver.EXPECT().Resolve(mock.Anything, mock.Anything).Return(tc.resolved, nil)

			if tc.countedNS {
				e.Repo.EXPECT().CountNoShows(mock.Anything, garageID, b.ContactHash).Return(tc.noShows, nil)
			}

			e.Repo.EXPECT().SaveBooking(mock.Anything, mock.Anything).Return(nil)
			e.OTPs.EXPECT().Delete(mock.Anything, mock.Anything).Return(nil)
			e.expectView(0)

			wantConfirmed := !tc.resolved.Deactivated && (!tc.manual || tc.noShows < 2)

			if wantConfirmed {
				e.Events.EXPECT().Publish(mock.Anything, usecase.EventConfirmed, garageID, "", mock.Anything).Return(nil)
			} else {
				e.Events.EXPECT().Publish(mock.Anything, usecase.EventRequested, garageID, "", mock.Anything).Return(nil)
			}

			got, err := public.Verify(t.Context(), bookingID, "123456")
			require.NoError(t, err, name)
			assert.Equal(t, wantConfirmed, got.Status == domain.StatusConfirmed, name)
		}
	})

	t.Run("an expired hold is gone, and the code is not tried", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		b := pending()
		expired := now.Add(-time.Minute)
		b.HoldExpiresAt = &expired
		e.expectVerifyLocks(b)

		_, err := public.Verify(t.Context(), bookingID, "123456")
		requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonHoldExpired)
	})

	t.Run("a booking that is already verified", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		b := pending()
		b.Status = domain.StatusRequested
		e.expectVerifyLocks(b)

		_, err := public.Verify(t.Context(), bookingID, "123456")
		requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonInvalidTransition)
	})

	t.Run("the slot filled while it waited", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		b := pending()
		e.expectVerifyLocks(b)
		e.storedCode(0)
		e.Repo.EXPECT().HeldIntervals(mock.Anything, garageID, is(b.StartsAt), is(b.EndsAt), is(now), bookingID).Return(held(2), nil)
		e.Repo.EXPECT().BlockedOverlapping(mock.Anything, garageID, mock.Anything, mock.Anything).Return(nil, nil)
		e.Repo.EXPECT().HeldIntervals(mock.Anything, garageID, mock.Anything, mock.Anything, mock.Anything, bookingID).Return(nil, nil)

		_, err := public.Verify(t.Context(), bookingID, "123456")
		requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonSlotFull)
	})

	t.Run("the limits count the others, not the booking itself", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		b := pending()
		e.expectVerifyLocks(b)
		e.storedCode(0)
		e.expectVerifyChecks(b, 2, 0)

		_, err := public.Verify(t.Context(), bookingID, "123456")
		requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonLimitGarage)

		public, _, e = newPublic(t)
		e.expectVerifyLocks(b)
		e.storedCode(0)
		e.expectVerifyChecks(b, 1, 5)

		_, err = public.Verify(t.Context(), bookingID, "123456")
		requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonLimitPlatform)
	})

	t.Run("a customer that cannot be resolved", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		b := pending()
		e.expectVerifyLocks(b)
		e.storedCode(0)
		e.expectVerifyChecks(b, 0, 0)
		e.Resolver.EXPECT().Resolve(mock.Anything, mock.Anything).Return(usecase.Resolved{}, errBoom)

		_, err := public.Verify(t.Context(), bookingID, "123456")
		requireApp(t, err, apperror.CodeInternal, "")
	})

	t.Run("an unknown booking", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		e.Repo.EXPECT().FindGarageOfBooking(mock.Anything, bookingID).Return("", domain.ErrBookingNotFound)

		_, err := public.Verify(t.Context(), bookingID, "123456")
		requireApp(t, err, apperror.CodeNotFound, "")
	})
}

func TestTheCodeIsChecked(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		stored func(*publicEnv)
		code   string
		reason string
		code2  apperror.Code
	}{
		"no code was issued": {
			stored: func(e *publicEnv) { e.OTPs.EXPECT().Get(mock.Anything, mock.Anything).Return(nil, nil) },
			code:   "123456", reason: usecase.ReasonOTPExpired, code2: apperror.CodeInvalidArgument,
		},
		"the code expired": {
			stored: func(e *publicEnv) {
				otp := domain.NewOTP(otpSecret, bookingID, "123456", now.Add(-11*time.Minute), domain.OTPResendCooldown)
				e.OTPs.EXPECT().Get(mock.Anything, mock.Anything).Return(otp, nil)
				e.OTPs.EXPECT().Delete(mock.Anything, domain.OTPKey(bookingID)).Return(nil)
			},
			code: "123456", reason: usecase.ReasonOTPExpired, code2: apperror.CodeInvalidArgument,
		},
		"five wrong attempts lock it, the right code too": {
			stored: func(e *publicEnv) { e.storedCode(5) },
			code:   "123456", reason: usecase.ReasonOTPTooManyAttempts, code2: apperror.CodeResourceExhausted,
		},
		"a wrong code is counted": {
			stored: func(e *publicEnv) {
				e.storedCode(1)
				e.OTPs.EXPECT().IncrementAttempts(mock.Anything, domain.OTPKey(bookingID)).Return(2, nil)
			},
			code: "000000", reason: usecase.ReasonOTPInvalid, code2: apperror.CodeInvalidArgument,
		},
		"the fifth wrong code says so": {
			stored: func(e *publicEnv) {
				e.storedCode(4)
				e.OTPs.EXPECT().IncrementAttempts(mock.Anything, domain.OTPKey(bookingID)).Return(5, nil)
			},
			code: "000000", reason: usecase.ReasonOTPTooManyAttempts, code2: apperror.CodeResourceExhausted,
		},
	}

	for name, tc := range cases {
		public, _, e := newPublic(t)
		b := pending()
		e.expectVerifyLocks(b)
		tc.stored(e)

		_, err := public.Verify(t.Context(), bookingID, tc.code)
		requireApp(t, err, tc.code2, tc.reason)

		_ = name
	}

	// A store that fails is a failure.
	public, _, e := newPublic(t)
	e.expectVerifyLocks(pending())
	e.OTPs.EXPECT().Get(mock.Anything, mock.Anything).Return(nil, errBoom)

	_, err := public.Verify(t.Context(), bookingID, "123456")
	requireApp(t, err, apperror.CodeInternal, "")

	public, _, e = newPublic(t)
	e.expectVerifyLocks(pending())
	e.storedCode(0)
	e.OTPs.EXPECT().IncrementAttempts(mock.Anything, mock.Anything).Return(0, errBoom)

	_, err = public.Verify(t.Context(), bookingID, "000000")
	requireApp(t, err, apperror.CodeInternal, "")
}

//nolint:funlen // one table of cases, read top to bottom
func TestPublicResendCode(t *testing.T) {
	t.Parallel()

	t.Run("a new code after the wait", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		e.bookingGarage()
		e.pageOpen(openSettings())
		e.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(pending(), nil)

		old := domain.NewOTP(otpSecret, bookingID, "111111", now.Add(-31*time.Second), domain.OTPResendCooldown)
		e.OTPs.EXPECT().Get(mock.Anything, domain.OTPKey(bookingID)).Return(old, nil)
		e.OTPs.EXPECT().Put(mock.Anything, domain.OTPKey(bookingID), mock.Anything).Return(nil)
		e.Mailer.EXPECT().SendCode(mock.Anything, mock.Anything).Return(nil)

		got, err := public.ResendCode(t.Context(), bookingID)
		require.NoError(t, err)
		assert.True(t, got.ResendAt.Equal(now.Add(30*time.Second)))
	})

	t.Run("a send that fails is the answer, and the code the visitor holds is kept", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		e.bookingGarage()
		e.pageOpen(openSettings())
		e.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(pending(), nil)
		e.OTPs.EXPECT().Get(mock.Anything, domain.OTPKey(bookingID)).Return(nil, nil)
		e.Mailer.EXPECT().SendCode(mock.Anything, mock.Anything).Return(errBoom) // and no Put is expected

		_, err := public.ResendCode(t.Context(), bookingID)
		requireApp(t, err, apperror.CodeUnavailable, usecase.ReasonEmailSendFailed)

		appErr, _ := apperror.As(err)
		assert.NotContains(t, appErr.Message, "boom", "the cause stays in the log")
	})

	t.Run("an address that cannot receive e-mail is told", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		e.bookingGarage()
		e.pageOpen(openSettings())
		e.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(pending(), nil)
		e.OTPs.EXPECT().Get(mock.Anything, domain.OTPKey(bookingID)).Return(nil, nil)
		e.Mailer.ExpectedCalls = nil
		e.Mailer.EXPECT().Deliverable(mock.Anything, mock.Anything).Return(false, nil)

		_, err := public.ResendCode(t.Context(), bookingID)
		requireField(t, err, "contact.email")
	})

	t.Run("too soon says when to come back", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		e.bookingGarage()
		e.pageOpen(openSettings())
		e.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(pending(), nil)
		e.OTPs.EXPECT().Get(mock.Anything, domain.OTPKey(bookingID)).Return(domain.NewOTP(otpSecret, bookingID, "111111", now.Add(-10*time.Second), domain.OTPResendCooldown), nil)

		_, err := public.ResendCode(t.Context(), bookingID)
		requireApp(t, err, apperror.CodeResourceExhausted, usecase.ReasonOTPResendTooSoon)
		assert.Equal(t, "resendAvailableAt", asApp(t, err).Details[0].Field)
		assert.Equal(t, now.Add(20*time.Second).UTC().Format(time.RFC3339), asApp(t, err).Details[0].Issue)
	})

	t.Run("an expired code can be replaced at once", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		e.bookingGarage()
		e.pageOpen(openSettings())
		e.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(pending(), nil)
		e.OTPs.EXPECT().Get(mock.Anything, mock.Anything).Return(nil, nil)
		e.OTPs.EXPECT().Put(mock.Anything, mock.Anything, mock.Anything).Return(nil)
		e.Mailer.EXPECT().SendCode(mock.Anything, mock.Anything).Return(nil)

		_, err := public.ResendCode(t.Context(), bookingID)
		require.NoError(t, err)
	})

	t.Run("not after the hold, and not for a verified booking", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		e.bookingGarage()
		e.pageOpen(openSettings())

		expired := pending()
		gone := now.Add(-time.Minute)
		expired.HoldExpiresAt = &gone
		e.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(expired, nil)

		_, err := public.ResendCode(t.Context(), bookingID)
		requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonHoldExpired)

		public, _, e = newPublic(t)
		e.bookingGarage()
		e.pageOpen(openSettings())

		verified := pending()
		verified.Status = domain.StatusRequested
		e.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(verified, nil)

		_, err = public.ResendCode(t.Context(), bookingID)
		requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonInvalidTransition)
	})

	t.Run("an unknown booking, a failing store", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		e.Repo.EXPECT().FindGarageOfBooking(mock.Anything, bookingID).Return("", domain.ErrBookingNotFound)

		_, err := public.ResendCode(t.Context(), bookingID)
		requireApp(t, err, apperror.CodeNotFound, "")

		public, _, e = newPublic(t)
		e.bookingGarage()
		e.pageOpen(openSettings())
		e.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(pending(), nil)
		e.OTPs.EXPECT().Get(mock.Anything, mock.Anything).Return(nil, errBoom)

		_, err = public.ResendCode(t.Context(), bookingID)
		requireApp(t, err, apperror.CodeInternal, "")
	})
}

func TestManagePage(t *testing.T) {
	t.Parallel()

	token, err := domain.ManageToken(manageKey, bookingID)
	require.NoError(t, err)

	verified := func(status domain.Status, starts time.Time) *domain.Booking {
		b := pending()
		b.Status, b.HoldExpiresAt = status, nil
		b.StartsAt, b.EndsAt = starts, starts.Add(time.Hour)

		return b
	}

	t.Run("shows the booking, open while it can still change", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		e.bookingGarage()
		e.pageOpen(openSettings())
		e.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(verified(domain.StatusConfirmed, at(1, 10, 0)), nil)
		e.expectView(1)

		got, err := public.Get(t.Context(), token)
		require.NoError(t, err)
		assert.Equal(t, domain.StatusConfirmed, got.Status)
		assert.Equal(t, "QA Visitor Hoa", got.ContactName)
		assert.Equal(t, 1, got.PhotoCount)
		assert.False(t, got.ReadOnly)
		assert.True(t, got.CanAddPhoto)
		assert.Equal(t, zoneName, got.Timezone)
		assert.Equal(t, "0901234567", got.Garage.Phone)
		assert.Equal(t, slug, got.Garage.Slug)
	})

	t.Run("read-only once it started or ended", func(t *testing.T) {
		t.Parallel()

		for name, b := range map[string]*domain.Booking{
			"started":   verified(domain.StatusConfirmed, now.Add(-time.Hour)),
			"rejected":  verified(domain.StatusRejected, at(1, 10, 0)),
			"cancelled": verified(domain.StatusCancelled, at(1, 10, 0)),
		} {
			public, _, e := newPublic(t)
			e.bookingGarage()
			e.pageOpen(openSettings())
			e.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(b, nil)
			e.expectView(0)

			got, err := public.Get(t.Context(), token)
			require.NoError(t, err, name)
			assert.True(t, got.ReadOnly, name)
			assert.False(t, got.CanAddPhoto, name)
		}
	})

	t.Run("three photos are the limit", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		e.bookingGarage()
		e.pageOpen(openSettings())
		e.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(verified(domain.StatusRequested, at(1, 10, 0)), nil)
		e.expectView(3)

		got, err := public.Get(t.Context(), token)
		require.NoError(t, err)
		assert.False(t, got.CanAddPhoto)
	})

	t.Run("a forged token, a garage without booking and an unverified booking are one answer", func(t *testing.T) {
		t.Parallel()

		public, _, _ := newPublic(t)

		_, err := public.Get(t.Context(), "forged")
		requireApp(t, err, apperror.CodeNotFound, usecase.ReasonPageNotFound)

		public, _, e := newPublic(t)
		e.Repo.EXPECT().FindGarageOfBooking(mock.Anything, bookingID).Return("", domain.ErrBookingNotFound)

		_, err = public.Get(t.Context(), token)
		requireApp(t, err, apperror.CodeNotFound, usecase.ReasonPageNotFound)

		public, _, e = newPublic(t)
		e.bookingGarage()

		page := card()
		page.Bookable = false
		e.Pages.EXPECT().Page(mock.Anything, garageID).Return(page, nil)
		e.Repo.EXPECT().GetSettings(mock.Anything, garageID).Return(openSettings(), nil)

		_, err = public.Get(t.Context(), token)
		requireApp(t, err, apperror.CodeNotFound, usecase.ReasonPageNotFound)

		public, _, e = newPublic(t)
		e.bookingGarage()
		e.pageOpen(openSettings())
		e.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(pending(), nil)

		_, err = public.Get(t.Context(), token)
		requireApp(t, err, apperror.CodeNotFound, usecase.ReasonPageNotFound)

		public, _, e = newPublic(t)
		e.bookingGarage()
		e.pageOpen(openSettings())
		e.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(nil, domain.ErrBookingNotFound)

		_, err = public.Get(t.Context(), token)
		requireApp(t, err, apperror.CodeNotFound, usecase.ReasonPageNotFound)

		public, _, e = newPublic(t)
		e.Repo.EXPECT().FindGarageOfBooking(mock.Anything, bookingID).Return("", errBoom)

		_, err = public.Get(t.Context(), token)
		requireApp(t, err, apperror.CodeInternal, "")
	})
}

func TestAddPhoto(t *testing.T) {
	t.Parallel()

	token, err := domain.ManageToken(manageKey, bookingID)
	require.NoError(t, err)

	verified := func(status domain.Status) *domain.Booking {
		b := pending()
		b.Status, b.HoldExpiresAt = status, nil

		return b
	}

	arrange := func(t *testing.T, status domain.Status) (*usecase.PublicUseCase, *publicEnv) {
		t.Helper()

		public, _, e := newPublic(t)
		e.bookingGarage()
		e.pageOpen(openSettings())
		e.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(verified(status), nil)

		return public, e
	}

	jpeg := []byte("jpeg-bytes")

	t.Run("adds the first photo of a requested booking", func(t *testing.T) {
		t.Parallel()

		public, e := arrange(t, domain.StatusRequested)
		e.Photos.EXPECT().Count(mock.Anything, garageID, bookingID).Return(0, nil)
		e.Photos.EXPECT().Add(mock.Anything, garageID, bookingID, jpeg, "image/jpeg").Return(nil)

		require.NoError(t, public.AddPhoto(t.Context(), token, jpeg, "image/jpeg"))
	})

	t.Run("the object is stored last, after the audit entry", func(t *testing.T) {
		t.Parallel()

		public, e := arrange(t, domain.StatusRequested)
		e.Photos.EXPECT().Count(mock.Anything, garageID, bookingID).Return(0, nil)
		e.Audit.ExpectedCalls = nil
		e.Audit.EXPECT().Record(mock.Anything, mock.Anything).Return(errBoom) // no Add is expected: a failed audit must not upload

		requireApp(t, public.AddPhoto(t.Context(), token, jpeg, "image/jpeg"), apperror.CodeInternal, "")
	})

	t.Run("the fourth is refused", func(t *testing.T) {
		t.Parallel()

		public, e := arrange(t, domain.StatusConfirmed)
		e.Photos.EXPECT().Count(mock.Anything, garageID, bookingID).Return(3, nil)

		requireApp(t, public.AddPhoto(t.Context(), token, jpeg, "image/jpeg"), apperror.CodeFailedPrecondition, usecase.ReasonPhotoLimit)
	})

	t.Run("not on an unverified, finished or started booking", func(t *testing.T) {
		t.Parallel()

		public, _ := arrange(t, domain.StatusRejected)
		requireApp(t, public.AddPhoto(t.Context(), token, jpeg, "image/jpeg"), apperror.CodeFailedPrecondition, usecase.ReasonPhotoNotAllowed)

		public, _, e := newPublic(t)
		e.bookingGarage()
		e.pageOpen(openSettings())
		e.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(pending(), nil)

		requireApp(t, public.AddPhoto(t.Context(), token, jpeg, "image/jpeg"), apperror.CodeNotFound, usecase.ReasonPageNotFound)
	})

	t.Run("a file that is empty, too big or refused by the registry", func(t *testing.T) {
		t.Parallel()

		public, _, _ := newPublic(t)
		requireField(t, public.AddPhoto(t.Context(), token, nil, "image/jpeg"), "file")
		requireField(t, public.AddPhoto(t.Context(), token, make([]byte, domain.MaxPhotoBytes+1), "image/jpeg"), "file")

		public, e := arrange(t, domain.StatusRequested)
		e.Photos.EXPECT().Count(mock.Anything, garageID, bookingID).Return(0, nil)
		e.Photos.EXPECT().Add(mock.Anything, garageID, bookingID, jpeg, "application/pdf").Return(domain.ErrPhotoRejected)

		requireField(t, public.AddPhoto(t.Context(), token, jpeg, "application/pdf"), "file")
	})

	t.Run("a forged token", func(t *testing.T) {
		t.Parallel()

		public, _, _ := newPublic(t)
		requireApp(t, public.AddPhoto(t.Context(), "forged", jpeg, "image/jpeg"), apperror.CodeNotFound, usecase.ReasonPageNotFound)
	})
}

//nolint:funlen // one table of cases, read top to bottom
func TestOwnerPages(t *testing.T) {
	t.Parallel()

	const ownerID, otherGarage = "99999999-9999-9999-9999-999999999999", "88888888-8888-8888-8888-888888888888"

	t.Run("the public page lists the garages that take bookings", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		e.Repo.EXPECT().FindOwnerGarages(mock.Anything, "owner1-qa").Return([]string{garageID, otherGarage}, nil)
		e.Pages.EXPECT().Page(mock.Anything, garageID).Return(card(), nil)
		e.Repo.EXPECT().GetSettings(mock.Anything, garageID).Return(openSettings(), nil)

		closed := card()
		closed.Bookable = false
		e.Pages.EXPECT().Page(mock.Anything, otherGarage).Return(closed, nil)
		e.Repo.EXPECT().GetSettings(mock.Anything, otherGarage).Return(openSettings(), nil)

		got, err := public.PublicOwnerPage(t.Context(), "Owner1-QA")
		require.NoError(t, err)
		require.Len(t, got, 1, "the garage whose plan excludes booking is not listed")
		assert.Equal(t, usecase.OwnerGarage{Name: "Gara Anh Minh", Address: "1 Le Loi", Phone: "0901234567", Slug: slug}, got[0])
	})

	t.Run("an unknown page, or one with nothing to list, is not found", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		e.Repo.EXPECT().FindOwnerGarages(mock.Anything, "nobody").Return(nil, nil)

		_, err := public.PublicOwnerPage(t.Context(), "nobody")
		requireApp(t, err, apperror.CodeNotFound, usecase.ReasonPageNotFound)

		public, _, e = newPublic(t)
		e.Repo.EXPECT().FindOwnerGarages(mock.Anything, "owner1-qa").Return([]string{garageID}, nil)

		closed := card()
		closed.Bookable = false
		e.Pages.EXPECT().Page(mock.Anything, garageID).Return(closed, nil)
		e.Repo.EXPECT().GetSettings(mock.Anything, garageID).Return(openSettings(), nil)

		_, err = public.PublicOwnerPage(t.Context(), "owner1-qa")
		requireApp(t, err, apperror.CodeNotFound, usecase.ReasonPageNotFound)

		public, _, _ = newPublic(t)
		_, err = public.PublicOwnerPage(t.Context(), "No Way")
		requireApp(t, err, apperror.CodeNotFound, usecase.ReasonPageNotFound)

		public, _, e = newPublic(t)
		e.Repo.EXPECT().FindOwnerGarages(mock.Anything, "owner1-qa").Return(nil, errBoom)

		_, err = public.PublicOwnerPage(t.Context(), "owner1-qa")
		requireApp(t, err, apperror.CodeInternal, "")

		public, _, e = newPublic(t)
		e.Repo.EXPECT().FindOwnerGarages(mock.Anything, "owner1-qa").Return([]string{garageID}, nil)
		e.Pages.EXPECT().Page(mock.Anything, garageID).Return(usecase.PageGarage{}, errBoom)

		_, err = public.PublicOwnerPage(t.Context(), "owner1-qa")
		requireApp(t, err, apperror.CodeInternal, "")
	})

	t.Run("the owner reads and sets the slug", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		e.Owners.EXPECT().OwnerGarageIDs(mock.Anything, ownerID).Return([]string{garageID}, nil)
		e.Repo.EXPECT().GetOwnerPage(mock.Anything, ownerID).Return("owner1-qa", nil)
		e.pageOpen(openSettings())

		got, err := public.GetOwnerPage(t.Context(), ownerID)
		require.NoError(t, err)
		assert.Equal(t, "owner1-qa", got.Slug)
		require.Len(t, got.Garages, 1)

		public, _, e = newPublic(t)
		e.Owners.EXPECT().OwnerGarageIDs(mock.Anything, ownerID).Return([]string{garageID}, nil)
		e.Repo.EXPECT().GetOwnerPage(mock.Anything, ownerID).Return("old-slug", nil)
		e.Repo.EXPECT().SaveOwnerPage(mock.Anything, ownerID, "owner1-qa").Return(nil)
		e.pageOpen(openSettings())

		var entry audit.Entry

		e.Audit.ExpectedCalls = nil
		e.Audit.EXPECT().Record(mock.Anything, mock.Anything).Run(func(_ context.Context, en audit.Entry) { entry = en }).Return(nil)

		got, err = public.UpdateOwnerPage(t.Context(), ownerID, " Owner1-QA ")
		require.NoError(t, err)
		assert.Equal(t, "owner1-qa", got.Slug)
		assert.Equal(t, audit.Entry{
			Actor: ownerID, Action: usecase.ActionOwnerPageUpdated, EntityType: "booking_owner_page", EntityID: ownerID,
			Before: entry.Before, After: entry.After,
		}, entry, "the entry has no garage: the page is the owner's")

		before, err := json.Marshal(entry.Before)
		require.NoError(t, err)
		assert.JSONEq(t, `{"slug":"old-slug"}`, string(before))

		after, err := json.Marshal(entry.After)
		require.NoError(t, err)
		assert.JSONEq(t, `{"slug":"owner1-qa"}`, string(after))

		public, _, e = newPublic(t)
		e.Owners.EXPECT().OwnerGarageIDs(mock.Anything, ownerID).Return([]string{garageID}, nil)
		e.Repo.EXPECT().GetOwnerPage(mock.Anything, ownerID).Return("owner1-qa", nil)
		e.Repo.EXPECT().SaveOwnerPage(mock.Anything, ownerID, "owner1-qa").Return(nil)
		e.pageOpen(openSettings())
		e.Audit.ExpectedCalls = nil // and no Record is expected: nothing changed

		got, err = public.UpdateOwnerPage(t.Context(), ownerID, "owner1-qa")
		require.NoError(t, err)
		assert.Equal(t, "owner1-qa", got.Slug)

		public, _, e = newPublic(t)
		e.Owners.EXPECT().OwnerGarageIDs(mock.Anything, ownerID).Return([]string{garageID}, nil)
		e.Repo.EXPECT().GetOwnerPage(mock.Anything, ownerID).Return("owner1-qa", nil)
		e.Repo.EXPECT().SaveOwnerPage(mock.Anything, ownerID, "").Return(nil)

		got, err = public.UpdateOwnerPage(t.Context(), ownerID, "")
		require.NoError(t, err)
		assert.Empty(t, got.Slug, "an empty slug removes the page")
		assert.Empty(t, got.Garages)
	})

	t.Run("only an owner, a valid and a free slug", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		e.Owners.EXPECT().OwnerGarageIDs(mock.Anything, ownerID).Return(nil, nil)

		_, err := public.GetOwnerPage(t.Context(), ownerID)
		requireApp(t, err, apperror.CodePermissionDenied, usecase.ReasonOwnerOnly)

		public, _, e = newPublic(t)
		e.Owners.EXPECT().OwnerGarageIDs(mock.Anything, ownerID).Return(nil, nil)

		_, err = public.UpdateOwnerPage(t.Context(), ownerID, "owner1-qa")
		requireApp(t, err, apperror.CodePermissionDenied, usecase.ReasonOwnerOnly)

		public, _, e = newPublic(t)
		e.Owners.EXPECT().OwnerGarageIDs(mock.Anything, ownerID).Return([]string{garageID}, nil)

		_, err = public.UpdateOwnerPage(t.Context(), ownerID, "x")
		requireField(t, err, "slug")

		public, _, e = newPublic(t)
		e.Owners.EXPECT().OwnerGarageIDs(mock.Anything, ownerID).Return([]string{garageID}, nil)
		e.Repo.EXPECT().GetOwnerPage(mock.Anything, ownerID).Return("", nil)
		e.Repo.EXPECT().SaveOwnerPage(mock.Anything, ownerID, "taken-slug").Return(domain.ErrOwnerSlugTaken)

		_, err = public.UpdateOwnerPage(t.Context(), ownerID, "taken-slug")
		requireApp(t, err, apperror.CodeAlreadyExists, "")
		assert.Equal(t, "slug", asApp(t, err).Details[0].Field)
		assert.Equal(t, apperror.IssueTaken, asApp(t, err).Details[0].Issue)

		public, _, e = newPublic(t)
		e.Owners.EXPECT().OwnerGarageIDs(mock.Anything, ownerID).Return(nil, errBoom)

		_, err = public.GetOwnerPage(t.Context(), ownerID)
		requireApp(t, err, apperror.CodeInternal, "")

		public, _, e = newPublic(t)
		e.Owners.EXPECT().OwnerGarageIDs(mock.Anything, ownerID).Return([]string{garageID}, nil)
		e.Repo.EXPECT().GetOwnerPage(mock.Anything, ownerID).Return("", errBoom)

		_, err = public.GetOwnerPage(t.Context(), ownerID)
		requireApp(t, err, apperror.CodeInternal, "")
	})
}

func TestPurgeUnverified(t *testing.T) {
	t.Parallel()

	public, _, e := newPublic(t)
	e.Repo.EXPECT().TryLockJob(mock.Anything, "purge-unverified").Return(true, nil)
	e.Repo.EXPECT().DeleteExpiredUnverified(mock.Anything, is(now.Add(-time.Hour))).Return(3, nil)

	n, err := public.PurgeUnverified(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 3, n, "bookings whose hold ended more than an hour ago")

	public, _, e = newPublic(t)
	e.Repo.EXPECT().TryLockJob(mock.Anything, "purge-unverified").Return(false, nil)

	n, err = public.PurgeUnverified(t.Context())
	require.NoError(t, err)
	assert.Zero(t, n, "another instance holds the lock")

	public, _, e = newPublic(t)
	e.Repo.EXPECT().TryLockJob(mock.Anything, mock.Anything).Return(false, errBoom)

	_, err = public.PurgeUnverified(t.Context())
	requireApp(t, err, apperror.CodeInternal, "")

	public, _, e = newPublic(t)
	e.Repo.EXPECT().TryLockJob(mock.Anything, mock.Anything).Return(true, nil)
	e.Repo.EXPECT().DeleteExpiredUnverified(mock.Anything, mock.Anything).Return(0, errBoom)

	_, err = public.PurgeUnverified(t.Context())
	requireApp(t, err, apperror.CodeInternal, "")
}

func TestSchedulePurgeRunsUntilCancelled(t *testing.T) {
	t.Parallel()

	public, _, e := newPublic(t)
	e.Repo.EXPECT().TryLockJob(mock.Anything, mock.Anything).Return(true, nil)

	ctx, cancel := context.WithCancel(t.Context())

	e.Repo.EXPECT().DeleteExpiredUnverified(mock.Anything, mock.Anything).Run(func(context.Context, time.Time) { cancel() }).Return(0, nil)

	done := make(chan struct{})

	go func() {
		public.SchedulePurge(ctx, time.Hour)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the job did not stop when its context was cancelled")
	}
}

func TestPublicVerifyFailuresAlongTheWay(t *testing.T) {
	t.Parallel()

	// run arranges a verification that reaches the step, then fails there.
	cases := map[string]func(e *publicEnv, b *domain.Booking){
		"the booking cannot be read": func(e *publicEnv, _ *domain.Booking) {
			e.bookingGarage()
			e.pageOpen(openSettings())
			e.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(nil, errBoom)
		},
		"the contact cannot be locked": func(e *publicEnv, b *domain.Booking) {
			e.bookingGarage()
			e.pageOpen(openSettings())
			e.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(b, nil)
			e.Repo.EXPECT().LockContact(mock.Anything, b.ContactHash).Return(errBoom)
		},
		"the booking cannot be read under the lock": func(e *publicEnv, b *domain.Booking) {
			e.bookingGarage()
			e.pageOpen(openSettings())
			e.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(b, nil)
			e.Repo.EXPECT().LockContact(mock.Anything, b.ContactHash).Return(nil)
			e.Repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).Return(nil)
			e.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(nil, errBoom)
		},
		"the places cannot be counted": func(e *publicEnv, b *domain.Booking) {
			e.expectVerifyLocks(b)
			e.storedCode(0)
			e.Repo.EXPECT().HeldIntervals(mock.Anything, garageID, mock.Anything, mock.Anything, mock.Anything, bookingID).Return(nil, errBoom)
		},
		"the booking cannot be saved": func(e *publicEnv, b *domain.Booking) {
			e.expectVerifyLocks(b)
			e.storedCode(0)
			e.expectVerifyChecks(b, 0, 0)
			e.Resolver.EXPECT().Resolve(mock.Anything, mock.Anything).Return(an2(), nil)
			e.Repo.EXPECT().SaveBooking(mock.Anything, mock.Anything).Return(errBoom)
		},
		"the event cannot be written": func(e *publicEnv, b *domain.Booking) {
			e.expectVerifyLocks(b)
			e.storedCode(0)
			e.expectVerifyChecks(b, 0, 0)
			e.Resolver.EXPECT().Resolve(mock.Anything, mock.Anything).Return(an2(), nil)
			e.Repo.EXPECT().SaveBooking(mock.Anything, mock.Anything).Return(nil)
			e.Events.EXPECT().Publish(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Unset()
			e.Events.EXPECT().Publish(mock.Anything, usecase.EventRequested, garageID, "", mock.Anything).Return(errBoom)
		},
		"the view cannot be read": func(e *publicEnv, b *domain.Booking) {
			e.expectVerifyLocks(b)
			e.storedCode(0)
			e.expectVerifyChecks(b, 0, 0)
			e.Resolver.EXPECT().Resolve(mock.Anything, mock.Anything).Return(an2(), nil)
			e.Repo.EXPECT().SaveBooking(mock.Anything, mock.Anything).Return(nil)
			e.Events.EXPECT().Publish(mock.Anything, usecase.EventRequested, garageID, "", mock.Anything).Return(nil)
			e.OTPs.EXPECT().Delete(mock.Anything, mock.Anything).Return(errBoom) // logged, not fatal
			e.Pages.EXPECT().Page(mock.Anything, garageID).Return(card(), nil).Maybe()
			e.Jobs.EXPECT().Named(mock.Anything, garageID, mock.Anything).Return(nil, errBoom)
		},
	}

	for name, arrange := range cases {
		public, _, e := newPublic(t)
		arrange(e, pending())

		_, err := public.Verify(t.Context(), bookingID, "123456")
		requireApp(t, err, apperror.CodeInternal, "")

		_ = name
	}
}
