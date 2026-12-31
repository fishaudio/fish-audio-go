package fishaudio

import (
	"errors"
	"fmt"
	"testing"
)

// An older name is the same type as the name that replaced it: errors.As and a
// type switch match with either, also on a value built or embedded with it.
func TestErrorNames_OlderNameIsTheSameType(t *testing.T) {
	t.Run("403", func(t *testing.T) {
		err := fmt.Errorf("wrapped: %w", newAPIError(403, "", "{}", nil))
		var older *PermissionError
		var newer *PermissionDeniedError
		if !errors.As(err, &older) || !errors.As(err, &newer) || older != newer {
			t.Errorf("errors.As: older name %v, new name %v, want the same error", older, newer)
		}
		switch errors.Unwrap(err).(type) {
		case *PermissionError:
		default:
			t.Error("a type switch on the older name does not match")
		}
		type embeds struct{ *PermissionError }
		built := embeds{&PermissionError{APIError: &APIError{StatusCode: 403}}}
		if !errors.As(error(built.PermissionError), &newer) || newer.StatusCode != 403 {
			t.Error("a value built with the older name does not match the new one")
		}
	})
	t.Run("422", func(t *testing.T) {
		err := fmt.Errorf("wrapped: %w", newAPIError(422, "", "{}", nil))
		var older *ValidationError
		var newer *UnprocessableEntityError
		if !errors.As(err, &older) || !errors.As(err, &newer) || older != newer {
			t.Errorf("errors.As: older name %v, new name %v, want the same error", older, newer)
		}
		switch errors.Unwrap(err).(type) {
		case *ValidationError:
		default:
			t.Error("a type switch on the older name does not match")
		}
		if !errors.As(error(&ValidationError{APIError: &APIError{StatusCode: 422}}), &newer) || newer.StatusCode != 422 {
			t.Error("a value built with the older name does not match the new one")
		}
	})
}
