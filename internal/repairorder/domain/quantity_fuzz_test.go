package domain_test

import (
	"strconv"
	"testing"

	"github.com/viettechno/vietgara-backend/internal/repairorder/domain"
)

// FuzzParseQuantity checks that an accepted quantity is positive and that
// writing it back with three decimals parses to the same value.
func FuzzParseQuantity(f *testing.F) {
	for _, s := range []string{"1", "1.5", "0.001", " 2.25 ", "0", "-1", "1e3", "99999999999999999999", ".5", "1."} {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, raw string) {
		got, err := domain.ParseQuantity(raw)
		if err != nil {
			return
		}

		if got <= 0 {
			t.Fatalf("ParseQuantity(%q) = %d, not positive", raw, got)
		}

		back := strconv.FormatInt(got/domain.QuantityScale, 10) + "." + leftPad(strconv.FormatInt(got%domain.QuantityScale, 10))

		again, err := domain.ParseQuantity(back)
		if err != nil || again != got {
			t.Fatalf("ParseQuantity(%q) = %d, %v; want %d", back, again, err, got)
		}
	})
}

func leftPad(s string) string {
	for len(s) < 3 {
		s = "0" + s
	}

	return s
}
