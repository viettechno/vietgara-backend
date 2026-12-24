package phone_test

import (
	"strings"
	"testing"

	"github.com/viettechno/vietgara-backend/pkg/phone"
)

// FuzzNormalize checks that any input either fails or gives an E.164 number
// that normalizes to itself.
func FuzzNormalize(f *testing.F) {
	for _, s := range []string{"0901234567", "+84 90 123 4567", "84901234567", "(090) 123.4567", "+1 415 555 0100", "", "+", "0", "84"} {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, raw string) {
		got, err := phone.Normalize(raw)
		if err != nil {
			return
		}

		if !strings.HasPrefix(got, "+") || strings.Trim(got[1:], "0123456789") != "" || len(got) < 9 || len(got) > 16 {
			t.Fatalf("Normalize(%q) = %q, not E.164", raw, got)
		}

		again, err := phone.Normalize(got)
		if err != nil || again != got {
			t.Fatalf("Normalize(%q) = %q, %v; want %q", got, again, err, got)
		}
	})
}
