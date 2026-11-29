package domain_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/contactrequest/domain"
)

func TestUpdateValidate(t *testing.T) {
	t.Parallel()

	note := func(s string) *string { return &s }

	require.NoError(t, domain.Update{Status: domain.StatusNew}.Validate())
	require.NoError(t, domain.Update{Status: domain.StatusHandled, Note: note("Đã gọi lại\nhẹn demo")}.Validate())
	require.NoError(t, domain.Update{Status: domain.StatusHandled, Note: note(strings.Repeat("a", 1000))}.Validate())

	for name, u := range map[string]domain.Update{
		"no status":         {},
		"an unknown status": {Status: "archived"},
		"a long note":       {Status: domain.StatusNew, Note: note(strings.Repeat("a", 1001))},
		"a control":         {Status: domain.StatusNew, Note: note("a\x07b")},
	} {
		require.Error(t, u.Validate(), name)
	}
}

func TestRetention(t *testing.T) {
	t.Parallel()

	sent := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	r := domain.Request{CreatedAt: sent}
	assert.Equal(t, time.Date(2027, 11, 29, 10, 0, 0, 0, time.UTC), r.DeleteAt())
	assert.Equal(t, time.Date(2025, 11, 29, 10, 0, 0, 0, time.UTC), domain.PurgeCutoff(sent))
}
