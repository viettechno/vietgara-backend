package domain_test

import (
	"testing"

	"github.com/viettechno/vietgara-backend/internal/customer/domain"
)

// FuzzNormalizeLicensePlate checks that an accepted plate normalizes to itself
// and keeps its key, so the same plate always finds the same vehicle.
func FuzzNormalizeLicensePlate(f *testing.F) {
	for _, s := range []string{"51f-123.45", "51F 12345", "  29a  999 99 ", "ab", "1234567890123", "", "Đ51-1234"} {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, raw string) {
		got, err := domain.NormalizeLicensePlate(raw)
		if err != nil {
			return
		}

		again, err := domain.NormalizeLicensePlate(got)
		if err != nil || again != got {
			t.Fatalf("NormalizeLicensePlate(%q) = %q, %v; want %q", got, again, err, got)
		}

		if domain.LicensePlateKey(got) != domain.LicensePlateKey(raw) {
			t.Fatalf("key of %q is %q, key of %q is %q", raw, domain.LicensePlateKey(raw), got, domain.LicensePlateKey(got))
		}
	})
}
