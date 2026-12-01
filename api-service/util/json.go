// Package util provides shared low-level utilities (JSON via sonic, typed context helpers).
package util

import (
	"bytes"
	"errors"
	"fmt"

	"github.com/bytedance/sonic"
)

var (
	ErrJSONMarshal       = errors.New("json marshal failed")
	ErrJSONUnmarshal     = errors.New("json unmarshal failed")
	ErrJSONMapDecode     = errors.New("json map decode failed")
	ErrJSONArrayDecode   = errors.New("json array decode failed")
	ErrJSONInterfaceRead = errors.New("json interface decode failed")
)

func wrapJSONError(base, cause error) error {
	return errors.Join(cause, base)
}

// ToJSONString converts a value to a JSON string, returning "" on error.
func ToJSONString(v any) string {
	str, _ := sonic.MarshalString(v) //nolint:errcheck // returns empty string on error by design
	return str
}

// MarshalToBytes marshals v to JSON bytes using sonic. Returns nil for nil input.
func MarshalToBytes(v any) ([]byte, error) {
	if v == nil {
		//nolint:nilnil // nil input returns nil bytes
		return nil, nil
	}
	data, err := sonic.Marshal(v)
	if err != nil {
		return nil, wrapJSONError(ErrJSONMarshal, fmt.Errorf("marshaling to JSON: %w", err))
	}
	return data, nil
}

// MarshalIndent marshals v to indented JSON bytes using sonic.
func MarshalIndent(v any, prefix, indent string) ([]byte, error) {
	data, err := sonic.MarshalIndent(v, prefix, indent)
	if err != nil {
		return nil, wrapJSONError(ErrJSONMarshal, fmt.Errorf("marshaling indented JSON: %w", err))
	}
	return data, nil
}

// Unmarshal decodes JSON bytes into target using sonic. Empty input is a no-op.
func Unmarshal(raw []byte, target any) error {
	if len(raw) == 0 {
		return nil
	}
	if err := sonic.Unmarshal(raw, target); err != nil {
		return wrapJSONError(ErrJSONUnmarshal, fmt.Errorf("unmarshaling JSON: %w", err))
	}
	return nil
}

// UnmarshalToMap decodes JSON bytes to a map. Returns an empty map for empty/null input.
func UnmarshalToMap(raw []byte) (map[string]any, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return map[string]any{}, nil
	}
	var obj map[string]any
	if err := sonic.Unmarshal(trimmed, &obj); err != nil {
		return nil, wrapJSONError(ErrJSONMapDecode, fmt.Errorf("unmarshaling JSON to map: %w", err))
	}
	if obj == nil {
		return map[string]any{}, nil
	}
	return obj, nil
}

// UnmarshalToInterface decodes JSON bytes into an untyped value.
func UnmarshalToInterface(raw []byte) (any, error) {
	if len(raw) == 0 {
		//nolint:nilnil // empty input returns nil interface
		return nil, nil
	}
	var v any
	if err := sonic.Unmarshal(raw, &v); err != nil {
		return nil, wrapJSONError(ErrJSONInterfaceRead, fmt.Errorf("unmarshaling JSON: %w", err))
	}
	return v, nil
}
