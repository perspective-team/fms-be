// Package apperr holds the error codes and the error type shared by every API response.
package apperr

import "net/http"

// Code is the machine readable error code sent to clients. Values match the old backend.
type Code string

const (
	CodeUnauthorized Code = "UNAUTHORIZED"
	CodeForbidden    Code = "FORBIDDEN"
	CodeNotFound     Code = "NOT_FOUND"
	CodeBadRequest   Code = "BAD_REQUEST"
	CodeConflict     Code = "CONFLICT"
	CodeValidation   Code = "VALIDATION"
	CodeInternal     Code = "INTERNAL"
)

// Custom codes of the old services, each with its own status (A:server/modules/auth/auth.service.ts,
// A:server/modules/tablet/tablet.service.ts).
const (
	CodeInvalidCredentials  Code = "INVALID_CREDENTIALS"   //nolint:gosec // G101: an error code, not a secret. 401
	CodeTooManyAttempts     Code = "TOO_MANY_ATTEMPTS"     // 429
	CodeTabletLoginRequired Code = "TABLET_LOGIN_REQUIRED" // 401
	CodeInvalidPin          Code = "INVALID_PIN"           // 401
	CodePinCooldown         Code = "PIN_COOLDOWN"          // 429
	CodeHMBelowStart        Code = "HM_BELOW_START"        // 400
	CodeHMLargeGap          Code = "HM_LARGE_GAP"          // 400
	CodeP2HRequired         Code = "P2H_REQUIRED"          // 409
	CodeFitCheckDone        Code = "FIT_CHECK_DONE"        // 409
	CodeUnitBreakdown       Code = "UNIT_BREAKDOWN"        // 409
	CodeAlreadyOperating    Code = "ALREADY_OPERATING"     // 409
	CodeNoAssignment        Code = "NO_ASSIGNMENT"         // 409
	CodeNoteRequired        Code = "NOTE_REQUIRED"         // 400
)

// Status returns the HTTP status for a code. Unknown codes are treated as internal errors.
func Status(c Code) int {
	switch c {
	case CodeUnauthorized, CodeInvalidCredentials, CodeTabletLoginRequired, CodeInvalidPin:
		return http.StatusUnauthorized
	case CodeForbidden:
		return http.StatusForbidden
	case CodeNotFound:
		return http.StatusNotFound
	case CodeBadRequest, CodeValidation, CodeHMBelowStart, CodeHMLargeGap, CodeNoteRequired:
		return http.StatusBadRequest
	case CodeConflict, CodeP2HRequired, CodeFitCheckDone, CodeUnitBreakdown, CodeAlreadyOperating, CodeNoAssignment:
		return http.StatusConflict
	case CodeTooManyAttempts, CodePinCooldown:
		return http.StatusTooManyRequests
	case CodeInternal:
		return http.StatusInternalServerError
	default:
		return http.StatusInternalServerError
	}
}
