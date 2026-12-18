package attendance

import (
	"errors"
	"net/http"
)

// APIError is a structured failure that maps to the spec's error body:
//
//	{"error": {"code": "...", "message": "...", "details": {...}}}
//
// Service methods return *APIError for anything a caller can act on (a GPS fix
// out of radius, a missing photo); everything else is an internal error.
type APIError struct {
	Status  int            `json:"-"`
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details,omitempty"`
}

func (e *APIError) Error() string { return e.Code + ": " + e.Message }

func apiErr(status int, code, message string) *APIError {
	return &APIError{Status: status, Code: code, Message: message}
}

func apiErrDetails(status int, code, message string, details map[string]any) *APIError {
	return &APIError{Status: status, Code: code, Message: message, Details: details}
}

func asAPIError(err error) (*APIError, bool) {
	var e *APIError
	if errors.As(err, &e) {
		return e, true
	}
	return nil, false
}

// Common structured failures. Codes are strings because clients switch on
// them; the message is for humans and may change.
var (
	errUnauthenticated   = apiErr(http.StatusUnauthorized, "UNAUTHENTICATED", "Sign in first.")
	errForbidden         = apiErr(http.StatusForbidden, "FORBIDDEN", "You may not do that.")
	errOutletNotFound    = apiErr(http.StatusNotFound, "OUTLET_NOT_FOUND", "Outlet not found.")
	errOutletNotAssigned = apiErr(http.StatusForbidden, "OUTLET_NOT_ASSIGNED", "You are not assigned to this outlet.")
	errGPSRequired       = apiErr(http.StatusBadRequest, "GPS_REQUIRED", "A fresh GPS fix is required.")
	errPhotoRequired     = apiErr(http.StatusBadRequest, "PHOTO_REQUIRED", "A live photo is required.")
	errPhotoInvalid      = apiErr(http.StatusBadRequest, "PHOTO_INVALID_FORMAT", "The uploaded photo is not a valid JPEG, PNG or WebP image of at least 200x200 pixels.")
	errPhotoTooLarge     = apiErr(http.StatusRequestEntityTooLarge, "PHOTO_TOO_LARGE", "The photo is larger than 500 KB.")
	errShiftClosed       = apiErr(http.StatusUnprocessableEntity, "SHIFT_WINDOW_CLOSED", "The shift window is closed.")
	errAlreadyIn         = apiErr(http.StatusConflict, "ALREADY_CHECKED_IN", "Already checked in today.")
	errAlreadyOut        = apiErr(http.StatusConflict, "ALREADY_CHECKED_OUT", "Already checked out today.")
	errCheckInRequired   = apiErr(http.StatusUnprocessableEntity, "CHECK_IN_REQUIRED", "A check-in is required before checking out.")
	errPhotoExpired      = apiErr(http.StatusGone, "PHOTO_EXPIRED", "The photo has expired and was deleted.")
	errNotFound          = apiErr(http.StatusNotFound, "NOT_FOUND", "Not found.")
)
