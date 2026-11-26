package app

import (
	"errors"

	"github.com/ignatij/spotpilot/internal/domain"
)

// error categories for internal use — mapped to output.Category at the boundary.
type errCategory string

const (
	catValidation errCategory = "validation"
	catAuth       errCategory = "auth"
	catNotFound   errCategory = "not_found"
	catError      errCategory = "error"
)

type appError struct {
	cat errCategory
	msg string
	err error
}

func (e *appError) Error() string {
	if e.err != nil {
		if e.msg == "" {
			return e.err.Error()
		}
		return e.msg + ": " + e.err.Error()
	}
	return e.msg
}

func (e *appError) Unwrap() error { return e.err }

// Category returns the error's category string for output boundary mapping.
func (e *appError) Category() string { return string(e.cat) }

// wrapDomainError attaches an application error category to recognized domain
// sentinel errors returned by integration adapters.
func wrapDomainError(err error) error {
	if err == nil {
		return nil
	}
	var existing *appError
	if errors.As(err, &existing) {
		return err
	}
	if errors.Is(err, domain.ErrNotLoggedIn) {
		return &appError{cat: catAuth, err: err}
	}
	if errors.Is(err, domain.ErrNotFound) {
		return &appError{cat: catNotFound, err: err}
	}
	return err
}
