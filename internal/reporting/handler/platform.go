package handler

import (
	"context"
	"time"

	platformv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/platform/v1"

	"github.com/viettechno/vietgara-backend/internal/middleware"
	"github.com/viettechno/vietgara-backend/internal/platform/access"
	"github.com/viettechno/vietgara-backend/internal/platform/feature"
	"github.com/viettechno/vietgara-backend/internal/reporting/usecase"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
)

// PlatformStatsServer serves the figures of the admin dashboards (Release
// 14.4, FR-ADM-01..03) to platform staff with stats.read.
type PlatformStatsServer struct {
	platformv1.UnimplementedPlatformStatsServiceServer

	uc *usecase.PlatformStatsUseCase
}

// NewPlatformStatsServer wires the handler to its use case.
func NewPlatformStatsServer(uc *usecase.PlatformStatsUseCase) *PlatformStatsServer {
	return &PlatformStatsServer{uc: uc}
}

// PlatformStatsPolicies declares the platform permission of each RPC.
func PlatformStatsPolicies() middleware.Policies {
	read := middleware.PlatformMethod(access.PlatformStatsRead)

	return middleware.InFeature(feature.Core, middleware.Policies{
		platformv1.PlatformStatsService_GetSignupStats_FullMethodName:   read,
		platformv1.PlatformStatsService_GetLicenseStats_FullMethodName:  read,
		platformv1.PlatformStatsService_GetActivityStats_FullMethodName: read,
	})
}

// statsRequest is the period and range every call takes.
type statsRequest interface {
	GetPeriod() platformv1.StatsPeriod
	GetFrom() string
	GetTo() string
}

// GetSignupStats returns the sign-ups of a range.
func (s *PlatformStatsServer) GetSignupStats(ctx context.Context, req *platformv1.GetSignupStatsRequest) (*platformv1.GetSignupStatsResponse, error) {
	in, err := statsFromProto(req)
	if err != nil {
		return nil, apperror.ToGRPCError(err)
	}

	stats, err := s.uc.Signups(ctx, in)
	if err != nil {
		return nil, apperror.ToGRPCError(err)
	}

	resp := &platformv1.GetSignupStatsResponse{Totals: signupsToProto(stats.Totals), PreviousTotals: signupsToProto(stats.Previous)}
	for _, p := range stats.Points {
		resp.Points = append(resp.Points, &platformv1.SignupPoint{PeriodLabel: usecase.Label(in.Period, p.Start), Figures: signupsToProto(p.Figures)})
	}

	return resp, nil
}

// GetLicenseStats returns the licence changes of a range and the subscriptions now.
func (s *PlatformStatsServer) GetLicenseStats(ctx context.Context, req *platformv1.GetLicenseStatsRequest) (*platformv1.GetLicenseStatsResponse, error) {
	in, err := statsFromProto(req)
	if err != nil {
		return nil, apperror.ToGRPCError(err)
	}

	stats, err := s.uc.Licenses(ctx, in)
	if err != nil {
		return nil, apperror.ToGRPCError(err)
	}

	resp := &platformv1.GetLicenseStatsResponse{Totals: licensesToProto(stats.Totals), PreviousTotals: licensesToProto(stats.Previous)}
	for _, p := range stats.Points {
		resp.Points = append(resp.Points, &platformv1.LicensePoint{PeriodLabel: usecase.Label(in.Period, p.Start), Figures: licensesToProto(p.Figures)})
	}

	for _, n := range stats.SubscriptionsNow {
		resp.SubscriptionsByPlan = append(resp.SubscriptionsByPlan, &platformv1.PlanSubscriptions{
			PlanCode: n.PlanCode, PlanName: n.PlanName, Status: n.Status, Count: n.Count,
		})
	}

	return resp, nil
}

// GetActivityStats returns the documents of a range and the garages active now.
func (s *PlatformStatsServer) GetActivityStats(ctx context.Context, req *platformv1.GetActivityStatsRequest) (*platformv1.GetActivityStatsResponse, error) {
	in, err := statsFromProto(req)
	if err != nil {
		return nil, apperror.ToGRPCError(err)
	}

	stats, err := s.uc.Activity(ctx, in)
	if err != nil {
		return nil, apperror.ToGRPCError(err)
	}

	resp := &platformv1.GetActivityStatsResponse{
		Totals: activityToProto(stats.Totals), PreviousTotals: activityToProto(stats.Previous), ActiveGaragesNow: stats.ActiveGaragesNow,
	}
	for _, p := range stats.Points {
		resp.Points = append(resp.Points, &platformv1.ActivityPoint{PeriodLabel: usecase.Label(in.Period, p.Start), Figures: activityToProto(p.Figures)})
	}

	return resp, nil
}

func statsFromProto(req statsRequest) (usecase.StatsRequest, error) {
	from, err := time.Parse(dateLayout, req.GetFrom())
	if err != nil {
		return usecase.StatsRequest{}, apperror.Validation("from", apperror.IssueInvalid, "from must be a valid date (YYYY-MM-DD)")
	}

	to, err := time.Parse(dateLayout, req.GetTo())
	if err != nil {
		return usecase.StatsRequest{}, apperror.Validation("to", apperror.IssueInvalid, "to must be a valid date (YYYY-MM-DD)")
	}

	return usecase.StatsRequest{Period: statsPeriodFromProto(req.GetPeriod()), From: from, To: to}, nil
}

func statsPeriodFromProto(p platformv1.StatsPeriod) usecase.Period {
	switch p {
	case platformv1.StatsPeriod_STATS_PERIOD_DAY:
		return usecase.PeriodDay
	case platformv1.StatsPeriod_STATS_PERIOD_MONTH:
		return usecase.PeriodMonth
	case platformv1.StatsPeriod_STATS_PERIOD_YEAR:
		return usecase.PeriodYear
	case platformv1.StatsPeriod_STATS_PERIOD_UNSPECIFIED:
		return ""
	default:
		return ""
	}
}

func signupsToProto(f usecase.SignupFigures) *platformv1.SignupFigures {
	return &platformv1.SignupFigures{NewUsers: f.NewUsers, VerifiedUsers: f.VerifiedUsers, NewGarages: f.NewGarages}
}

func licensesToProto(f usecase.LicenseFigures) *platformv1.LicenseFigures {
	return &platformv1.LicenseFigures{
		NewTrials: f.NewTrials, Conversions: f.Conversions, Upgrades: f.Upgrades, Downgrades: f.Downgrades,
		PastDue: f.PastDue, Suspended: f.Suspended, Cancelled: f.Cancelled,
	}
}

func activityToProto(f usecase.ActivityFigures) *platformv1.ActivityFigures {
	return &platformv1.ActivityFigures{
		Quotes: f.Quotes, RepairOrders: f.RepairOrders, Settlements: f.Settlements,
		Transactions: f.Transactions(), ActiveGarages: f.ActiveGarages,
	}
}
