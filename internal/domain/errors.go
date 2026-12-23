// Package domain defines pure Go domain types, validation primitives, and sentinel errors.
package domain

import "errors"

var (
	// ErrUnauthorized indicates missing or invalid authentication credentials.
	ErrUnauthorized = errors.New("unauthorized")
	// ErrForbidden indicates an authenticated caller lacks permission for an action.
	ErrForbidden = errors.New("forbidden")
	// ErrNotFound indicates a requested resource does not exist.
	ErrNotFound = errors.New("not found")
	// ErrInvalidInput indicates malformed or out-of-range user input.
	ErrInvalidInput = errors.New("invalid input")
	// ErrRateLimited indicates a caller exceeded an allowed request rate.
	ErrRateLimited = errors.New("rate limited")
	// ErrConflict indicates a state conflict such as duplicate unique records.
	ErrConflict = errors.New("conflict")
)
