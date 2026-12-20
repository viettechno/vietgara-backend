package usecase

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/netip"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
	"github.com/viettechno/vietgara-backend/pkg/email"
	"github.com/viettechno/vietgara-backend/pkg/phone"
)

// The request fields several calls refuse.
const (
	fieldContactName = "contact.name"
	fieldStartsAt    = "startsAt"

	messageStartsAtRequired = "startsAt is required"
)

// Actions audited by the public flow.
const (
	ActionPublicCreated = "booking.public_created"
	ActionVerified      = "booking.verified"
	ActionPhotoAdded    = "booking.photo_added"
	// ActionOwnerPageUpdated is the owner's chain page address being set, changed
	// or removed.
	ActionOwnerPageUpdated = "booking.owner_page_updated"
)

// ownerPageAudit is what the audit entry of a chain page keeps of it.
type ownerPageAudit struct {
	Slug string `json:"slug"`
}

// entityOwnerPage is the audited entity of a chain page, whose id is the owner's.
const entityOwnerPage = "booking_owner_page"

// The burst rules (LLD 12.6, D22): the creations of one garage in 10 minutes, and
// of one address in an hour, turn the captcha on for an hour.
const (
	garageBurstLimit  = 20
	garageBurstWindow = 10 * time.Minute
	ipBurstLimit      = 5
	ipBurstWindow     = time.Hour
	captchaOnFor      = time.Hour
)

// PublicDeps are the dependencies of PublicUseCase.
type PublicDeps struct {
	// UseCase is the staff side, whose slot and job rules the public page shares.
	UseCase  *UseCase
	Tx       Transactor
	Pages    Pages
	Resolver CustomerResolver
	OTPs     OTPStore
	Mailer   CodeMailer
	Captcha  Captcha
	Bursts   Bursts
	// OTPSecret keys the verification codes; ContactKey the hash of an e-mail;
	// IPKey the hash of an address in the burst rule.
	OTPSecret  []byte
	ContactKey []byte
	IPKey      []byte
	// NormalizePlate is the Customer module's plate normalizer, so that a plate
	// accepted at creation is accepted again when the vehicle is made at
	// verification. It returns a *domain.FieldError for a plate it refuses.
	NormalizePlate func(plate string) (string, error)
	// ResendCooldown is the wait before a new code can be asked for; 30 seconds
	// when zero (FR-BKG-04).
	ResendCooldown time.Duration
}

// PublicUseCase is the booking page for people without a user (Release 14.1,
// FR-BKG-04, 08, 10, 11). Every call opens its own garage transaction, since no
// session says which garage it is for; unlike the staff side it runs outside
// middleware.Garage.
type PublicUseCase struct {
	uc       *UseCase
	tx       Transactor
	pages    Pages
	resolver CustomerResolver
	otps     OTPStore
	mailer   CodeMailer
	captcha  Captcha
	bursts   Bursts

	otpSecret, contactKey, ipKey []byte
	normalizePlate               func(string) (string, error)
	resendCooldown               time.Duration
}

// NewPublic wires the public use case.
func NewPublic(d PublicDeps) *PublicUseCase {
	cooldown := d.ResendCooldown
	if cooldown <= 0 {
		cooldown = domain.OTPResendCooldown
	}

	return &PublicUseCase{
		uc: d.UseCase, tx: d.Tx, pages: d.Pages, resolver: d.Resolver, otps: d.OTPs, mailer: d.Mailer, captcha: d.Captcha,
		bursts: d.Bursts, otpSecret: d.OTPSecret, contactKey: d.ContactKey, ipKey: d.IPKey, normalizePlate: d.NormalizePlate,
		resendCooldown: cooldown,
	}
}

// bookable returns the garage's card and settings when it takes bookings now:
// switched on, active, licence not locked and a plan with the feature (D1, D36).
// Every other case is the same domain.ErrPageNotFound, so that nothing tells the
// caller which. It runs in the garage's transaction.
func (p *PublicUseCase) bookable(ctx context.Context, garageID string) (PageGarage, domain.Settings, error) {
	page, err := p.pages.Page(ctx, garageID)
	if err != nil {
		return PageGarage{}, domain.Settings{}, err
	}

	settings, err := p.uc.repo.GetSettings(ctx, garageID)
	if err != nil {
		return PageGarage{}, domain.Settings{}, err
	}

	if !page.Bookable || !settings.Enabled || settings.Slug == "" {
		return PageGarage{}, domain.Settings{}, domain.ErrPageNotFound
	}

	page.Slug = settings.Slug

	return page, settings, nil
}

// zone reads the garage's time zone, UTC when its name is unknown.
func zone(name string) *time.Location {
	loc, err := time.LoadLocation(name)
	if err != nil {
		return time.UTC
	}

	return loc
}

// resolveSlug finds the garage of a page address; a malformed one is an unknown one.
func (p *PublicUseCase) resolveSlug(ctx context.Context, slug string) (string, error) {
	slug = strings.ToLower(strings.TrimSpace(slug))
	if !domain.ValidSlug(slug) {
		return "", domain.ErrPageNotFound
	}

	return p.uc.repo.FindGarageBySlug(ctx, slug)
}

// PageResult is the public page of a garage.
type PageResult struct {
	Garage   PageGarage
	Jobs     []BookableJob
	Settings domain.Settings
}

// GetPage returns the garage's card, its active jobs and the rules a customer is
// bound by.
func (p *PublicUseCase) GetPage(ctx context.Context, slug string) (*PageResult, error) {
	garageID, err := p.resolveSlug(ctx, slug)
	if err != nil {
		return nil, toAppError("get booking page", err)
	}

	var out PageResult

	err = p.tx.InGarage(ctx, garageID, func(ctx context.Context) error {
		page, settings, err := p.bookable(ctx, garageID)
		if err != nil {
			return err
		}

		jobs, err := p.uc.bookableJobs(ctx, garageID, settings, false)
		if err != nil {
			return err
		}

		out = PageResult{Garage: page, Jobs: jobs, Settings: settings}

		return nil
	})
	if err != nil {
		return nil, toAppError("get booking page", err)
	}

	return &out, nil
}

// PublicSlotsResult is the free starts of a range, and the zone they are read in.
type PublicSlotsResult struct {
	Starts   []time.Time
	Timezone string
}

// ListSlots returns the free starts in the local days [from, to), at most 14: no
// counts and no names (FR-BKG-08), after the lead time and within the maximum
// advance (D11). With the jobs the customer chose, and while the garage has bays,
// a start is free only when the whole duration of the jobs fits and a bay of the
// type they need is free (Release 14.3); without jobs every start is one slot.
func (p *PublicUseCase) ListSlots(ctx context.Context, slug, from, to string, jobIDs []string) (*PublicSlotsResult, error) {
	garageID, err := p.resolveSlug(ctx, slug)
	if err != nil {
		return nil, toAppError("list public slots", err)
	}

	var out PublicSlotsResult

	err = p.tx.InGarage(ctx, garageID, func(ctx context.Context) error {
		page, settings, err := p.bookable(ctx, garageID)
		if err != nil {
			return err
		}

		loc := zone(page.Timezone)

		first, end, err := parseRange(loc, from, to, MaxSlotRangeDays)
		if err != nil {
			return err
		}

		q, err := p.uc.slotsQueryFor(ctx, settings, loc, first, end, jobIDs, true)
		if err != nil {
			return err
		}

		slots, err := p.uc.slotsWithTaken(ctx, q)
		if err != nil {
			return err
		}

		out.Timezone = loc.String()

		for _, s := range slots {
			if s.Free() {
				out.Starts = append(out.Starts, s.StartsAt.UTC())
			}
		}

		return nil
	})
	if err != nil {
		return nil, toAppError("list public slots", err)
	}

	return &out, nil
}

// PublicCreateRequest is what the visitor typed.
type PublicCreateRequest struct {
	Slug         string
	Contact      Contact
	VehiclePlate string
	JobIDs       []string
	StartsAt     time.Time
	Description  string
	Locale       string
	CaptchaToken string
	// ClientIP is the visitor's address, for the burst rule and the captcha.
	ClientIP string
}

// Challenge says when a verification code can be used and asked for again.
type Challenge struct {
	ExpiresAt time.Time
	ResendAt  time.Time
}

// CreateResult is a pending booking and its code.
type CreateResult struct {
	BookingID     string
	HoldExpiresAt time.Time
	Challenge     Challenge
}

type publicInput struct {
	name, email, phone, plate, description, locale string
	jobIDs                                         []string
}

func (p *PublicUseCase) checkPublicInput(req PublicCreateRequest) (publicInput, error) {
	var in publicInput

	in.name = strings.TrimSpace(req.Contact.Name)

	switch {
	case in.name == "":
		return in, &domain.FieldError{Field: fieldContactName, Issue: apperror.IssueRequired, Message: "contact.name is required"}
	case utf8.RuneCountInString(in.name) > domain.MaxContactNameLength:
		return in, &domain.FieldError{Field: fieldContactName, Issue: apperror.IssueTooLong, Message: "contact.name is at most 100 characters"}
	}

	if strings.TrimSpace(req.Contact.Email) == "" {
		return in, &domain.FieldError{Field: "contact.email", Issue: apperror.IssueRequired, Message: "contact.email is required"}
	}

	normalized, err := email.Normalize(req.Contact.Email)
	if err != nil {
		return in, &domain.FieldError{Field: "contact.email", Issue: apperror.IssueInvalid, Message: "contact.email is not an e-mail address"}
	}

	in.email = normalized

	if v := strings.TrimSpace(req.Contact.Phone); v != "" {
		if in.phone, err = phone.Normalize(v); err != nil {
			return in, &domain.FieldError{Field: "contact.phone", Issue: apperror.IssueInvalid, Message: "contact.phone is not a phone number"}
		}
	}

	if in.plate, err = p.normalizePlate(req.VehiclePlate); err != nil {
		return in, err
	}

	if in.jobIDs, err = canonicalJobIDs(req.JobIDs); err != nil {
		return in, err
	}

	if in.description, err = domain.CheckDescription(req.Description); err != nil {
		return in, err
	}

	if req.StartsAt.IsZero() {
		return in, &domain.FieldError{Field: fieldStartsAt, Issue: apperror.IssueRequired, Message: messageStartsAtRequired}
	}

	in.locale = domain.NormalizeLocale(req.Locale)

	return in, nil
}

// Create holds a slot for the visitor as an unverified booking and e-mails the
// code that verifies the address (LLD 12.4, 12.6). The locks come in one order:
// the contact first, then the garage and the day. The e-mail goes out once the
// booking has committed, so that no lock waits on the mail server and no code
// reaches a visitor whose booking was not kept. If that send fails the booking
// stands without a code: the answer is still a success, and the visitor asks for
// another once the wait is over (ResendCode).
func (p *PublicUseCase) Create(ctx context.Context, req PublicCreateRequest) (*CreateResult, error) {
	in, err := p.checkPublicInput(req)
	if err != nil {
		return nil, toAppError("create public booking", err)
	}

	garageID, err := p.resolveSlug(ctx, req.Slug)
	if err != nil {
		return nil, toAppError("create public booking", err)
	}

	if err := p.guard(ctx, garageID, req.ClientIP, req.CaptchaToken); err != nil {
		return nil, toAppError("create public booking", err)
	}

	var (
		out  CreateResult
		code pendingCode
	)

	err = p.tx.InGarage(ctx, garageID, func(ctx context.Context) error {
		var err error

		out, code, err = p.hold(ctx, garageID, req.StartsAt, in)

		return err
	})
	if err != nil {
		// A commit that failed after the code was prepared: the code never goes out.
		p.releaseCode(ctx, code)

		return nil, toAppError("create public booking", err)
	}

	if err := p.sendCode(context.WithoutCancel(ctx), code); err != nil {
		slog.ErrorContext(ctx, "booking: the verification code of a new booking was not sent, the visitor can ask for another",
			"booking_id", out.BookingID, "garage_id", garageID, "error", err)

		// No code is kept, so nothing makes the visitor wait: they may ask at once.
		out.Challenge.ResendAt = p.uc.now().UTC()
	}

	return &out, nil
}

// hold claims the slot, checks the limits, inserts the unverified booking and
// prepares its code, in the garage's transaction. The code is sent after the
// transaction commits.
func (p *PublicUseCase) hold(ctx context.Context, garageID string, startsAt time.Time, in publicInput) (CreateResult, pendingCode, error) {
	_, settings, err := p.bookable(ctx, garageID)
	if err != nil {
		return CreateResult{}, pendingCode{}, err
	}

	if err := p.checkJobs(ctx, garageID, in.jobIDs); err != nil {
		return CreateResult{}, pendingCode{}, err
	}

	hash := domain.ContactHash(p.contactKey, in.email)

	placed, err := p.lockAndClaim(ctx, settings, hash, startsAt.UTC(), in.jobIDs)
	if err != nil {
		return CreateResult{}, pendingCode{}, err
	}

	// An early refusal: the check at verification is the authoritative one.
	if err := p.checkLimits(ctx, garageID, hash, ""); err != nil {
		return CreateResult{}, pendingCode{}, err
	}

	b := domain.NewPublicBooking(uuid.NewString(), garageID, placed.slot.StartsAt, placed.slot.EndsAt, p.uc.now())
	b.BayID = placed.bayID
	b.ContactName, b.ContactEmail, b.ContactHash = in.name, &in.email, hash
	b.VehiclePlate, b.JobIDs, b.Description, b.Locale = in.plate, in.jobIDs, in.description, in.locale

	if in.phone != "" {
		b.ContactPhone = &in.phone
	}

	if err := p.uc.repo.CreateBooking(ctx, b); err != nil {
		return CreateResult{}, pendingCode{}, err
	}

	if err := p.uc.record(ctx, "", garageID, ActionPublicCreated, entityBooking, b.ID, nil, bookingAudit(b)); err != nil {
		return CreateResult{}, pendingCode{}, err
	}

	code, err := p.prepareCode(ctx, b)
	if err != nil {
		return CreateResult{}, pendingCode{}, err
	}

	return CreateResult{BookingID: b.ID, HoldExpiresAt: *b.HoldExpiresAt, Challenge: code.challenge()}, code, nil
}

// lockAndClaim takes the locks in their order, the contact's and then the garage
// and day's (LLD 12.4), and claims the customer's slot at start for the jobs: the
// first free bay of the type they need is the booking's (Release 14.3).
func (p *PublicUseCase) lockAndClaim(
	ctx context.Context, settings domain.Settings, hash []byte, start time.Time, jobIDs []string,
) (claimed, error) {
	loc, err := p.uc.location(ctx, settings.GarageID)
	if err != nil {
		return claimed{}, err
	}

	if err := p.uc.repo.LockContact(ctx, hash); err != nil {
		return claimed{}, err
	}

	if err := p.uc.repo.LockDay(ctx, settings.GarageID, domain.LocalDay(start, loc)); err != nil {
		return claimed{}, err
	}

	res, err := p.uc.resourcesOf(ctx, settings.GarageID, true)
	if err != nil {
		return claimed{}, err
	}

	need, err := p.uc.needOf(ctx, settings, res, jobIDs)
	if err != nil {
		return claimed{}, err
	}

	return p.uc.claim(ctx, claimInput{settings: settings, loc: loc, res: res, need: need, start: start, customer: true})
}

// checkJobs refuses a job that is not an active job of the garage as a bad
// request: the page only lists active jobs.
func (p *PublicUseCase) checkJobs(ctx context.Context, garageID string, ids []string) error {
	err := p.uc.jobs.CheckActive(ctx, garageID, ids)
	if errors.Is(err, domain.ErrJobNotFound) || errors.Is(err, domain.ErrJobInactive) {
		return &domain.FieldError{Field: "jobIds", Issue: apperror.IssueInvalid, Message: "jobIds are jobs the page offers"}
	}

	return err
}

// checkLimits refuses a contact that already has too many verified open bookings
// (FR-BKG-08, D17): 2 at the garage and 5 across the platform, not counting the
// booking excludeID, which is the candidate being verified (D18). The caller
// holds the contact lock.
func (p *PublicUseCase) checkLimits(ctx context.Context, garageID string, hash []byte, excludeID string) error {
	now := p.uc.now()

	atGarage, err := p.uc.repo.CountOpen(ctx, garageID, hash, excludeID, now)
	if err != nil {
		return err
	}

	if atGarage >= domain.MaxOpenPerGarage {
		return domain.ErrLimitGarage
	}

	everywhere, err := p.uc.repo.CountOpenPlatform(ctx, hash, excludeID, now)
	if err != nil {
		return err
	}

	if everywhere >= domain.MaxOpenPlatform {
		return domain.ErrLimitPlatform
	}

	return nil
}

// guard applies the burst rules and the captcha to a creation (D22): more than 20
// creations of a garage in 10 minutes, or more than 5 from one address in an
// hour, turn the captcha on for an hour, and a creation without a valid token is
// then refused with CAPTCHA_REQUIRED. Without a secret the captcha is off. The
// counters live in Redis and fail open: when they cannot be read the creation
// goes on without the rule, with a log line, since the gateway limits and the
// per-contact limits still apply.
func (p *PublicUseCase) guard(ctx context.Context, garageID, ip, token string) error {
	if !p.captcha.Enabled() {
		return nil
	}

	// Both counters count every creation, so neither is skipped by the other.
	byGarage := p.captchaOn(ctx, "garage:"+garageID, garageBurstLimit, garageBurstWindow)
	byAddress := p.captchaOn(ctx, p.ipKeyOf(ip), ipBurstLimit, ipBurstWindow)

	if !byGarage && !byAddress {
		return nil
	}

	if strings.TrimSpace(token) == "" {
		return domain.ErrCaptchaRequired
	}

	ok, err := p.captcha.Verify(ctx, token, ip)
	if err != nil {
		// Turnstile cannot be reached: the safe answer is to ask again.
		slog.WarnContext(ctx, "booking: verifying the captcha failed", "error", err)

		return domain.ErrCaptchaRequired
	}

	if !ok {
		return domain.ErrCaptchaRequired
	}

	return nil
}

// captchaOn counts one creation under key and says whether the captcha is on for
// it: it was turned on by this creation (more than limit within window) or by an
// earlier one, less than an hour ago. An empty key (an unknown address) has no
// rule.
func (p *PublicUseCase) captchaOn(ctx context.Context, key string, limit int, window time.Duration) bool {
	if key == "" {
		return false
	}

	n, err := p.bursts.Hit(ctx, key, window)
	if err != nil {
		slog.WarnContext(ctx, "booking: counting creations failed, skipping the burst rule", "key_kind", strings.SplitN(key, ":", 2)[0], "error", err)

		return false
	}

	if n > limit {
		if err := p.bursts.Set(ctx, key, captchaOnFor); err != nil {
			slog.WarnContext(ctx, "booking: turning the captcha on failed", "error", err)

			return true // this creation is over the limit all the same
		}
	}

	on, err := p.bursts.Has(ctx, key)
	if err != nil {
		slog.WarnContext(ctx, "booking: reading the captcha flag failed", "error", err)

		return n > limit
	}

	return on
}

// ipKeyOf is the burst key of an address: a keyed hash, so that Redis holds no
// address; an IPv6 address counts by its /64. An unknown address has none.
func (p *PublicUseCase) ipKeyOf(ip string) string {
	ip = strings.TrimSpace(ip)
	if ip == "" {
		return ""
	}

	if addr, err := netip.ParseAddr(ip); err == nil {
		addr = addr.Unmap()
		if addr.Is6() {
			addr = netip.PrefixFrom(addr, 64).Masked().Addr()
		}

		ip = addr.String()
	}

	return "ip:" + hashHex(p.ipKey, ip)
}

// pendingCode is a verification code that passed its checks and waits to be sent
// once the transaction that decided on it has committed.
type pendingCode struct {
	mail CodeMail
	otp  *domain.OTP
	// held are the places the code holds in the caps until its e-mail is accepted;
	// a code that is not sent gives them back.
	held []heldHit
}

// heldHit is one hit a code holds in a counter.
type heldHit struct{ key, token string }

func (c pendingCode) challenge() Challenge {
	return Challenge{ExpiresAt: c.otp.ExpiresAt, ResendAt: c.otp.ResendAt}
}

// prepareCode makes a new code for the booking without sending it. It first
// refuses an address that cannot receive e-mail, so that the visitor is told in
// the answer and not left waiting, and the refusal costs no cap, then spends the
// caps against e-mail bombing (see spendCode), so a refused code sends nothing;
// it runs in the transaction, the send (sendCode) after it.
func (p *PublicUseCase) prepareCode(ctx context.Context, b *domain.Booking) (pendingCode, error) {
	addr := derefString(b.ContactEmail)

	ok, err := p.mailer.Deliverable(ctx, addr)
	if err != nil {
		return pendingCode{}, err
	}

	if !ok {
		return pendingCode{}, &domain.FieldError{Field: "contact.email", Issue: "undeliverable", Message: "contact.email cannot receive e-mail"}
	}

	held, err := p.spendCode(ctx, b)
	if err != nil {
		return pendingCode{}, err
	}

	now := p.uc.now().UTC()
	code := domain.NewOTPCode()

	return pendingCode{
		mail: CodeMail{
			GarageID: b.GarageID, BookingID: b.ID, Name: b.ContactName, Email: addr, Locale: b.Locale,
			Code: code, Minutes: int(domain.OTPTTL.Minutes()),
		},
		otp:  domain.NewOTP(p.otpSecret, b.ID, code, now, p.resendCooldown),
		held: held,
	}, nil
}

// sendCode e-mails a prepared code and then stores it, outside the transaction
// that prepared it: the send reads the garage's settings and logs itself, so it
// opens a short garage transaction of its own, which holds none of the locks of
// the booking. The e-mail goes first: a failed send leaves the previous code, if
// any, as it was, so a resend that fails does not spoil the code the visitor
// holds. Two resends that pass the wait together each send a code and the later
// one is kept; the caps bound that. A send that fails is domain.ErrCodeNotSent.
func (p *PublicUseCase) sendCode(ctx context.Context, c pendingCode) error {
	err := p.tx.InGarage(ctx, c.mail.GarageID, func(ctx context.Context) error { return p.mailer.SendCode(ctx, c.mail) })
	if err != nil {
		// Nothing went out, so nothing counts: the places go back to the caps.
		p.releaseCode(ctx, c)

		return &codeNotSentError{cause: err}
	}

	return p.otps.Put(ctx, domain.OTPKey(c.mail.BookingID), c.otp)
}

// releaseCode gives back the places a code held in the caps. A counter that
// cannot be written leaves the place taken until its window rolls over, which
// errs on the side of the cap.
func (p *PublicUseCase) releaseCode(ctx context.Context, c pendingCode) {
	p.releaseHeld(ctx, c.mail.BookingID, c.held)
}

func (p *PublicUseCase) releaseHeld(ctx context.Context, bookingID string, held []heldHit) {
	for _, h := range held {
		if err := p.bursts.Release(context.WithoutCancel(ctx), h.key, h.token); err != nil {
			slog.WarnContext(ctx, "booking: giving back a place of a code that was not sent failed", "booking_id", bookingID, "error", err)
		}
	}
}

// spendCode lets one more verification e-mail through the two caps: 4 codes per
// booking (the first and 3 resends) and 6 per address in a rolling hour across
// every garage. Past either the answer is domain.ErrCodeLimit; the booking keeps
// its hold. The booking's cap is taken first, then the address's, each in one
// step (TryHit), and a refusal by the second gives the first back, so a refused
// attempt, by either cap, leaves both counts as they were. The places stay held
// while the e-mail goes out and are given back if it does not (releaseCode): only
// a code the mail sender accepted counts. Because a place is taken before the send
// and not after it, no number of requests at once can pass a cap; a send in
// flight can only make the cap refuse early. Like the burst rules, a counter that
// cannot be read lets the e-mail through, with a log line, rather than stop
// bookings while Redis is down.
func (p *PublicUseCase) spendCode(ctx context.Context, b *domain.Booking) ([]heldHit, error) {
	var held []heldHit

	take := func(counter, key string, window time.Duration, limit int) bool {
		token, ok, err := p.bursts.TryHit(ctx, key, window, limit)
		if err != nil {
			slog.WarnContext(ctx, "booking: counting the codes failed, allowing it", "booking_id", b.ID, "counter", counter, "error", err)

			return true
		}

		if ok {
			held = append(held, heldHit{key: key, token: token})
		}

		return ok
	}

	if !take("booking", "codes-booking:"+b.ID, domain.BookingCodesWindow, domain.MaxCodesPerBooking) {
		return nil, domain.ErrCodeLimit
	}

	if len(b.ContactHash) > 0 {
		if !take("address", "codes-contact:"+hex.EncodeToString(b.ContactHash), domain.ContactCodesWindow, domain.MaxCodesPerContact) {
			p.releaseHeld(ctx, b.ID, held)

			return nil, domain.ErrCodeLimit
		}
	}

	return held, nil
}

func derefString(s *string) string {
	if s == nil {
		return ""
	}

	return *s
}

// ResendCode e-mails a new code once the wait after the last one is over; the
// old code stops working.
func (p *PublicUseCase) ResendCode(ctx context.Context, bookingID string) (Challenge, error) {
	garageID, err := p.uc.repo.FindGarageOfBooking(ctx, bookingID)
	if err != nil {
		return Challenge{}, toAppError("resend booking code", err)
	}

	var code pendingCode

	err = p.tx.InGarage(ctx, garageID, func(ctx context.Context) error {
		if _, _, err := p.bookable(ctx, garageID); err != nil {
			return err
		}

		b, err := p.uc.repo.FindBooking(ctx, garageID, bookingID, true)
		if err != nil {
			return err
		}

		if b.Status != domain.StatusPendingVerification {
			return domain.ErrInvalidTransition
		}

		if !b.HoldLive(p.uc.now()) {
			return domain.ErrHoldExpired
		}

		now := p.uc.now().UTC()

		existing, err := p.otps.Get(ctx, domain.OTPKey(b.ID))
		if err != nil {
			return err
		}

		if existing != nil && now.Before(existing.ResendAt) && !existing.Expired(now) {
			return &resendTooSoonError{resendAt: existing.ResendAt}
		}

		code, err = p.prepareCode(ctx, b)

		return err
	})
	if err != nil {
		// A commit that failed after the code was prepared: the code never goes out.
		p.releaseCode(ctx, code)

		return Challenge{}, toAppError("resend booking code", err)
	}

	// Unlike a creation, nothing else was kept: a send that fails is the answer.
	if err := p.sendCode(ctx, code); err != nil {
		return Challenge{}, toAppError("resend booking code", err)
	}

	return code.challenge(), nil
}

// codeNotSentError is a verification e-mail the mail sender did not accept. It
// answers with domain.ErrCodeNotSent and keeps the cause for the log only, and
// the cause stays findable, so that an address that cannot receive e-mail keeps
// its own answer.
type codeNotSentError struct{ cause error }

func (e *codeNotSentError) Error() string   { return domain.ErrCodeNotSent.Error() }
func (e *codeNotSentError) Unwrap() []error { return []error{domain.ErrCodeNotSent, e.cause} }

// resendTooSoonError carries when the next code can be asked for.
type resendTooSoonError struct{ resendAt time.Time }

func (e *resendTooSoonError) Error() string { return domain.ErrOTPResendTooSoon.Error() }
func (e *resendTooSoonError) Unwrap() error { return domain.ErrOTPResendTooSoon }

// checkCode compares the code with the booking's, counting a wrong one. It does
// not consume a right one: the caller deletes it once the booking is verified, so
// that a refusal further on (a full slot, a limit) leaves the code usable.
func (p *PublicUseCase) checkCode(ctx context.Context, bookingID, code string) error {
	key := domain.OTPKey(bookingID)

	otp, err := p.otps.Get(ctx, key)
	if err != nil {
		return err
	}

	switch {
	case otp == nil:
		return domain.ErrOTPExpired
	case otp.Expired(p.uc.now().UTC()):
		_ = p.otps.Delete(ctx, key)

		return domain.ErrOTPExpired
	case otp.Attempts >= domain.OTPMaxAttempts:
		return domain.ErrOTPTooManyTries
	}

	if otp.Matches(p.otpSecret, bookingID, strings.TrimSpace(code)) {
		return nil
	}

	attempts, err := p.otps.IncrementAttempts(ctx, key)
	if err != nil {
		return err
	}

	if attempts >= domain.OTPMaxAttempts {
		return domain.ErrOTPTooManyTries
	}

	return domain.ErrOTPInvalid
}

// VerifyResult is a verified booking: its status, the token that opens it later
// and how it looks to its customer.
type VerifyResult struct {
	Status      domain.Status
	ManageToken string
	Booking     PublicBooking
}

// Verify checks the code and makes the booking real (LLD 12.4, 12.6). It takes the
// same locks as Create in the same order, re-checks the hold and the capacity
// under them, then the per-contact limits, which is the authoritative check, with
// the booking itself left out of the count (D18). It then finds or creates the
// walk-in customer and vehicle (D7, D31 to D35) and either confirms the booking
// (the garage's auto-confirm) or leaves it requested for staff.
func (p *PublicUseCase) Verify(ctx context.Context, bookingID, code string) (*VerifyResult, error) {
	garageID, err := p.uc.repo.FindGarageOfBooking(ctx, bookingID)
	if err != nil {
		return nil, toAppError("verify booking", err)
	}

	var out VerifyResult

	err = p.tx.InGarage(ctx, garageID, func(ctx context.Context) error {
		var err error

		out, err = p.verify(ctx, garageID, bookingID, code)

		return err
	})
	if err != nil {
		return nil, toAppError("verify booking", err)
	}

	return &out, nil
}

func (p *PublicUseCase) verify(ctx context.Context, garageID, bookingID, code string) (VerifyResult, error) {
	_, settings, err := p.bookable(ctx, garageID)
	if err != nil {
		return VerifyResult{}, err
	}

	b, err := p.lockPending(ctx, garageID, bookingID)
	if err != nil {
		return VerifyResult{}, err
	}

	if err := p.checkVerifiable(ctx, settings, b, code); err != nil {
		return VerifyResult{}, err
	}

	resolved, err := p.resolver.Resolve(ctx, ResolveRequest{
		GarageID: garageID, Name: b.ContactName, Email: derefString(b.ContactEmail), Phone: derefString(b.ContactPhone),
		Locale: b.Locale, Plate: b.VehiclePlate,
	})
	if err != nil {
		return VerifyResult{}, err
	}

	confirm, err := p.confirmsByItself(ctx, settings, b, resolved)
	if err != nil {
		return VerifyResult{}, err
	}

	if err := p.settle(ctx, b, confirm, resolved); err != nil {
		return VerifyResult{}, err
	}

	view, token, err := p.publicView(ctx, b, settings)
	if err != nil {
		return VerifyResult{}, err
	}

	return VerifyResult{Status: b.Status, ManageToken: token, Booking: view}, nil
}

// lockPending reads the unverified booking under the locks of a verification, in
// the order of a creation (the contact, then the day), and refuses one that is
// verified already or whose hold has ended.
func (p *PublicUseCase) lockPending(ctx context.Context, garageID, bookingID string) (*domain.Booking, error) {
	loc, err := p.uc.location(ctx, garageID)
	if err != nil {
		return nil, err
	}

	first, err := p.uc.repo.FindBooking(ctx, garageID, bookingID, false)
	if err != nil {
		return nil, err
	}

	if err := p.lockForVerify(ctx, first, loc); err != nil {
		return nil, err
	}

	// Read again under the locks: the booking may have changed meanwhile.
	b, err := p.uc.repo.FindBooking(ctx, garageID, bookingID, true)
	if err != nil {
		return nil, err
	}

	if b.Status != domain.StatusPendingVerification {
		return nil, domain.ErrInvalidTransition
	}

	if !b.HoldLive(p.uc.now()) {
		return nil, domain.ErrHoldExpired
	}

	return b, nil
}

// checkVerifiable checks the code, that the slot still has a place for the
// booking (the others are counted, not the booking itself: its bay is checked
// again, and another free bay of the type is taken if it is not free) and the
// per-contact limits, which is the authoritative check, with the booking left out
// of the count (D18).
func (p *PublicUseCase) checkVerifiable(ctx context.Context, settings domain.Settings, b *domain.Booking, code string) error {
	if err := p.checkCode(ctx, b.ID, code); err != nil {
		return err
	}

	loc, err := p.uc.location(ctx, b.GarageID)
	if err != nil {
		return err
	}

	res, err := p.uc.resourcesOf(ctx, b.GarageID, true)
	if err != nil {
		return err
	}

	need, err := p.uc.needOf(ctx, settings, res, b.JobIDs)
	if err != nil {
		return err
	}

	placed, err := p.uc.claim(ctx, claimInput{
		settings: settings, loc: loc, res: res, need: need, start: b.StartsAt, moving: b, customer: true,
	})
	if err != nil {
		return err
	}

	placed.place(b)

	return p.checkLimits(ctx, b.GarageID, b.ContactHash, b.ID)
}

// settle makes the booking real: its customer and vehicle, its status, the audit
// entry and the event, and spends the code. If the transaction fails instead, the
// code stays and the visitor can try again.
func (p *PublicUseCase) settle(ctx context.Context, b *domain.Booking, confirm bool, r Resolved) error {
	before := bookingAudit(b)

	if err := b.Verify(confirm, p.uc.now()); err != nil {
		return err
	}

	b.CustomerID = &r.CustomerID
	if r.VehicleID != "" {
		b.VehicleID = &r.VehicleID
	}

	if r.PhoneOwnerID != "" {
		b.PhoneConflictCustomerID = &r.PhoneOwnerID
	}

	if err := p.uc.repo.SaveBooking(ctx, b); err != nil {
		return err
	}

	if err := p.uc.record(ctx, "", b.GarageID, ActionVerified, entityBooking, b.ID, before, bookingAudit(b)); err != nil {
		return err
	}

	if err := p.publishVerified(ctx, b); err != nil {
		return err
	}

	if err := p.otps.Delete(ctx, domain.OTPKey(b.ID)); err != nil {
		slog.WarnContext(ctx, "booking: deleting a spent code failed", "booking_id", b.ID, "error", err)
	}

	return nil
}

// lockForVerify takes the locks of a verification: the contact's, then the garage
// and day of the booking's slot (LLD 12.4).
func (p *PublicUseCase) lockForVerify(ctx context.Context, b *domain.Booking, loc *time.Location) error {
	if len(b.ContactHash) > 0 {
		if err := p.uc.repo.LockContact(ctx, b.ContactHash); err != nil {
			return err
		}
	}

	return p.uc.repo.LockDay(ctx, b.GarageID, domain.LocalDay(b.StartsAt, loc))
}

// confirmsByItself decides whether a verified booking is confirmed at once: the
// garage auto-confirms, unless it requires manual confirmation for a contact with
// 2 or more no-shows (LLD 12.5), or the e-mail matched a deactivated customer,
// whom staff must reactivate first (D7).
func (p *PublicUseCase) confirmsByItself(ctx context.Context, settings domain.Settings, b *domain.Booking, r Resolved) (bool, error) {
	if !settings.AutoConfirm || r.Deactivated {
		return false, nil
	}

	if !settings.ManualAfterNoShows {
		return true, nil
	}

	noShows, err := p.uc.repo.CountNoShows(ctx, b.GarageID, b.ContactHash)
	if err != nil {
		return false, err
	}

	return noShows < domain.ManualAfterNoShowCount, nil
}

// publishVerified publishes the event of a verification: booking.confirmed when
// the booking confirmed itself, booking.requested when it waits for staff (D26).
func (p *PublicUseCase) publishVerified(ctx context.Context, b *domain.Booking) error {
	if b.Status == domain.StatusConfirmed {
		return p.uc.publish(ctx, EventConfirmed, "", OriginPublicVerify, b)
	}

	return p.uc.publish(ctx, EventRequested, "", "", b)
}

// PublicBooking is a booking as its customer sees it (FR-BKG-04).
type PublicBooking struct {
	ID           string
	Status       domain.Status
	StartsAt     time.Time
	EndsAt       time.Time
	Timezone     string
	Garage       PageGarage
	Jobs         []JobView
	ContactName  string
	VehiclePlate string
	Description  string
	PhotoCount   int
	ReadOnly     bool
	CanAddPhoto  bool
	// CanChange is set while the customer can move or cancel the booking: it is
	// requested or confirmed and the cancellation window has not closed (D32).
	CanChange bool
}

// publicView reads what the customer sees of the booking, and its manage token.
func (p *PublicUseCase) publicView(
	ctx context.Context, b *domain.Booking, settings domain.Settings,
) (PublicBooking, string, error) {
	page, err := p.pages.Page(ctx, b.GarageID)
	if err != nil {
		return PublicBooking{}, "", err
	}

	page.Slug = settings.Slug

	jobs, err := p.uc.jobs.Named(ctx, b.GarageID, b.JobIDs)
	if err != nil {
		return PublicBooking{}, "", err
	}

	photos, err := p.uc.photos.Count(ctx, b.GarageID, b.ID)
	if err != nil {
		return PublicBooking{}, "", err
	}

	token, err := domain.ManageToken(p.uc.manageKey, b.ID)
	if err != nil {
		return PublicBooking{}, "", err
	}

	now := p.uc.now()

	return PublicBooking{
		ID: b.ID, Status: b.Status, StartsAt: b.StartsAt, EndsAt: b.EndsAt, Timezone: page.Timezone, Garage: page, Jobs: jobs,
		ContactName: b.ContactName, VehiclePlate: b.VehiclePlate, Description: b.Description, PhotoCount: photos,
		ReadOnly: b.ReadOnlyAt(now), CanAddPhoto: b.CanAddPhoto(now) && photos < domain.MaxPhotos,
		CanChange: b.CheckCustomerChange(now, settings.CancelWindow()) == nil,
	}, token, nil
}

// managedGarage is the garage of a booking a manage token opens: its card and
// its rules.
type managedGarage struct {
	Page     PageGarage
	Settings domain.Settings
}

// forToken finds the booking a manage token opens and runs fn on it in the
// garage's transaction. A forged or wrong token, a booking that is not verified
// yet and a garage that cannot take bookings (D36) are all the same unknown page.
func (p *PublicUseCase) forToken(
	ctx context.Context, token string, forUpdate bool, fn func(ctx context.Context, b *domain.Booking, g managedGarage) error,
) error {
	bookingID, ok := domain.ParseManageToken(p.uc.manageKey, token)
	if !ok {
		return domain.ErrPageNotFound
	}

	garageID, err := p.uc.repo.FindGarageOfBooking(ctx, bookingID)
	if errors.Is(err, domain.ErrBookingNotFound) {
		return domain.ErrPageNotFound
	}

	if err != nil {
		return err
	}

	return p.tx.InGarage(ctx, garageID, func(ctx context.Context) error {
		page, settings, err := p.bookable(ctx, garageID)
		if err != nil {
			return err
		}

		b, err := p.uc.repo.FindBooking(ctx, garageID, bookingID, forUpdate)
		if errors.Is(err, domain.ErrBookingNotFound) || (err == nil && b.Status == domain.StatusPendingVerification) {
			return domain.ErrPageNotFound
		}

		if err != nil {
			return err
		}

		return fn(ctx, b, managedGarage{Page: page, Settings: settings})
	})
}

// Get returns the booking of a manage token: read-only once it is terminal or has
// started (LLD 12.6).
func (p *PublicUseCase) Get(ctx context.Context, token string) (*PublicBooking, error) {
	var out PublicBooking

	err := p.forToken(ctx, token, false, func(ctx context.Context, b *domain.Booking, g managedGarage) error {
		var err error

		out, _, err = p.publicView(ctx, b, g.Settings)

		return err
	})
	if err != nil {
		return nil, toAppError("get public booking", err)
	}

	return &out, nil
}

// AddPhoto adds a photo to the booking of a manage token: JPEG, PNG or WebP of at
// most 5 MB, up to 3 of them, only while the booking is requested or confirmed
// and has not started (FR-BKG-10, D6).
func (p *PublicUseCase) AddPhoto(ctx context.Context, token string, content []byte, contentType string) error {
	if len(content) == 0 || len(content) > domain.MaxPhotoBytes {
		return toAppError("add booking photo", domain.ErrPhotoRejected)
	}

	err := p.forToken(ctx, token, true, func(ctx context.Context, b *domain.Booking, _ managedGarage) error {
		if !b.CanAddPhoto(p.uc.now()) {
			return domain.ErrPhotoNotAllowed
		}

		n, err := p.uc.photos.Count(ctx, b.GarageID, b.ID)
		if err != nil {
			return err
		}

		if n >= domain.MaxPhotos {
			return domain.ErrPhotoLimit
		}

		// The audit entry goes first and the photo last: the object is uploaded in
		// the registration, and a later failure in this transaction would leave it
		// behind with no file row to find it by.
		if err := p.uc.record(ctx, "", b.GarageID, ActionPhotoAdded, entityBooking, b.ID, nil, map[string]any{"photos": n + 1}); err != nil {
			return err
		}

		return p.uc.photos.Add(ctx, b.GarageID, b.ID, content, contentType)
	})
	if err != nil {
		return toAppError("add booking photo", err)
	}

	return nil
}

// OwnerGarage is a garage on an owner's chain page.
type OwnerGarage struct {
	Name    string
	Address string
	Phone   string
	LogoURL string
	Slug    string
}

// OwnerPage is the owner's chain page: its address and the garages it lists now.
type OwnerPage struct {
	Slug    string
	Garages []OwnerGarage
}

// PublicOwnerPage lists the garages of the chain page with the slug whose booking
// is on and whose plan includes it (FR-BKG-11, D15). An unknown slug and a page
// with no garage to list are the same domain.ErrPageNotFound: nothing tells them
// apart.
func (p *PublicUseCase) PublicOwnerPage(ctx context.Context, slug string) ([]OwnerGarage, error) {
	slug = strings.ToLower(strings.TrimSpace(slug))
	if !domain.ValidSlug(slug) {
		return nil, toAppError("get owner page", domain.ErrPageNotFound)
	}

	ids, err := p.uc.repo.FindOwnerGarages(ctx, slug)
	if err != nil {
		return nil, toAppError("get owner page", err)
	}

	if len(ids) == 0 {
		return nil, toAppError("get owner page", domain.ErrPageNotFound)
	}

	garages, err := p.bookableGarages(ctx, ids)
	if err != nil {
		return nil, toAppError("get owner page", err)
	}

	if len(garages) == 0 {
		return nil, toAppError("get owner page", domain.ErrPageNotFound)
	}

	return garages, nil
}

// bookableGarages reads the card of each garage that takes bookings now.
func (p *PublicUseCase) bookableGarages(ctx context.Context, ids []string) ([]OwnerGarage, error) {
	var out []OwnerGarage

	for _, id := range ids {
		err := p.tx.InGarage(ctx, id, func(ctx context.Context) error {
			page, settings, err := p.bookable(ctx, id)
			if errors.Is(err, domain.ErrPageNotFound) {
				return nil
			}

			if err != nil {
				return err
			}

			out = append(out, OwnerGarage{Name: page.Name, Address: page.Address, Phone: page.Phone, LogoURL: page.LogoURL, Slug: settings.Slug})

			return nil
		})
		if err != nil {
			return nil, err
		}
	}

	return out, nil
}

// GetOwnerPage returns the signed-in owner's chain page and the garages it lists
// now. Only an owner of a garage has one (D15). It runs in the user's transaction.
func (p *PublicUseCase) GetOwnerPage(ctx context.Context, ownerUserID string) (OwnerPage, error) {
	ids, err := p.ownerGarages(ctx, ownerUserID)
	if err != nil {
		return OwnerPage{}, toAppError("get owner page", err)
	}

	slug, err := p.uc.repo.GetOwnerPage(ctx, ownerUserID)
	if err != nil {
		return OwnerPage{}, toAppError("get owner page", err)
	}

	return p.ownerPage(ctx, slug, ids)
}

// UpdateOwnerPage sets the owner's chain page address, or removes the page when
// it is empty.
func (p *PublicUseCase) UpdateOwnerPage(ctx context.Context, ownerUserID, slug string) (OwnerPage, error) {
	ids, err := p.ownerGarages(ctx, ownerUserID)
	if err != nil {
		return OwnerPage{}, toAppError("update owner page", err)
	}

	slug = strings.ToLower(strings.TrimSpace(slug))
	if slug != "" && !domain.ValidSlug(slug) {
		return OwnerPage{}, toAppError("update owner page", &domain.FieldError{
			Field: "slug", Issue: apperror.IssueInvalid, Message: "slug is 3 to 60 characters of a-z, 0-9 and -",
		})
	}

	before, err := p.uc.repo.GetOwnerPage(ctx, ownerUserID)
	if err != nil {
		return OwnerPage{}, toAppError("update owner page", err)
	}

	if err := p.uc.repo.SaveOwnerPage(ctx, ownerUserID, slug); err != nil {
		return OwnerPage{}, toAppError("update owner page", err)
	}

	if before == slug {
		return p.ownerPage(ctx, slug, ids)
	}

	// The page is the owner's, across garages, so the entry has no garage.
	if err := p.uc.record(ctx, ownerUserID, "", ActionOwnerPageUpdated, entityOwnerPage, ownerUserID,
		ownerPageAudit{Slug: before}, ownerPageAudit{Slug: slug}); err != nil {
		return OwnerPage{}, err
	}

	return p.ownerPage(ctx, slug, ids)
}

// ownerGarages lists the owner's garages, or refuses a user who owns none.
func (p *PublicUseCase) ownerGarages(ctx context.Context, ownerUserID string) ([]string, error) {
	ids, err := p.uc.owners.OwnerGarageIDs(ctx, ownerUserID)
	if err != nil {
		return nil, err
	}

	if len(ids) == 0 {
		return nil, domain.ErrOwnerOnly
	}

	return ids, nil
}

func (p *PublicUseCase) ownerPage(ctx context.Context, slug string, ids []string) (OwnerPage, error) {
	if slug == "" {
		return OwnerPage{}, nil
	}

	garages, err := p.bookableGarages(ctx, ids)
	if err != nil {
		return OwnerPage{}, toAppError("read owner page", err)
	}

	return OwnerPage{Slug: slug, Garages: garages}, nil
}

// PurgeUnverified deletes the bookings that were never verified, an hour after
// their hold ended (LLD 12.5, D3), and returns how many. A second instance
// running at the same time skips it.
func (p *PublicUseCase) PurgeUnverified(ctx context.Context) (int, error) {
	var n int

	err := p.tx.Run(ctx, func(ctx context.Context) error {
		locked, err := p.uc.repo.TryLockJob(ctx, "purge-unverified")
		if err != nil || !locked {
			return err
		}

		n, err = p.uc.repo.DeleteExpiredUnverified(ctx, p.uc.now().Add(-domain.UnverifiedRetention))

		return err
	})
	if err != nil {
		return 0, toAppError("purge unverified bookings", err)
	}

	return n, nil
}

// DefaultPurgeInterval is how often the cleanup of unverified bookings runs.
const DefaultPurgeInterval = time.Hour

// SchedulePurge runs the cleanup now and then every interval until ctx is
// cancelled.
func (p *PublicUseCase) SchedulePurge(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		if _, err := p.PurgeUnverified(ctx); err != nil && ctx.Err() == nil {
			slog.ErrorContext(ctx, "booking: purging unverified bookings failed", "error", err)
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// hashHex is the keyed hash of s, in hex.
func hashHex(key []byte, s string) string {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(s))

	return hex.EncodeToString(mac.Sum(nil))
}
