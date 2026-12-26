// Package graphql stands for the gqlgen runtime package: the functions that
// generated code calls, with the same behaviour.
package graphql

import (
	"context"
	"errors"
)

// FieldContext holds the decoded arguments of a field.
type FieldContext struct{ Args map[string]any }

// ErrorOnPath gives nil for a nil error, else an error with the path.
func ErrorOnPath(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	return errors.Join(errors.New("path"), err)
}

// ProcessArgField decodes argument fieldName, or gives the zero value when
// the argument is absent.
func ProcessArgField[T any](ctx context.Context, rawArgs map[string]any, fieldName string,
	valueMapperFn func(ctx context.Context, value any) (T, error)) (T, error) {
	value, exists := rawArgs[fieldName]
	if !exists {
		var zeroVal T
		return zeroVal, nil
	}
	return valueMapperFn(ctx, value)
}

// CoerceList makes a list of a value.
func CoerceList(v any) []any {
	if l, ok := v.([]any); ok {
		return l
	}
	return []any{v}
}

// UnmarshalString decodes a string.
func UnmarshalString(v any) (string, error) {
	if s, ok := v.(string); ok {
		return s, nil
	}
	return "", errors.New("not a string")
}
