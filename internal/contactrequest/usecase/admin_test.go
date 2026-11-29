package usecase_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/contactrequest/domain"
	"github.com/viettechno/vietgara-backend/internal/contactrequest/usecase"
	"github.com/viettechno/vietgara-backend/internal/platform/audit"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
)

// fakeAdminRepo keeps requests in memory.
type fakeAdminRepo struct {
	mu       sync.Mutex
	byID     map[string]*domain.Request
	purged   bool
	err      error
	updateE  error
	purgeErr error
}

func (f *fakeAdminRepo) List(context.Context, domain.Status, int, int) ([]*domain.Request, int, int, error) {
	list := make([]*domain.Request, 0, len(f.byID))
	for _, r := range f.byID {
		list = append(list, r)
	}

	return list, len(list), 1, f.err
}

func (f *fakeAdminRepo) Get(_ context.Context, id string) (*domain.Request, error) {
	if f.err != nil {
		return nil, f.err
	}

	r, ok := f.byID[id]
	if !ok {
		return nil, domain.ErrNotFound
	}

	c := *r

	return &c, nil
}

func (f *fakeAdminRepo) Update(_ context.Context, id string, u domain.Update, actor string, now time.Time) (domain.Status, string, error) {
	if f.updateE != nil {
		return "", "", f.updateE
	}

	r, ok := f.byID[id]
	if !ok {
		return "", "", domain.ErrNotFound
	}

	status, note := r.Status, r.Note
	r.Status = u.Status

	if u.Note != nil {
		r.Note = *u.Note
	}

	r.UpdatedByName, r.UpdatedAt = actor, &now

	return status, note, nil
}

func (f *fakeAdminRepo) Purge(context.Context) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.purged = true

	return 2, f.purgeErr
}

type fakeAudit struct {
	entries []audit.Entry
	err     error
}

func (f *fakeAudit) Record(_ context.Context, e audit.Entry) error {
	f.entries = append(f.entries, e)

	return f.err
}

func code(t *testing.T, err error) apperror.Code {
	t.Helper()

	var appErr *apperror.AppError
	require.ErrorAs(t, err, &appErr)

	return appErr.Code
}

func TestAdminUpdate(t *testing.T) {
	t.Parallel()

	repo := &fakeAdminRepo{byID: map[string]*domain.Request{"r1": {ID: "r1", Status: domain.StatusNew, Note: "old"}}}
	log := &fakeAudit{}
	uc := usecase.NewAdmin(repo, log)
	ctx := t.Context()

	got, err := uc.Update(ctx, "r1", domain.Update{Status: domain.StatusHandled})
	require.NoError(t, err)
	assert.Equal(t, domain.StatusHandled, got.Status)
	assert.Equal(t, "old", got.Note, "no note keeps the note")
	require.Len(t, log.entries, 1)
	assert.Equal(t, "contact_request.updated", log.entries[0].Action)
	assert.Equal(t, "r1", log.entries[0].EntityID)
	assert.JSONEq(t, `{"status":"new","hasNote":true}`, mustJSON(t, log.entries[0].Before))
	assert.JSONEq(t, `{"status":"handled","hasNote":true}`, mustJSON(t, log.entries[0].After), "the note is kept")

	callNote := "Đã gọi anh A số 0938038621"
	_, err = uc.Update(ctx, "r1", domain.Update{Status: domain.StatusHandled, Note: &callNote})
	require.NoError(t, err)
	assert.JSONEq(t, `{"status":"handled","hasNote":true,"noteChanged":true}`, mustJSON(t, log.entries[1].After),
		"the log says the note changed, never what it says")

	_, err = uc.Update(ctx, "r1", domain.Update{})
	assert.Equal(t, apperror.CodeInvalidArgument, code(t, err))

	_, err = uc.Update(ctx, "missing", domain.Update{Status: domain.StatusNew})
	assert.Equal(t, apperror.CodeNotFound, code(t, err))

	repo.updateE = errBoom
	_, err = uc.Update(ctx, "r1", domain.Update{Status: domain.StatusNew})
	assert.Equal(t, apperror.CodeInternal, code(t, err))

	repo.updateE, log.err = nil, errBoom
	_, err = uc.Update(ctx, "r1", domain.Update{Status: domain.StatusNew})
	assert.Equal(t, apperror.CodeInternal, code(t, err))
}

func TestAdminListAndPurge(t *testing.T) {
	t.Parallel()

	repo := &fakeAdminRepo{byID: map[string]*domain.Request{"r1": {ID: "r1"}}}
	uc := usecase.NewAdmin(repo, &fakeAudit{})
	ctx := t.Context()

	res, err := uc.List(ctx, "", usecase.Page{Page: 1, PageSize: 20})
	require.NoError(t, err)
	assert.Equal(t, 1, res.Total)
	assert.Equal(t, 1, res.NewCount)

	n, err := uc.Purge(ctx)
	require.NoError(t, err)
	assert.Equal(t, 2, n)
	assert.True(t, repo.purged)

	repo.err, repo.purgeErr = errBoom, errBoom
	_, err = uc.List(ctx, "", usecase.Page{Page: 1, PageSize: 20})
	assert.Equal(t, apperror.CodeInternal, code(t, err))

	_, err = uc.Purge(ctx)
	assert.Equal(t, apperror.CodeInternal, code(t, err))

	_, err = uc.Update(ctx, "r1", domain.Update{Status: domain.StatusNew})
	assert.Equal(t, apperror.CodeInternal, code(t, err))
}

func TestAdminSchedulePurge(t *testing.T) {
	t.Parallel()

	repo := &fakeAdminRepo{}
	uc := usecase.NewAdmin(repo, &fakeAudit{})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})

	go func() {
		uc.SchedulePurge(ctx, time.Hour)
		close(done)
	}()

	assert.Eventually(t, func() bool {
		repo.mu.Lock()
		defer repo.mu.Unlock()

		return repo.purged
	}, 5*time.Second, 10*time.Millisecond, "a purge runs at once")
	cancel()
	<-done
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()

	raw, err := json.Marshal(v)
	require.NoError(t, err)

	return string(raw)
}
