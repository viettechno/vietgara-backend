package email_test

import (
	"strings"
	"testing"

	"github.com/viettechno/vietgara-backend/pkg/email"
)

// FuzzNormalize checks that an accepted address is lower-case, bounded, and
// normalizes to itself.
func FuzzNormalize(f *testing.F) {
	for _, s := range []string{"An@Mail.VN", "  a@b.c ", "Name <a@b.c>", "a@b", "@b.c", "a@@b.c", "\"a b\"@b.c", ""} {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, raw string) {
		got, err := email.Normalize(raw)
		if err != nil {
			return
		}

		if got != strings.ToLower(got) || len(got) > email.MaxLen || !strings.Contains(got, "@") {
			t.Fatalf("Normalize(%q) = %q", raw, got)
		}

		again, err := email.Normalize(got)
		if err != nil || again != got {
			t.Fatalf("Normalize(%q) = %q, %v; want %q", got, again, err, got)
		}
	})
}
