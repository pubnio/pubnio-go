package pubnio

import "encoding/json"

// Nullable is an optional field that can also be sent as JSON null. The zero
// value leaves the field out of the request. Some(v) sends v and Null sends
// null. A decoded response sets Set for any field that was present, and Null
// for a present null.
type Nullable[T any] struct {
	// Value is the decoded or assigned value; it is the zero T when Null.
	Value T
	// Set reports that the field was present, or is to be sent.
	Set bool
	// Null reports that the field is, or is to be sent as, JSON null.
	Null bool
}

// Some returns a Nullable that sends v.
func Some[T any](v T) Nullable[T] {
	return Nullable[T]{Value: v, Set: true}
}

// Null returns a Nullable that sends JSON null, for example to clear a
// post's schedule.
func Null[T any]() Nullable[T] {
	return Nullable[T]{Set: true, Null: true}
}

// IsZero reports that the field is left out; encoding/json uses it for omitzero.
func (n Nullable[T]) IsZero() bool {
	return !n.Set
}

// MarshalJSON encodes null or the value.
func (n Nullable[T]) MarshalJSON() ([]byte, error) {
	if n.Null {
		return []byte("null"), nil
	}
	return json.Marshal(n.Value)
}

// UnmarshalJSON decodes null or a value.
func (n *Nullable[T]) UnmarshalJSON(data []byte) error {
	n.Set = true
	if string(data) == "null" {
		n.Null = true
		var zero T
		n.Value = zero
		return nil
	}
	n.Null = false
	return json.Unmarshal(data, &n.Value)
}

// Ptr returns a pointer to v, for optional fields: pubnio.Ptr("text").
func Ptr[T any](v T) *T {
	return &v
}
