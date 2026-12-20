package main

import (
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	"github.com/viettechno/vietgara-backend/internal/platform/access"
	"github.com/viettechno/vietgara-backend/internal/platform/feature"
)

// publicMethods is the complete list of RPCs that need no access token. It is
// the attack surface of an anonymous caller (the gateway rate-limits these
// routes, kong/kong.yml): adding to it is a security decision that a review
// must see in this diff. The OAuth redirect of Google sign-in is plain HTTP
// and is not an RPC.
var publicMethods = []string{
	// The public booking page (Release 14.1, FR-BKG-04, 08, 10, 11): the first
	// unauthenticated write path for customers. Creating a booking holds a slot
	// for 15 minutes only, sends a code to the visitor's own address, and is
	// throttled per address at the gateway (20 a minute), per garage and address
	// in Redis with a Turnstile captcha, and per e-mail by the limits of open
	// bookings; the booking stays unverified (and is deleted) until the code is
	// entered; the manage token is an HMAC of the booking id and travels in the
	// body. The design is reviewed in LLD 12.6.
	"/vietgara.booking.v1.PublicBookingService/GetPublicBookingPage",
	"/vietgara.booking.v1.PublicBookingService/ListPublicSlots",
	"/vietgara.booking.v1.PublicBookingService/CreatePublicBooking",
	"/vietgara.booking.v1.PublicBookingService/ResendBookingCode",
	"/vietgara.booking.v1.PublicBookingService/VerifyPublicBooking",
	"/vietgara.booking.v1.PublicBookingService/GetPublicBooking",
	// Release 14.2: the customer moves or cancels a booking with the manage token,
	// before the cancellation window closes; the same 20 a minute per address as
	// the other writes (route public_booking_limit), and the token is the HMAC
	// above.
	"/vietgara.booking.v1.PublicBookingService/ReschedulePublicBooking",
	"/vietgara.booking.v1.PublicBookingService/CancelPublicBooking",
	"/vietgara.booking.v1.PublicBookingService/GetPublicBookingOwnerPage",
	// The request page for people without the app (Release 11.1, FR-CUS-05): it
	// answers the same for any address, e-mails the link only to that address and
	// is throttled per address and per source; the design is reviewed in LLD 11.3.
	"/vietgara.customer.v1.PublicDataRequestService/SubmitPublicDataRequest",
	"/vietgara.customer.v1.PublicDataRequestService/ConfirmPublicDataRequest",
	// The print agent's pairing (Release 13.1, FR-DOC-08): the credential is a
	// single-use code of 8 characters from 31 (about 8.5e11), valid 15 minutes
	// and stored hashed; the route is under /api/v1/public, so the gateway
	// limits it per address (30 a minute, 300 an hour). Reviewed in LLD 7.9.
	"/vietgara.document.v1.PrintAgentService/PairPrintAgent",
	"/vietgara.identity.v1.AuthService/Login",
	"/vietgara.identity.v1.AuthService/RefreshToken",
	"/vietgara.identity.v1.AuthService/Logout",
	"/vietgara.identity.v1.AuthService/Register",
	"/vietgara.identity.v1.AuthService/RequestPasswordReset",
	"/vietgara.identity.v1.AuthService/ResetPassword",
	"/vietgara.identity.v1.AuthService/SignInWithGoogleIdToken",
	"/vietgara.identity.v1.AuthService/VerifyMfaChallenge",
	"/vietgara.identity.v1.AuthService/VerifyPasswordResetOtp",
	"/vietgara.quote.v1.PublicQuoteService/DecidePublicQuote",
	"/vietgara.quote.v1.PublicQuoteService/GetPublicQuote",
}

// notImplemented are RPCs the contract declares and the backend does not serve
// yet. They have no policy on purpose, so the gateway of the application
// answers NO_POLICY (403) instead of reaching the unimplemented handler. Give
// the method a policy when you implement it, and remove it from here.
var notImplemented = map[string]string{}

// TestEveryRPCDeclaresItsAuthorization is the automated part of the
// authorization review (Security Architecture 3): every method of every
// service the binary links has a policy (middleware.Auth already rejects the
// others at run time, so a miss is a dead endpoint, not an open one), no
// policy outlives its method, and the anonymous surface is the list above.
func TestEveryRPCDeclaresItsAuthorization(t *testing.T) {
	t.Parallel()

	policies := apiPolicies()

	var methods []string

	protoregistry.GlobalFiles.RangeFiles(func(file protoreflect.FileDescriptor) bool {
		if !strings.HasPrefix(string(file.Package()), "vietgara.") {
			return true
		}

		for i := range file.Services().Len() {
			service := file.Services().Get(i)

			for j := range service.Methods().Len() {
				methods = append(methods, "/"+string(service.FullName())+"/"+string(service.Methods().Get(j).Name()))
			}
		}

		return true
	})

	require.NotEmpty(t, methods, "the generated services are linked into the binary")

	var public []string

	for _, method := range methods {
		policy, ok := policies[method]
		if _, pending := notImplemented[method]; pending {
			assert.False(t, ok, "%s is implemented now: remove it from notImplemented", method)

			continue
		}

		if !assert.True(t, ok, "%s has no policy", method) {
			continue
		}

		if policy.Public {
			public = append(public, method)
			assert.Nil(t, policy.Garage, "%s is public and garage-scoped at once", method)
			assert.Empty(t, policy.Platform, "%s is public and platform-only at once", method)
		}

		if policy.Garage != nil {
			assert.Empty(t, policy.Platform, "%s is garage-scoped and platform-only at once", method)
		}

		if policy.Garage != nil || policy.Public {
			assert.True(t, policy.Feature == feature.Core || policy.Feature.IsValid(),
				"%s declares no plan feature: use feature.Core, or a catalogue feature (middleware.InFeature)", method)
		} else {
			assert.Empty(t, policy.Feature, "%s is a user or platform RPC: plan features gate garage-scoped and public RPCs only", method)
		}

		if policy.Idempotent {
			assert.NotNil(t, policy.Garage, "%s requires an Idempotency-Key but is not garage-scoped", method)
		}
	}

	known := map[string]bool{}
	for _, method := range methods {
		known[method] = true
	}

	for method := range policies {
		assert.True(t, known[method], "%s has a policy but no such method is linked", method)
	}

	sort.Strings(public)

	want := append([]string(nil), publicMethods...)
	sort.Strings(want)

	assert.Equal(t, want, public, "the anonymous surface changed: update publicMethods after a security review")
}

// reservedPlatformPermissions are catalogue permissions that no RPC checks
// yet, because the screens they are named for do not exist: staff can be
// given them in a role, and they open nothing until then. Give the permission
// to its RPC when it is built, and remove it from here.
var reservedPlatformPermissions = map[string]string{
	string(access.PlatformStatsRead): "platform statistics dashboard (Phase 3 admin dashboards)",
	string(access.PlatformUserRead):  "platform user directory (Phase 3 admin dashboards)",
}

// TestEveryPlatformPermissionGuardsSomething keeps the platform permission
// catalogue honest: each permission is the policy of at least one RPC, or is
// listed above as reserved, and a reserved one is not checked anywhere.
func TestEveryPlatformPermissionGuardsSomething(t *testing.T) {
	t.Parallel()

	guarded := map[string]bool{}

	for _, policy := range apiPolicies() {
		if policy.Platform != "" {
			guarded[string(policy.Platform)] = true
		}
	}

	for _, entry := range access.PlatformCatalog {
		name := string(entry.Permission)
		reason, reserved := reservedPlatformPermissions[name]

		if reserved {
			assert.False(t, guarded[name], "%s is checked by an RPC: remove it from reservedPlatformPermissions (%s)", name, reason)

			continue
		}

		assert.True(t, guarded[name], "%s guards no RPC: give it to the RPC it is meant for, or list it in reservedPlatformPermissions", name)
	}
}

// featureRPCs is, per catalogue feature, what a plan that excludes it loses
// (Release 12.1): a whole service ("Service/*") or single RPCs of a mixed one;
// every other RPC is core. Like publicMethods, it makes moving an RPC between
// core and a feature show up in a review. The import types that need
// inventory are checked by the import use case, not listed here.
var featureRPCs = map[feature.Feature][]string{
	feature.Inventory: {
		"/vietgara.document.v1.DocumentService/ExportGoodsReceiptPdf",
		"/vietgara.document.v1.DocumentService/ExportPurchaseOrderPdf",
		"/vietgara.document.v1.DocumentService/ExportPurchasesExcel",
		"/vietgara.document.v1.DocumentService/ExportStockCountExcel",
		"/vietgara.document.v1.DocumentService/ExportStockIssuePdf",
		"/vietgara.document.v1.DocumentService/ExportStockMovementsExcel",
		"/vietgara.document.v1.DocumentService/ExportStockValuationExcel",
		"/vietgara.document.v1.DocumentService/PrintGoodsReceiptPdf",
		"/vietgara.document.v1.DocumentService/PrintPurchaseOrderPdf",
		"/vietgara.document.v1.DocumentService/PrintStockIssuePdf",
		"/vietgara.inventory.v1.InventoryService/*",
		"/vietgara.inventory.v1.PurchaseOrderService/*",
	},
	feature.Receivables: {
		"/vietgara.document.v1.DocumentService/ExportPaymentOutVoucherPdf",
		"/vietgara.document.v1.DocumentService/ExportReceivableReconciliationExcel",
		"/vietgara.document.v1.DocumentService/ExportReceivablesExcel",
		"/vietgara.document.v1.DocumentService/ExportSupplierPayablesExcel",
		"/vietgara.document.v1.DocumentService/PrintPaymentOutVoucherPdf",
		"/vietgara.receivable.v1.PayableService/*",
		"/vietgara.receivable.v1.ReceivableService/*",
	},
	feature.Reports: {
		"/vietgara.document.v1.DocumentService/ExportRevenueExcel",
		"/vietgara.reporting.v1.ReportingService/*",
	},
	feature.Booking: {
		"/vietgara.booking.v1.BayService/*",
		"/vietgara.booking.v1.BookingService/*",
		"/vietgara.booking.v1.BookingSettingsService/*",
	},
}

// TestEveryFeatureDeclaresItsRPCs pins which RPCs each plan feature gates.
func TestEveryFeatureDeclaresItsRPCs(t *testing.T) {
	t.Parallel()

	policies := apiPolicies()

	// The service of a method is everything before the last slash.
	service := func(method string) string { return method[:strings.LastIndex(method, "/")+1] }

	total := map[string]int{}
	byFeature := map[feature.Feature][]string{}
	gated := map[feature.Feature]map[string]int{}

	for method, policy := range policies {
		total[service(method)]++

		if policy.Feature == "" || policy.Feature == feature.Core {
			continue
		}

		byFeature[policy.Feature] = append(byFeature[policy.Feature], method)

		if gated[policy.Feature] == nil {
			gated[policy.Feature] = map[string]int{}
		}

		gated[policy.Feature][service(method)]++
	}

	for _, f := range feature.Catalogue {
		var got []string

		for _, method := range byFeature[f] {
			if gated[f][service(method)] != total[service(method)] {
				got = append(got, method)
			}
		}

		for svc, n := range gated[f] {
			if n == total[svc] {
				got = append(got, svc+"*")
			}
		}

		sort.Strings(got)

		want := append([]string(nil), featureRPCs[f]...)
		sort.Strings(want)

		assert.Equal(t, want, got, "the RPCs of the %s feature changed: update featureRPCs after review", f)
	}

	for f := range byFeature {
		assert.True(t, f.IsValid(), "%s is not in feature.Catalogue", f)
	}
}
