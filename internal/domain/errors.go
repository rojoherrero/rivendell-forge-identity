package domain

import (
	"errors"
	"fmt"
)

var (
	ErrNotFound     = errors.New("not found")
	ErrConflict     = errors.New("conflict")
	ErrUnauthorized = errors.New("unauthorized")
	ErrForbidden    = errors.New("forbidden")
	ErrValidation   = errors.New("validation error")
	ErrLastSteward  = fmt.Errorf("%w: cannot remove or deactivate the last active steward", ErrConflict)
)

// ValidationError wraps ErrValidation with a caller-safe message.
type ValidationError struct {
	Message string
}

func (e ValidationError) Error() string {
	return e.Message
}

func (e ValidationError) Unwrap() error {
	return ErrValidation
}

func NewValidationError(msg string) error {
	return ValidationError{Message: msg}
}
