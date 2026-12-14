package workerhost

import (
	"errors"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// wrapInternal wraps err into an internal error of the contract.
func wrapInternal(err error, format string, args ...any) error {
	return speech.WrapError(speech.CodeInternal, err, format, args...)
}

// joinErrors joins the problems of a cleanup path into one error.
//
// A nil result means that every step of the cleanup succeeded.
func joinErrors(problems []error) error {
	if len(problems) == 0 {
		return nil
	}
	return errors.Join(problems...)
}
