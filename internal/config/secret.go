package config

import "log/slog"

// Secret holds a credential. Every formatting path (fmt verbs, slog, %#v)
// prints a redacted placeholder; use Reveal to get the real value.
type Secret string

const redacted = "[REDACTED]"

// String implements fmt.Stringer.
func (Secret) String() string { return redacted }

// GoString implements fmt.GoStringer (%#v).
func (Secret) GoString() string { return redacted }

// LogValue implements slog.LogValuer.
func (Secret) LogValue() slog.Value { return slog.StringValue(redacted) }

// MarshalText keeps the value out of JSON/text encodings.
func (Secret) MarshalText() ([]byte, error) { return []byte(redacted), nil }

// Reveal returns the real value. Only use it to build an HTTP header.
func (s Secret) Reveal() string { return string(s) }
