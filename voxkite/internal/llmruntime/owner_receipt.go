package llmruntime

import (
	"errors"
	"io"
)

var errDarwinOwnerCleanupReceipt = errors.New("invalid Darwin owner cleanup receipt")

// ReadDarwinOwnerCleanupReceipt verifies a single cleanup receipt followed by EOF.
// The caller must bound the wait using a read deadline or by closing the reader.
// It does not close the reader.
func ReadDarwinOwnerCleanupReceipt(r io.Reader) error {
	var data [2]byte
	count, emptyReads := 0, 0
	for {
		n, err := r.Read(data[count:])
		if n < 0 || n > len(data)-count {
			return errDarwinOwnerCleanupReceipt
		}
		count += n
		if count == len(data) || (count > 0 && data[0] != 1) {
			return errDarwinOwnerCleanupReceipt
		}
		if err != nil {
			if err == io.EOF && count == 1 {
				return nil
			}
			return errDarwinOwnerCleanupReceipt
		}
		if n == 0 {
			emptyReads++
			if emptyReads >= 100 {
				return errDarwinOwnerCleanupReceipt
			}
		} else {
			emptyReads = 0
		}
	}
}

// WriteDarwinOwnerCleanupReceipt writes the fixed cleanup receipt.
// The caller must bound the wait, for example with a write deadline.
// It does not close the writer.
func WriteDarwinOwnerCleanupReceipt(w io.Writer) error {
	return WriteOwnerTrackingMarker(w, OwnerTrackingCleaned)
}

// The private generation stream uses one-byte atomic pipe writes. It starts
// with a Worker registration, then records each owner before and after cleanup.
const (
	OwnerTrackingEnv     = "VOXKITE_PRIVATE_OWNER_TRACKING"
	OwnerTrackingFD      = 3
	OwnerTrackingCleaned = 1
	OwnerTrackingStarted = 2
	OwnerTrackingWorker  = 3
)

// WriteOwnerTrackingMarker sends a marker on the private generation pipe.
func WriteOwnerTrackingMarker(w io.Writer, marker byte) error {
	n, err := w.Write([]byte{marker})
	if err != nil || n != 1 {
		return errDarwinOwnerCleanupReceipt
	}
	return nil
}
