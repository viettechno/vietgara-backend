package handler

import (
	"context"

	"github.com/viettechno/vietgara-backend/internal/printagent/protocol"
)

// WriteMessage is the hub's write, for the tests of a closing connection.
func (h *AgentHub) WriteMessage(ctx context.Context, msg protocol.Message) error {
	return h.write(ctx, nil, msg)
}

// WriteContext and WriteGrace expose the grace of a write in progress.
var WriteContext = writeContext

const WriteGrace = writeGrace
