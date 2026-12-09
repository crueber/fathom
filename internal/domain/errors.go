package domain

import "errors"

// ErrTimeout indicates an operation or database query exceeded its configured deadline.
var ErrTimeout = errors.New("operation timed out")
