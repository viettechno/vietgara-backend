package handler_test

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	bookingv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/booking/v1"
	commonv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/common/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
	"github.com/viettechno/vietgara-backend/internal/booking/handler"
	"github.com/viettechno/vietgara-backend/internal/booking/usecase"
	"github.com/viettechno/vietgara-backend/internal/mocks"
	"github.com/viettechno/vietgara-backend/internal/platform/feature"
	"github.com/viettechno/vietgara-backend/pkg/baytype"
)

const slug = "qa-gara"

var manageKey = []byte("0123456789abcdef0123456789abcdef")

type publicEnv struct {
	*env

	tx       *mocks.MockBookingTransactor
	pages    *mocks.MockBookingPages
	resolver *mocks.MockBookingCustomerResolver
	otps     *mocks.MockBookingOTPStore
	mailer   *mocks.MockBookingCodeMailer
	captcha  *mocks.MockBookingCaptcha
	bursts   *mocks.MockBookingBursts
	owners   *mocks.MockBookingOwners
	public   *handler.PublicServer
	owner    *handler.OwnerServer
}

func newPublicEnv(t *testing.T) *publicEnv {
	t.Helper()

	e := &publicEnv{
		env: newEnv(t), tx: mocks.NewMockBookingTransactor(t), pages: mocks.NewMockBookingPages(t),
		resolver: mocks.NewMockBookingCustomerResolver(t), otps: mocks.NewMockBookingOTPStore(t), mailer: mocks.NewMockBookingCodeMailer(t),
		captcha: mocks.NewMockBookingCaptcha(t), bursts: mocks.NewMockBookingBursts(t), owners: mocks.NewMockBookingOwners(t),
	}

	e.tx.EXPECT().InGarage(mock.Anything, mock.Anything, mock.Anything).
		RunAndReturn(func(ctx context.Context, _ string, fn func(context.Context) error) error { return fn(ctx) }).Maybe()
	e.tx.EXPECT().Run(mock.Anything, mock.Anything).
		RunAndReturn(func(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) }).Maybe()
	e.captcha.EXPECT().Enabled().Return(false).Maybe()
	e.bursts.EXPECT().Hit(mock.Anything, mock.Anything, mock.Anything).Return(1, nil).Maybe()
	e.bursts.EXPECT().TryHit(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return("token", true, nil).Maybe()
	e.mailer.EXPECT().Deliverable(mock.Anything, mock.Anything).Return(true, nil).Maybe()

	staff := usecase.New(usecase.Deps{
		Repo: e.repo, Garages: e.garages, Customers: e.custs, Jobs: e.jobs, Audit: e.audit, Events: e.events, Photos: e.photos,
		Owners: e.owners, Technicians: e.staff, Documents: e.docs, Visits: e.visits, ManageKey: manageKey, Now: func() time.Time { return now },
	})

	public := usecase.NewPublic(usecase.PublicDeps{
		UseCase: staff, Tx: e.tx, Pages: e.pages, Resolver: e.resolver, OTPs: e.otps, Mailer: e.mailer, Captcha: e.captcha, Bursts: e.bursts,
		OTPSecret: []byte("otp"), ContactKey: []byte("contact"), IPKey: []byte("ip"),
		NormalizePlate: func(plate string) (string, error) { return strings.ToUpper(strings.TrimSpace(plate)), nil },
	})
	e.public, e.owner = handler.NewPublicServer(public), handler.NewOwnerServer(public)

	return e
}

func openShop() domain.Settings {
	s := shop()
	s.Enabled = true

	return s
}

func card() usecase.PageGarage {
	return usecase.PageGarage{Name: "Gara", Address: "1 Le Loi", Phone: "0901234567", Timezone: zoneName, Bookable: true}
}

func (e *publicEnv) open() {
	e.repo.EXPECT().FindGarageBySlug(mock.Anything, slug).Return(garageID, nil)
	e.pages.EXPECT().Page(mock.Anything, garageID).Return(card(), nil)
	e.repo.EXPECT().GetSettings(mock.Anything, garageID).Return(openShop(), nil)
}

func TestPublicPoliciesAreAnonymousAndGatedByTheUseCase(t *testing.T) {
	t.Parallel()

	policies := handler.PublicPolicies()
	require.Len(t, policies, 9)

	for method, p := range policies {
		assert.True(t, p.Public, method)
		assert.Nil(t, p.Garage, method)
		assert.Equal(t, feature.Core, p.Feature, "%s: the plan feature answers 404, not 402, so the policy names core", method)
	}

	owner := handler.OwnerPolicies()
	require.Len(t, owner, 2)

	for method, p := range owner {
		assert.False(t, p.Public, method)
		assert.Nil(t, p.Garage, "%s is user-level", method)
		assert.Empty(t, p.Feature, method)
	}
}

func TestPublicPageAndSlots(t *testing.T) {
	t.Parallel()

	e := newPublicEnv(t)
	e.open()
	e.jobs.EXPECT().Active(mock.Anything, garageID).Return([]usecase.JobView{{ID: jobID, Name: "Alignment", Category: "Chassis", DurationMinutes: 60, LaborPrice: 150000, BayType: baytype.Lift}}, nil)

	page, err := e.public.GetPublicBookingPage(t.Context(), &bookingv1.GetPublicBookingPageRequest{Slug: slug})
	require.NoError(t, err)
	assert.Equal(t, "Gara", page.GetGarage().GetName())
	assert.Equal(t, zoneName, page.GetGarage().GetTimezone())
	assert.Equal(t, slug, page.GetGarage().GetSlug())
	assert.EqualValues(t, 120, page.GetRules().GetMinLeadMinutes())
	assert.EqualValues(t, 30, page.GetRules().GetMaxAdvanceDays())
	assert.False(t, page.GetShowReferencePrices())
	require.Len(t, page.GetJobs(), 1)
	assert.Nil(t, page.GetJobs()[0].LaborPrice, "no price while the switch is off")
	assert.Equal(t, commonv1.BayType_BAY_TYPE_UNSPECIFIED, page.GetJobs()[0].GetBayType(), "the public page does not show the bay type")

	e = newPublicEnv(t)
	e.open()
	e.repo.EXPECT().BlockedOverlapping(mock.Anything, garageID, mock.Anything, mock.Anything).Return(nil, nil)
	e.repo.EXPECT().HeldIntervals(mock.Anything, garageID, mock.Anything, mock.Anything, mock.Anything, "").Return(nil, nil)

	slots, err := e.public.ListPublicSlots(t.Context(), &bookingv1.ListPublicSlotsRequest{Slug: slug, From: "2026-12-03", To: "2026-12-04"})
	require.NoError(t, err)
	assert.Len(t, slots.GetData(), 8)
	assert.Equal(t, zoneName, slots.GetTimezone())
	assert.NotNil(t, slots.GetData()[0].GetStartsAt())

	e = newPublicEnv(t)
	e.repo.EXPECT().FindGarageBySlug(mock.Anything, "nope-nope").Return("", domain.ErrPageNotFound)

	_, err = e.public.GetPublicBookingPage(t.Context(), &bookingv1.GetPublicBookingPageRequest{Slug: "nope-nope"})
	requireCode(t, err, codes.NotFound)

	_, err = e.public.ListPublicSlots(t.Context(), &bookingv1.ListPublicSlotsRequest{Slug: "nope-nope", From: "x", To: "y"})
	requireCode(t, err, codes.NotFound)
}

func TestPublicCreateVerifyAndManage(t *testing.T) {
	t.Parallel()

	e := newPublicEnv(t)
	e.open()
	e.jobs.EXPECT().CheckActive(mock.Anything, garageID, []string{jobID}).Return(nil)
	e.repo.EXPECT().LockContact(mock.Anything, mock.Anything).Return(nil)
	e.repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).Return(nil)
	e.repo.EXPECT().BlockedOverlapping(mock.Anything, garageID, mock.Anything, mock.Anything).Return(nil, nil)
	e.repo.EXPECT().HeldIntervals(mock.Anything, garageID, mock.Anything, mock.Anything, mock.Anything, "").Return(nil, nil)
	e.repo.EXPECT().CountOpen(mock.Anything, garageID, mock.Anything, "", mock.Anything).Return(0, nil)
	e.repo.EXPECT().CountOpenPlatform(mock.Anything, mock.Anything, "", mock.Anything).Return(0, nil)
	e.repo.EXPECT().CreateBooking(mock.Anything, mock.Anything).Return(nil)
	e.otps.EXPECT().Put(mock.Anything, mock.Anything, mock.Anything).Return(nil)
	e.mailer.EXPECT().SendCode(mock.Anything, mock.Anything).Return(nil)

	created, err := e.public.CreatePublicBooking(signedIn(t), &bookingv1.CreatePublicBookingRequest{
		Slug: slug, Contact: &bookingv1.BookingContact{Name: "Hoa", Email: "hoa@example.test", Phone: "0933000013"},
		VehiclePlate: "29B-130.13", JobIds: []string{jobID}, StartsAt: timestamppb.New(at(1, 10, 0)), Locale: "vi",
	})
	require.NoError(t, err)
	assert.NotEmpty(t, created.GetId())
	assert.True(t, created.GetHoldExpiresAt().AsTime().Equal(now.Add(15*time.Minute)))
	assert.True(t, created.GetCodeExpiresAt().AsTime().Equal(now.Add(10*time.Minute)))
	assert.True(t, created.GetResendAvailableAt().AsTime().Equal(now.Add(30*time.Second)))

	e = newPublicEnv(t)
	_, err = e.public.CreatePublicBooking(t.Context(), &bookingv1.CreatePublicBookingRequest{Slug: slug})
	requireCode(t, err, codes.InvalidArgument)

	// A resend, a failing verify and the manage view.
	e = newPublicEnv(t)
	e.repo.EXPECT().FindGarageOfBooking(mock.Anything, bookingID).Return("", domain.ErrBookingNotFound)

	_, err = e.public.ResendBookingCode(t.Context(), &bookingv1.ResendBookingCodeRequest{BookingId: bookingID})
	requireCode(t, err, codes.NotFound)

	_, err = e.public.VerifyPublicBooking(t.Context(), &bookingv1.VerifyPublicBookingRequest{BookingId: bookingID, Code: "123456"})
	requireCode(t, err, codes.NotFound)

	_, err = e.public.GetPublicBooking(t.Context(), &bookingv1.GetPublicBookingRequest{ManageToken: "forged"})
	requireCode(t, err, codes.NotFound)

	e = newPublicEnv(t)
	token, err := domain.ManageToken(manageKey, bookingID)
	require.NoError(t, err)

	b := stored(domain.StatusConfirmed)
	b.HoldExpiresAt = nil

	e.repo.EXPECT().FindGarageOfBooking(mock.Anything, bookingID).Return(garageID, nil)
	e.pages.EXPECT().Page(mock.Anything, garageID).Return(card(), nil)
	e.repo.EXPECT().GetSettings(mock.Anything, garageID).Return(openShop(), nil)
	e.repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(b, nil)
	e.jobs.EXPECT().Named(mock.Anything, garageID, []string{jobID}).Return([]usecase.JobView{{ID: jobID, Name: "Alignment"}}, nil)
	e.photos.ExpectedCalls = nil
	e.photos.EXPECT().Count(mock.Anything, garageID, bookingID).Return(2, nil)

	view, err := e.public.GetPublicBooking(t.Context(), &bookingv1.GetPublicBookingRequest{ManageToken: token})
	require.NoError(t, err)
	assert.Equal(t, bookingv1.BookingStatus_BOOKING_STATUS_CONFIRMED, view.GetStatus())
	assert.EqualValues(t, 2, view.GetPhotoCount())
	assert.True(t, view.GetCanAddPhoto())
	assert.False(t, view.GetReadOnly())
	assert.Equal(t, "Alignment", view.GetJobs()[0].GetName())
	assert.Equal(t, "0901234567", view.GetGarage().GetPhone())
	assert.Equal(t, slug, view.GetGarage().GetSlug(), "the page reads the free starts of the booking page")
}

func TestPublicOwnerPageAndStaffOwnerPage(t *testing.T) {
	t.Parallel()

	e := newPublicEnv(t)
	e.repo.EXPECT().FindOwnerGarages(mock.Anything, "owner1-qa").Return([]string{garageID}, nil)
	e.pages.EXPECT().Page(mock.Anything, garageID).Return(card(), nil)
	e.repo.EXPECT().GetSettings(mock.Anything, garageID).Return(func() domain.Settings { s := openShop(); s.Slug = slug; return s }(), nil)

	got, err := e.public.GetPublicBookingOwnerPage(t.Context(), &bookingv1.GetPublicBookingOwnerPageRequest{Slug: "owner1-qa"})
	require.NoError(t, err)
	require.Len(t, got.GetGarages(), 1)
	assert.Equal(t, slug, got.GetGarages()[0].GetSlug())
	assert.Equal(t, "Gara", got.GetGarages()[0].GetName())

	e = newPublicEnv(t)
	e.repo.EXPECT().FindOwnerGarages(mock.Anything, "owner1-qa").Return(nil, nil)

	_, err = e.public.GetPublicBookingOwnerPage(t.Context(), &bookingv1.GetPublicBookingOwnerPageRequest{Slug: "owner1-qa"})
	requireCode(t, err, codes.NotFound)

	e = newPublicEnv(t)
	e.owners.EXPECT().OwnerGarageIDs(mock.Anything, actorID).Return([]string{garageID}, nil)
	e.repo.EXPECT().GetOwnerPage(mock.Anything, actorID).Return("", nil)
	e.repo.EXPECT().SaveOwnerPage(mock.Anything, actorID, "owner1-qa").Return(nil)
	e.pages.EXPECT().Page(mock.Anything, garageID).Return(card(), nil)
	e.repo.EXPECT().GetSettings(mock.Anything, garageID).Return(openShop(), nil)

	page, err := e.owner.UpdateBookingOwnerPage(signedIn(t), &bookingv1.UpdateBookingOwnerPageRequest{Slug: "owner1-qa"})
	require.NoError(t, err)
	assert.Equal(t, "owner1-qa", page.GetSlug())
	assert.Len(t, page.GetGarages(), 1)

	e = newPublicEnv(t)
	e.owners.EXPECT().OwnerGarageIDs(mock.Anything, actorID).Return([]string{garageID}, nil)
	e.repo.EXPECT().GetOwnerPage(mock.Anything, actorID).Return("", nil)

	page, err = e.owner.GetBookingOwnerPage(signedIn(t), &bookingv1.GetBookingOwnerPageRequest{})
	require.NoError(t, err)
	assert.Empty(t, page.GetSlug())

	e = newPublicEnv(t)
	e.owners.EXPECT().OwnerGarageIDs(mock.Anything, actorID).Return(nil, nil)

	_, err = e.owner.GetBookingOwnerPage(signedIn(t), &bookingv1.GetBookingOwnerPageRequest{})
	requireCode(t, err, codes.PermissionDenied)

	e = newPublicEnv(t)
	e.owners.EXPECT().OwnerGarageIDs(mock.Anything, actorID).Return([]string{garageID}, nil)
	e.repo.EXPECT().GetOwnerPage(mock.Anything, actorID).Return("", nil)
	e.repo.EXPECT().SaveOwnerPage(mock.Anything, actorID, "taken-slug").Return(domain.ErrOwnerSlugTaken)

	_, err = e.owner.UpdateBookingOwnerPage(signedIn(t), &bookingv1.UpdateBookingOwnerPageRequest{Slug: "taken-slug"})
	requireCode(t, err, codes.AlreadyExists)
}

func TestListBookableJobsRPC(t *testing.T) {
	t.Parallel()

	e := newEnv(t)
	s := shop()
	s.ShowReferencePrices = true
	e.repo.EXPECT().GetSettings(mock.Anything, garageID).Return(s, nil)
	e.jobs.EXPECT().Active(mock.Anything, garageID).Return([]usecase.JobView{{ID: jobID, Name: "Alignment", Category: "Chassis", DurationMinutes: 60, LaborPrice: 150000, BayType: baytype.Lift}}, nil)

	got, err := e.srv.ListBookableJobs(signedIn(t), &bookingv1.ListBookableJobsRequest{GarageId: garageID})
	require.NoError(t, err)
	require.Len(t, got.GetData(), 1)
	assert.EqualValues(t, 150000, got.GetData()[0].GetLaborPrice())
	assert.EqualValues(t, 60, got.GetData()[0].GetDurationMinutes())
	assert.Equal(t, commonv1.BayType_BAY_TYPE_LIFT, got.GetData()[0].GetBayType(), "staff see the bay type a job needs")

	e = newEnv(t)
	e.repo.EXPECT().GetSettings(mock.Anything, garageID).Return(domain.Settings{}, errBoom)

	_, err = e.srv.ListBookableJobs(signedIn(t), &bookingv1.ListBookableJobsRequest{GarageId: garageID})
	requireCode(t, err, codes.Internal)
}

func TestSettingsKeepTheReferencePricesWhenTheFieldIsLeftOut(t *testing.T) {
	t.Parallel()

	e := newEnv(t)
	stored := shop()
	stored.ShowReferencePrices = true
	e.repo.EXPECT().GetSettings(mock.Anything, garageID).Return(stored, nil)
	e.repo.EXPECT().SaveSettings(mock.Anything, mock.MatchedBy(func(s domain.Settings) bool { return s.ShowReferencePrices })).Return(nil)

	in := fullSettings() // no showReferencePrices
	got, err := e.settings.UpdateBookingSettings(signedIn(t), &bookingv1.UpdateBookingSettingsRequest{GarageId: garageID, Settings: in})
	require.NoError(t, err)
	assert.True(t, got.GetShowReferencePrices(), "an older client never switches it off")

	e = newEnv(t)
	e.repo.EXPECT().GetSettings(mock.Anything, garageID).Return(stored, nil)
	e.repo.EXPECT().SaveSettings(mock.Anything, mock.MatchedBy(func(s domain.Settings) bool { return !s.ShowReferencePrices })).Return(nil)

	in = fullSettings()
	in.ShowReferencePrices = new(false)

	got, err = e.settings.UpdateBookingSettings(signedIn(t), &bookingv1.UpdateBookingSettingsRequest{GarageId: garageID, Settings: in})
	require.NoError(t, err)
	assert.False(t, got.GetShowReferencePrices(), "an explicit false switches it off")
}

func TestStaffBookingCarriesTheFlagsAndPhotos(t *testing.T) {
	t.Parallel()

	e := newEnv(t)
	b := stored(domain.StatusRequested)
	b.PhoneConflictCustomerID = new("88888888-8888-8888-8888-888888888888")

	e.custs.ExpectedCalls = nil
	e.custs.EXPECT().InactiveIDs(mock.Anything, garageID, mock.Anything).Return(map[string]bool{*b.CustomerID: true}, nil)
	e.photos.ExpectedCalls = nil
	e.photos.EXPECT().IDs(mock.Anything, garageID, bookingID).Return([]string{"f-1"}, nil)
	e.repo.EXPECT().GetSettings(mock.Anything, garageID).Return(shop(), nil)
	e.repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(b, nil)

	got, err := e.srv.GetBooking(signedIn(t), &bookingv1.GetBookingRequest{GarageId: garageID, BookingId: bookingID})
	require.NoError(t, err)
	assert.Equal(t, "88888888-8888-8888-8888-888888888888", got.GetPhoneConflictCustomerId())
	assert.True(t, got.GetCustomerDeactivated())
	assert.Equal(t, []string{"f-1"}, got.GetPhotoFileIds())
}

// photoRequest builds the multipart upload of a photo.
func photoRequest(t *testing.T, token, contentType string, content []byte, withFile bool) *http.Request {
	t.Helper()

	var body bytes.Buffer

	w := multipart.NewWriter(&body)
	require.NoError(t, w.WriteField("manageToken", token))

	if withFile {
		part, err := w.CreatePart(map[string][]string{
			"Content-Disposition": {`form-data; name="file"; filename="photo"`}, "Content-Type": {contentType},
		})
		require.NoError(t, err)

		_, err = part.Write(content)
		require.NoError(t, err)
	}

	require.NoError(t, w.Close())

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, handler.AddPhotoPath, &body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("X-Real-IP", "203.0.113.7")

	return req
}

func TestAddPhotoRoute(t *testing.T) {
	t.Parallel()

	token, err := domain.ManageToken(manageKey, bookingID)
	require.NoError(t, err)

	serve := func(e *publicEnv, req *http.Request) *httptest.ResponseRecorder {
		mux := runtime.NewServeMux()
		require.NoError(t, e.public.RegisterHTTPRoutes(mux))

		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		return rec
	}

	arrange := func(status domain.Status) *publicEnv {
		e := newPublicEnv(t)
		b := stored(status)
		b.HoldExpiresAt = nil

		e.repo.EXPECT().FindGarageOfBooking(mock.Anything, bookingID).Return(garageID, nil)
		e.pages.EXPECT().Page(mock.Anything, garageID).Return(card(), nil)
		e.repo.EXPECT().GetSettings(mock.Anything, garageID).Return(openShop(), nil)
		e.repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(b, nil)

		return e
	}

	t.Run("adds the photo", func(t *testing.T) {
		t.Parallel()

		e := arrange(domain.StatusConfirmed)
		e.photos.EXPECT().Count(mock.Anything, garageID, bookingID).Return(0, nil)
		e.photos.EXPECT().Add(mock.Anything, garageID, bookingID, []byte("jpeg"), "image/jpeg").Return(nil)

		rec := serve(e, photoRequest(t, token, "image/jpeg", []byte("jpeg"), true))
		assert.Equal(t, http.StatusCreated, rec.Code)
	})

	t.Run("a refusal is the API's error body", func(t *testing.T) {
		t.Parallel()

		e := arrange(domain.StatusConfirmed)
		e.photos.EXPECT().Count(mock.Anything, garageID, bookingID).Return(3, nil)

		rec := serve(e, photoRequest(t, token, "image/jpeg", []byte("jpeg"), true))
		assert.Equal(t, http.StatusConflict, rec.Code)
		assert.Contains(t, rec.Body.String(), "BOOKING_PHOTO_LIMIT")
	})

	t.Run("no file, a forged token and a body that is no multipart", func(t *testing.T) {
		t.Parallel()

		e := newPublicEnv(t)
		rec := serve(e, photoRequest(t, token, "image/jpeg", nil, false))
		assert.Equal(t, http.StatusUnprocessableEntity, rec.Code, "an empty upload is a validation error")

		rec = serve(e, photoRequest(t, "forged", "image/jpeg", []byte("jpeg"), true))
		assert.Equal(t, http.StatusNotFound, rec.Code)
		assert.Contains(t, rec.Body.String(), "BOOKING_PAGE_NOT_FOUND")

		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, handler.AddPhotoPath, bytes.NewBufferString("{}"))
		req.Header.Set("Content-Type", "application/json")

		rec = serve(e, req)
		assert.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	})

	t.Run("a truncated upload", func(t *testing.T) {
		t.Parallel()

		e := newPublicEnv(t)
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, handler.AddPhotoPath, bytes.NewBufferString("--x\r\nContent-Disposition: form-data; name=\"file\"\r\n\r\nabc"))
		req.Header.Set("Content-Type", "multipart/form-data; boundary=x")

		rec := serve(e, req)
		assert.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	})
}
