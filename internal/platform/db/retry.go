package db

import (
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
)

// ErrRetryTransaction is wrapped by an error that asks for its whole request to be
// run again in a new transaction: what it read is stale and cannot be fixed within
// the transaction, such as a day lock that would be taken out of order.
var ErrRetryTransaction = errors.New("retry the transaction")

// Postgres error codes of a transaction that lost to another and may succeed when
// run again: a deadlock, and a serialization failure.
const (
	sqlStateDeadlock             = "40P01"
	sqlStateSerializationFailure = "40001"
)

// Retryable reports whether err asks for its transaction to be run again, or is
// the loss of a deadlock or a serialization failure, which Postgres has rolled
// back and which a second run avoids.
func Retryable(err error) bool {
	if errors.Is(err, ErrRetryTransaction) {
		return true
	}

	pgErr, ok := errors.AsType[*pgconn.PgError](err)

	return ok && (pgErr.Code == sqlStateDeadlock || pgErr.Code == sqlStateSerializationFailure)
}
