package usecase

import (
	"context"
	"fmt"
	"time"

	"github.com/viettechno/vietgara-backend/pkg/apperror"
)

// The platform figures of the admin dashboards (Release 14.4, FR-ADM-01..03,
// LLD 13). They count across garages, in Vietnam time, and leave out the test
// users and the platform staff; the reader does both.

// PeriodAll asks a PlatformStatsReader for one bucket over the whole range:
// the totals. It is not a period a client can ask for.
const PeriodAll Period = "all"

// PeriodWeek buckets by ISO week, Monday first (Release 14.5, LLD PA13). Only
// the platform figures take it; a revenue report does not.
const PeriodWeek Period = "week"

// The longest range of each period (LLD PA4).
const (
	maxStatsDays   = 366
	maxStatsWeeks  = 156
	maxStatsMonths = 120
	maxStatsYears  = 20
)

// activeDays is the window of the garages active now (LLD PA9), and
// activeUserDays that of the users active now (LLD PA15).
const (
	activeDays     = 30
	activeUserDays = 7
)

// vietnam is the time zone of the platform figures (LLD PA3).
var vietnam = mustLoadLocation("Asia/Ho_Chi_Minh")

func mustLoadLocation(name string) *time.Location {
	loc, err := time.LoadLocation(name)
	if err != nil {
		panic(err)
	}

	return loc
}

// SignupFigures are the sign-ups of a bucket (FR-ADM-01). ActivatedGarages
// are the garages whose first transaction was in the bucket (LLD PA14).
type SignupFigures struct {
	NewUsers, VerifiedUsers, NewGarages, ActivatedGarages int32
}

// SignupFunnel follows the users who signed up in a range to now; each step
// counts only the users of the step before (FR-ADM-04, LLD PA14).
type SignupFunnel struct {
	SignedUp, Verified, WithGarage, WithTransaction, Converted int32
}

// LicenseFigures are the licence changes of a bucket (FR-ADM-02).
type LicenseFigures struct {
	NewTrials, Conversions, Upgrades, Downgrades, PastDue, Suspended, Cancelled int32
}

// ActivityFigures are the documents of a bucket (FR-ADM-03). ActiveGarages
// counts each garage once per bucket, ActiveUsers each user who worked in a
// garage (FR-ADM-05, LLD PA15).
type ActivityFigures struct {
	Quotes, RepairOrders, Settlements, ActiveGarages, ActiveUsers int32
}

// Transactions is the sum of the three documents.
func (f ActivityFigures) Transactions() int32 { return f.Quotes + f.RepairOrders + f.Settlements }

// PlanSubscriptions counts the subscriptions of one plan in one status.
type PlanSubscriptions struct {
	PlanCode, PlanName, Status string
	Count                      int32
}

// GarageRisk is why a garage is at risk (LLD PA16).
type GarageRisk string

// The reasons of LLD PA16.
const (
	GarageRiskNoTransactionYet GarageRisk = "no_transaction_yet"
	GarageRiskInactive         GarageRisk = "inactive"
)

// GarageAtRisk is a garage to call, with its owner and subscription
// (FR-ADM-06). LastTransactionAt is nil without a transaction.
type GarageAtRisk struct {
	GarageID, GarageName, OwnerName, OwnerEmail, PlanName, SubscriptionStatus string
	PeriodEnd, GarageCreatedAt                                                time.Time
	LastTransactionAt                                                         *time.Time
	Reason                                                                    GarageRisk
}

// Bucket is one bucket of figures, from its first day.
type Bucket[F any] struct {
	Start   time.Time
	Figures F
}

// Stats are the buckets of a range, with the totals of the range and of the
// range just before it (LLD PA5).
type Stats[F any] struct {
	Points           []Bucket[F]
	Totals, Previous F
}

// PlatformStatsReader reads the figures; implemented over the statistics
// functions of migrations 132 and 133 (LLD PA7). from (inclusive) and to (exclusive)
// are calendar dates in Vietnam time. Every bucket of the range is returned,
// oldest first; with PeriodAll, one bucket.
type PlatformStatsReader interface {
	Signups(ctx context.Context, period Period, from, to time.Time) ([]Bucket[SignupFigures], error)
	Licenses(ctx context.Context, period Period, from, to time.Time) ([]Bucket[LicenseFigures], error)
	Activity(ctx context.Context, period Period, from, to time.Time) ([]Bucket[ActivityFigures], error)
	SubscriptionsNow(ctx context.Context) ([]PlanSubscriptions, error)
	Funnel(ctx context.Context, from, to time.Time) (SignupFunnel, error)
	// GaragesAtRisk returns a page of the garages at risk, sorted by the end of
	// the period, then by name, and how many there are.
	GaragesAtRisk(ctx context.Context, limit, offset int) ([]GarageAtRisk, int, error)
}

// PlatformStatsUseCase serves the platform figures to the staff with
// stats.read, and the garages at risk to those with garage_directory.read;
// the handler's policies check both.
type PlatformStatsUseCase struct {
	reader PlatformStatsReader
	now    func() time.Time
}

// NewPlatformStatsUseCase wires the use case; now is the clock.
func NewPlatformStatsUseCase(reader PlatformStatsReader, now func() time.Time) *PlatformStatsUseCase {
	return &PlatformStatsUseCase{reader: reader, now: now}
}

// StatsRequest is a range of figures.
type StatsRequest struct {
	Period Period
	// From is inclusive, To exclusive; only their calendar dates are read.
	From, To time.Time
}

// SignupStats adds the funnel of the range to the sign-ups.
type SignupStats struct {
	Stats[SignupFigures]
	Funnel SignupFunnel
}

// LicenseStats adds the subscriptions now to the licence figures.
type LicenseStats struct {
	Stats[LicenseFigures]
	SubscriptionsNow []PlanSubscriptions
}

// ActivityStats adds the garages active now to the activity figures.
type ActivityStats struct {
	Stats[ActivityFigures]
	ActiveGaragesNow, ActiveUsersNow int32
}

// Signups returns the sign-ups of the range and their funnel.
func (uc *PlatformStatsUseCase) Signups(ctx context.Context, req StatsRequest) (*SignupStats, error) {
	stats, err := collect(ctx, "signup stats", req, uc.reader.Signups)
	if err != nil {
		return nil, err
	}

	funnel, err := uc.reader.Funnel(ctx, calendarDate(req.From), calendarDate(req.To))
	if err != nil {
		return nil, toAppError("signup stats", err)
	}

	return &SignupStats{Stats: *stats, Funnel: funnel}, nil
}

// GaragesAtRisk returns a page of the garages at risk and their number.
// page is 1-based.
func (uc *PlatformStatsUseCase) GaragesAtRisk(ctx context.Context, page, pageSize int) ([]GarageAtRisk, int, error) {
	garages, total, err := uc.reader.GaragesAtRisk(ctx, pageSize, (page-1)*pageSize)
	if err != nil {
		return nil, 0, toAppError("garages at risk", err)
	}

	return garages, total, nil
}

// Licenses returns the licence changes of the range and the subscriptions now.
func (uc *PlatformStatsUseCase) Licenses(ctx context.Context, req StatsRequest) (*LicenseStats, error) {
	stats, err := collect(ctx, "license stats", req, uc.reader.Licenses)
	if err != nil {
		return nil, err
	}

	now, err := uc.reader.SubscriptionsNow(ctx)
	if err != nil {
		return nil, toAppError("license stats", err)
	}

	return &LicenseStats{Stats: *stats, SubscriptionsNow: now}, nil
}

// Activity returns the documents of the range, the garages active in the last
// 30 days and the users active in the last 7, today included.
func (uc *PlatformStatsUseCase) Activity(ctx context.Context, req StatsRequest) (*ActivityStats, error) {
	stats, err := collect(ctx, "activity stats", req, uc.reader.Activity)
	if err != nil {
		return nil, err
	}

	local := uc.now().In(vietnam)
	tomorrow := time.Date(local.Year(), local.Month(), local.Day()+1, 0, 0, 0, 0, time.UTC)

	active, err := total(ctx, uc.reader.Activity, tomorrow.AddDate(0, 0, -activeDays), tomorrow)
	if err != nil {
		return nil, toAppError("activity stats", err)
	}

	users, err := total(ctx, uc.reader.Activity, tomorrow.AddDate(0, 0, -activeUserDays), tomorrow)
	if err != nil {
		return nil, toAppError("activity stats", err)
	}

	return &ActivityStats{Stats: *stats, ActiveGaragesNow: active.ActiveGarages, ActiveUsersNow: users.ActiveUsers}, nil
}

type readFunc[F any] func(ctx context.Context, period Period, from, to time.Time) ([]Bucket[F], error)

// collect reads the buckets of req, its totals and those of the period before.
func collect[F any](ctx context.Context, op string, req StatsRequest, read readFunc[F]) (*Stats[F], error) {
	from, to := calendarDate(req.From), calendarDate(req.To)

	buckets, err := checkStatsRange(req.Period, from, to)
	if err != nil {
		return nil, err
	}

	points, err := read(ctx, req.Period, from, to)
	if err != nil {
		return nil, toAppError(op, err)
	}

	totals, err := total(ctx, read, from, to)
	if err != nil {
		return nil, toAppError(op, err)
	}

	prevFrom, prevTo := previousRange(req.Period, from, to, buckets)

	previous, err := total(ctx, read, prevFrom, prevTo)
	if err != nil {
		return nil, toAppError(op, err)
	}

	return &Stats[F]{Points: points, Totals: totals, Previous: previous}, nil
}

func total[F any](ctx context.Context, read readFunc[F], from, to time.Time) (F, error) {
	var zero F

	buckets, err := read(ctx, PeriodAll, from, to)
	if err != nil || len(buckets) == 0 {
		return zero, err
	}

	return buckets[0].Figures, nil
}

// checkStatsRange validates a range (LLD PA4) and returns its number of
// buckets: days, ISO weeks, calendar months or years.
func checkStatsRange(period Period, from, to time.Time) (int, error) {
	if !from.Before(to) {
		return 0, apperror.Validation("from", apperror.IssueInvalid, ErrInvalidDateRange.Error())
	}

	last := to.AddDate(0, 0, -1)

	var buckets, limit int

	switch period {
	case PeriodDay:
		buckets, limit = int(to.Sub(from).Hours()/24), maxStatsDays
	case PeriodWeek:
		buckets, limit = int(monday(last).Sub(monday(from)).Hours()/24)/7+1, maxStatsWeeks
	case PeriodMonth:
		buckets, limit = (last.Year()-from.Year())*12+int(last.Month()-from.Month())+1, maxStatsMonths
	case PeriodYear:
		buckets, limit = last.Year()-from.Year()+1, maxStatsYears
	case PeriodQuarter, PeriodAll:
		return 0, apperror.Validation("period", apperror.IssueInvalid, "period must be day, week, month or year")
	default:
		return 0, apperror.Validation("period", apperror.IssueInvalid, "period must be day, week, month or year")
	}

	if buckets > limit {
		return 0, apperror.Validation("to", apperror.IssueInvalid, "the range has more buckets than the period allows")
	}

	return buckets, nil
}

// previousRange is the range just before from (LLD PA5): the same number of
// days for a day period; both ends moved back by the number of buckets for a
// week, a month or a year period.
func previousRange(period Period, from, to time.Time, buckets int) (time.Time, time.Time) {
	switch period {
	case PeriodWeek:
		return from.AddDate(0, 0, -7*buckets), to.AddDate(0, 0, -7*buckets)
	case PeriodMonth:
		return monthsBack(from, buckets, false), monthsBack(to, buckets, true)
	case PeriodYear:
		return monthsBack(from, 12*buckets, false), monthsBack(to, 12*buckets, true)
	case PeriodDay, PeriodQuarter, PeriodAll:
		return from.AddDate(0, 0, -buckets), from
	default:
		return from.AddDate(0, 0, -buckets), from
	}
}

// monday is the Monday of day's ISO week.
func monday(day time.Time) time.Time {
	return day.AddDate(0, 0, -(int(day.Weekday())+6)%7)
}

// monthsBack moves a day n months back. A day the earlier month does not have
// (March 30 to February 30) becomes its last day for the start of a range, and
// the first of the month after it for the exclusive end, so the range is never
// empty and "this month so far" on March 30 ends with February (LLD PA5).
func monthsBack(day time.Time, n int, end bool) time.Time {
	first := time.Date(day.Year(), day.Month()-time.Month(n), 1, 0, 0, 0, 0, day.Location())
	last := first.AddDate(0, 1, -1)

	switch {
	case day.Day() <= last.Day():
		return first.AddDate(0, 0, day.Day()-1)
	case end:
		return last.AddDate(0, 0, 1)
	default:
		return last
	}
}

// Label formats the first day of a bucket for its period: "2027-01-02",
// "2027-W01" (the ISO year and week), "2027-01", "2027-Q1" or "2027".
func Label(period Period, start time.Time) string {
	switch period {
	case PeriodWeek:
		year, week := start.ISOWeek()

		return fmt.Sprintf("%d-W%02d", year, week)
	case PeriodMonth:
		return start.Format("2006-01")
	case PeriodQuarter:
		return fmt.Sprintf("%d-Q%d", start.Year(), (int(start.Month())-1)/3+1)
	case PeriodYear:
		return start.Format("2006")
	case PeriodDay, PeriodAll:
		return start.Format(time.DateOnly)
	default:
		return start.Format(time.DateOnly)
	}
}
