package client

import (
	"context"
	"net/http"
	"net/url"

	platformv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/platform/v1"
)

// GetSignupStats reads the sign-ups of a range; query holds period, from and to.
func (c *Client) GetSignupStats(ctx context.Context, query url.Values) (*platformv1.GetSignupStatsResponse, error) {
	return call[platformv1.GetSignupStatsResponse](ctx, c, http.MethodGet, "/api/v1/admin/stats/signups?"+query.Encode(), nil)
}

// GetLicenseStats reads the licence changes of a range and the subscriptions now.
func (c *Client) GetLicenseStats(ctx context.Context, query url.Values) (*platformv1.GetLicenseStatsResponse, error) {
	return call[platformv1.GetLicenseStatsResponse](ctx, c, http.MethodGet, "/api/v1/admin/stats/licenses?"+query.Encode(), nil)
}

// GetActivityStats reads the documents of a range and the garages active now.
func (c *Client) GetActivityStats(ctx context.Context, query url.Values) (*platformv1.GetActivityStatsResponse, error) {
	return call[platformv1.GetActivityStatsResponse](ctx, c, http.MethodGet, "/api/v1/admin/stats/activity?"+query.Encode(), nil)
}

// ListGaragesAtRisk reads a page of the garages at risk; query holds page and pageSize.
func (c *Client) ListGaragesAtRisk(ctx context.Context, query url.Values) (*platformv1.ListGaragesAtRiskResponse, error) {
	return call[platformv1.ListGaragesAtRiskResponse](ctx, c, http.MethodGet, "/api/v1/admin/stats/garages-at-risk?"+query.Encode(), nil)
}
