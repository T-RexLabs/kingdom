package provider

import "errors"

// Model discovery errors let callers classify failures without losing the
// underlying adapter diagnostics.
var (
	ErrInvalidConfiguration = errors.New("invalid provider configuration")
	ErrInvalidResponse      = errors.New("invalid provider response")
)
