// Package contract holds the stand-in handler of a route whose contract is published before its code (the catch-up to
// old 6c092b5). It goes away with the last user: a route in main never answers with it.
package contract

import (
	"context"
	"errors"

	"github.com/perspective-team/fms-be/internal/apperr"
)

var errPending = errors.New("route is in the contract, its handler is not written yet")

// Pending answers 500 INTERNAL; only the types matter, for the OpenAPI document.
func Pending[I, O any](context.Context, *I) (*O, error) {
	return nil, apperr.New(apperr.CodeInternal, apperr.InternalMessage, errPending)
}
