package handler_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/booking/handler"
	"github.com/viettechno/vietgara-backend/internal/platform/outbox"
)

func TestSubscribeRegistersTheAnonymizationConsumer(t *testing.T) {
	t.Parallel()

	e := newEnv(t)
	d := outbox.NewDispatcher()
	handler.Subscribe(d, outbox.NewProcessor(nil, nil), e.uc)

	handlers := d.Handlers("customer.anonymized")
	require.Len(t, handlers, 1)
	assert.Equal(t, "booking", handler.ConsumerName)
}
