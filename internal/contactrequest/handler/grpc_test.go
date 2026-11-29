package handler_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	platformv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/platform/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/viettechno/vietgara-backend/internal/contactrequest/domain"
	"github.com/viettechno/vietgara-backend/internal/contactrequest/handler"
	"github.com/viettechno/vietgara-backend/internal/contactrequest/usecase"
	"github.com/viettechno/vietgara-backend/internal/platform/access"
	"github.com/viettechno/vietgara-backend/internal/platform/audit"
)

type memRepo struct {
	r      *domain.Request
	status domain.Status
	limit  int
	offset int
}

func (m *memRepo) List(_ context.Context, s domain.Status, limit, offset int) ([]*domain.Request, int, int, error) {
	m.status, m.limit, m.offset = s, limit, offset

	return []*domain.Request{m.r}, 1, 1, nil
}

func (m *memRepo) Get(_ context.Context, id string) (*domain.Request, error) {
	if id != m.r.ID {
		return nil, domain.ErrNotFound
	}

	c := *m.r

	return &c, nil
}

func (m *memRepo) Update(_ context.Context, id string, u domain.Update, _ string, now time.Time) (domain.Status, string, error) {
	if id != m.r.ID {
		return "", "", domain.ErrNotFound
	}

	status, note := m.r.Status, m.r.Note

	m.r.Status = u.Status
	if u.Note != nil {
		m.r.Note = *u.Note
	}

	m.r.UpdatedByName, m.r.UpdatedAt = "Trần Hỗ Trợ", &now

	return status, note, nil
}

func (m *memRepo) Purge(context.Context) (int, error) { return 0, nil }

type noAudit struct{}

func (noAudit) Record(context.Context, audit.Entry) error { return nil }

func TestContactRequestPolicies(t *testing.T) {
	t.Parallel()

	p := handler.Policies()
	assert.Equal(t, access.PlatformContactRequestRead, p[platformv1.ContactRequestService_ListContactRequests_FullMethodName].Platform)
	assert.Equal(t, access.PlatformContactRequestWrite, p[platformv1.ContactRequestService_UpdateContactRequest_FullMethodName].Platform)
}

func TestContactRequestRPCs(t *testing.T) {
	t.Parallel()

	sent := time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC)
	repo := &memRepo{r: &domain.Request{
		ID: "r1", Name: "Nguyễn Văn A", Phone: "0938038621", Locale: "vi", Status: domain.StatusNew, CreatedAt: sent,
	}}
	srv := handler.NewAdminServer(usecase.NewAdmin(repo, noAudit{}))
	ctx := t.Context()

	list, err := srv.ListContactRequests(ctx, &platformv1.ListContactRequestsRequest{
		Status: platformv1.ContactRequestStatus_CONTACT_REQUEST_STATUS_NEW, Page: 2, PageSize: 500,
	})
	require.NoError(t, err)
	assert.Equal(t, domain.StatusNew, repo.status)
	assert.Equal(t, 100, repo.limit, "at most 100 a page")
	assert.Equal(t, 100, repo.offset)
	assert.Equal(t, int32(1), list.GetNewCount())
	require.Len(t, list.GetData(), 1)
	assert.Equal(t, sent.AddDate(1, 0, 0), list.GetData()[0].GetDeleteAt().AsTime(), "deleted 12 months after it was sent")
	assert.Nil(t, list.GetData()[0].GetUpdatedAt())

	_, err = srv.ListContactRequests(ctx, &platformv1.ListContactRequestsRequest{})
	require.NoError(t, err)
	assert.Equal(t, domain.Status(""), repo.status, "unspecified lists every status")
	assert.Equal(t, 20, repo.limit)

	_, err = srv.ListContactRequests(ctx, &platformv1.ListContactRequestsRequest{Status: platformv1.ContactRequestStatus(99)})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "an unknown status is refused, not read as every status")

	note := "Đã gọi lại"
	resp, err := srv.UpdateContactRequest(ctx, &platformv1.UpdateContactRequestRequest{
		ContactRequestId: "r1", Status: platformv1.ContactRequestStatus_CONTACT_REQUEST_STATUS_HANDLED, Note: &note,
	})
	require.NoError(t, err)
	assert.Equal(t, platformv1.ContactRequestStatus_CONTACT_REQUEST_STATUS_HANDLED, resp.GetContactRequest().GetStatus())
	assert.Equal(t, note, resp.GetContactRequest().GetNote())
	assert.Equal(t, "Trần Hỗ Trợ", resp.GetContactRequest().GetUpdatedByName())
	assert.NotNil(t, resp.GetContactRequest().GetUpdatedAt())

	_, err = srv.UpdateContactRequest(ctx, &platformv1.UpdateContactRequestRequest{ContactRequestId: "r1"})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "unspecified status")

	_, err = srv.UpdateContactRequest(ctx, &platformv1.UpdateContactRequestRequest{
		ContactRequestId: "missing", Status: platformv1.ContactRequestStatus_CONTACT_REQUEST_STATUS_NEW,
	})
	assert.Equal(t, codes.NotFound, status.Code(err))
}
