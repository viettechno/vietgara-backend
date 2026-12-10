// Package env selects the deployment the blackbox suite runs against and
// reads its endpoints from the environment. The scenarios are the same on
// every target. Scenarios that sign up users need the target's test
// inbox (a Mailpit receiving the e-mail of EmailDomain, see the backend's
// TEST_USERS_*) and skip without one; the ones that need a stub only
// the stubbed stack has (Google) use RequireStubbed.
package env

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
)

var (
	errBlackboxAPIURLRequired = errors.New("BLACKBOX_API_URL is required for target")
	errUnknownBlackboxTarget  = errors.New("unknown BLACKBOX_TARGET")
)

// Target is a deployment the suite can run against.
type Target string

// Targets.
const (
	// Stubbed is the local stack in testing/blackbox/compose.yml: the real
	// backend image behind Kong, real Postgres, Redis and Kafka, and stubs
	// for every third-party service (Mailpit for e-mail, google-stub for
	// Google sign-in).
	Stubbed Target = "stubbed"
	// Staging is the shared staging deployment, with real third parties;
	// only its test users' e-mail goes to a Mailpit.
	Staging Target = "staging"
)

// Config is the resolved environment.
type Config struct {
	Target Target
	// APIURL is the public entry point (Kong); the API is under /api/v1.
	APIURL string

	// EmailDomain is the domain of every user the suite signs up: the
	// target's TEST_USERS_EMAIL_DOMAIN, whose e-mail lands in MailpitURL
	// and whose users are purged after a day.
	EmailDomain string
	// MailpitURL is the test inbox's API; credentials, if any, go in the
	// URL (https://user:pass@host). Empty: scenarios that sign up skip.
	MailpitURL string
	// GoogleStubURL is set on the stubbed target only.
	GoogleStubURL string
	// GoogleClientID is the audience the stubbed backend accepts mobile
	// Google ID tokens for (GOOGLE_MOBILE_CLIENT_IDS).
	GoogleClientID string
	// TestdataDir contains the YAML files from the pinned shared dataset.
	TestdataDir string
	// DatabaseURL is the schema owner's connection string on the stubbed
	// target only. Scenarios that must move stored dates forward (the
	// documented SQL helpers H1 to H4: period end, grace end, expiring
	// soon, invitation expiry) use it as setup, never for assertions.
	DatabaseURL string
	// Slow enables scenarios that wait for real time to pass (2 and 10
	// minute expiries): BLACKBOX_SLOW=1.
	Slow bool

	// OwnerEmail and OwnerPassword sign in a pre-provisioned, verified
	// user for the read-only checks when there is no test inbox.
	OwnerEmail    string
	OwnerPassword string
	// AdminEmail and AdminPassword sign in a pre-provisioned platform
	// admin for targets without a test inbox.
	AdminEmail    string
	AdminPassword string
	// ContactKey is the website's key of the contact request endpoint
	// (CONTACT_REQUEST_KEY); empty on a target that does not share it.
	ContactKey string
	// BookingManageKey is the key that signs the manage links of bookings
	// (BOOKING_MANAGE_KEY): known on the stubbed stack, where it lets a scenario
	// make the token of a booking that is not verified yet. Empty elsewhere.
	BookingManageKey string
}

var (
	once    sync.Once
	loaded  Config
	errLoad error
)

// Get returns the configuration, failing t if it is invalid.
func Get(tb testing.TB) Config {
	tb.Helper()

	once.Do(func() { loaded, errLoad = load() })

	if errLoad != nil {
		tb.Fatalf("blackbox: %v", errLoad)
	}

	return loaded
}

func load() (Config, error) {
	cfg := Config{
		Target:         Target(getenv("BLACKBOX_TARGET", string(Stubbed))),
		APIURL:         getenv("BLACKBOX_API_URL", "http://localhost:18000"),
		EmailDomain:    getenv("BLACKBOX_EMAIL_DOMAIN", "blackbox.vietgara.test"),
		MailpitURL:     getenv("BLACKBOX_MAILPIT_URL", "http://localhost:18025"),
		GoogleStubURL:  getenv("BLACKBOX_GOOGLE_STUB_URL", "http://localhost:18090"),
		GoogleClientID: getenv("BLACKBOX_GOOGLE_CLIENT_ID", "blackbox-mobile.apps.googleusercontent.com"),
		TestdataDir:    os.Getenv("BLACKBOX_TESTDATA_DIR"),
		OwnerEmail:     os.Getenv("BLACKBOX_OWNER_EMAIL"),
		OwnerPassword:  os.Getenv("BLACKBOX_OWNER_PASSWORD"),
		AdminEmail:     os.Getenv("BLACKBOX_ADMIN_EMAIL"),
		AdminPassword:  os.Getenv("BLACKBOX_ADMIN_PASSWORD"),
		Slow:           os.Getenv("BLACKBOX_SLOW") == "1",
		ContactKey:     os.Getenv("BLACKBOX_CONTACT_KEY"),
	}

	switch cfg.Target {
	case Stubbed:
		cfg.DatabaseURL = getenv("BLACKBOX_DATABASE_URL",
			"postgres://vietgara:vietgara@localhost:15432/vietgara?sslmode=disable")
		cfg.ContactKey = getenv("BLACKBOX_CONTACT_KEY", "blackbox-contact-key-0123456789abcdef")
		cfg.BookingManageKey = getenv("BLACKBOX_BOOKING_MANAGE_KEY", "blackbox-booking-manage-key-0123456789abcdef")
	case Staging:
		if os.Getenv("BLACKBOX_API_URL") == "" {
			return Config{}, fmt.Errorf("%w %q", errBlackboxAPIURLRequired, cfg.Target)
		}

		// No local defaults on staging: its inbox is configured or absent.
		cfg.MailpitURL, cfg.GoogleStubURL = os.Getenv("BLACKBOX_MAILPIT_URL"), ""
	default:
		return Config{}, fmt.Errorf("%w %q (want %q or %q)", errUnknownBlackboxTarget, cfg.Target, Stubbed, Staging)
	}

	return cfg, nil
}

// RequireStubbed skips t unless the suite runs against the stubbed stack.
// Use it for scenarios that need a stub staging does not have.
func RequireStubbed(tb testing.TB, why string) {
	tb.Helper()

	if cfg := Get(tb); cfg.Target != Stubbed {
		tb.Skipf("stubbed target only (%s); running against %s", why, cfg.Target)
	}
}

// RequireSlow skips tb unless BLACKBOX_SLOW=1: the scenario waits for a
// real-time expiry of minutes.
func RequireSlow(tb testing.TB, why string) {
	tb.Helper()

	if !Get(tb).Slow {
		tb.Skipf("slow scenario (%s): set BLACKBOX_SLOW=1 to run it", why)
	}
}

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}

	return fallback
}
