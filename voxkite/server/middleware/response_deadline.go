package middleware

import (
	"errors"
	"fmt"
	"net/http"
	"time"
)

// WriteResponseWithin writes an already prepared response within timeout. Call it
// after upload and inference have completed. A non-positive timeout disables
// deadline and flush handling.
func WriteResponseWithin(w http.ResponseWriter, timeout time.Duration, write func() error) error {
	if timeout <= 0 {
		return write()
	}
	controller := http.NewResponseController(w)
	if err := controller.SetWriteDeadline(time.Now().Add(timeout)); err != nil {
		return fmt.Errorf("set response write deadline: %w", err)
	}
	err := write()
	if err != nil {
		err = fmt.Errorf("write response: %w", err)
	} else if flushErr := controller.Flush(); flushErr != nil {
		err = fmt.Errorf("flush response: %w", flushErr)
	}
	if clearErr := controller.SetWriteDeadline(time.Time{}); clearErr != nil {
		err = errors.Join(err, fmt.Errorf("clear response write deadline: %w", clearErr))
	}
	return err
}
