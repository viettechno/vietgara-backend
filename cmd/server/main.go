// Command server boots the VietGara backend as a single Modular Monolith
// binary (ADR-001, Phase 1): every module runs in one process, sharing one
// gRPC server, but each module's internal package structure already
// respects service boundaries so modules can be extracted into standalone
// services later without a rewrite.
//
// The browser-facing REST/JSON API (API Specification) is served by
// grpc-gateway from the same gRPC services, through an in-memory
// connection, so every REST call passes the same interceptors.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
	// Garages keep an IANA time zone (FR-TEN-05) that documents, numbering
	// and reports follow; the runtime image has no zone database, so the
	// binary carries its own.
	_ "time/tzdata"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"github.com/redis/go-redis/v9"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/reflection"
	"google.golang.org/grpc/test/bufconn"

	billingv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/billing/v1"
	bookingv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/booking/v1"
	cataloguev1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/catalogue/v1"
	customerv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/customer/v1"
	customerportalv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/customerportal/v1"
	documentv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/document/v1"
	filev1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/file/v1"
	identityv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/identity/v1"
	inventoryv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/inventory/v1"
	licensev1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/license/v1"
	notificationv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/notification/v1"
	platformv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/platform/v1"
	quotev1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/quote/v1"
	receivablev1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/receivable/v1"
	repairorderv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/repairorder/v1"
	reportingv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/reporting/v1"
	supplierv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/supplier/v1"
	supportv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/support/v1"
	technicianv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/technician/v1"
	tenantv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/tenant/v1"
	"github.com/viettechno/vietgara-proto/openapi"

	appdb "github.com/viettechno/vietgara-backend/db"
	billingHandler "github.com/viettechno/vietgara-backend/internal/billing/handler"
	billingRepository "github.com/viettechno/vietgara-backend/internal/billing/repository"
	bookingHandler "github.com/viettechno/vietgara-backend/internal/booking/handler"
	bookingRepository "github.com/viettechno/vietgara-backend/internal/booking/repository"
	bookingUsecase "github.com/viettechno/vietgara-backend/internal/booking/usecase"
	catalogueHandler "github.com/viettechno/vietgara-backend/internal/catalogue/handler"
	catalogueRepository "github.com/viettechno/vietgara-backend/internal/catalogue/repository"
	contactHandler "github.com/viettechno/vietgara-backend/internal/contactrequest/handler"
	contactRepository "github.com/viettechno/vietgara-backend/internal/contactrequest/repository"
	contactUsecase "github.com/viettechno/vietgara-backend/internal/contactrequest/usecase"
	customerHandler "github.com/viettechno/vietgara-backend/internal/customer/handler"
	customerRepository "github.com/viettechno/vietgara-backend/internal/customer/repository"
	customerUsecase "github.com/viettechno/vietgara-backend/internal/customer/usecase"
	customerportalHandler "github.com/viettechno/vietgara-backend/internal/customerportal/handler"
	dataimportHandler "github.com/viettechno/vietgara-backend/internal/dataimport/handler"
	dataRequestHandler "github.com/viettechno/vietgara-backend/internal/datarequest/handler"
	documentHandler "github.com/viettechno/vietgara-backend/internal/document/handler"
	fileHandler "github.com/viettechno/vietgara-backend/internal/file/handler"
	identityHandler "github.com/viettechno/vietgara-backend/internal/identity/handler"
	identityRepo "github.com/viettechno/vietgara-backend/internal/identity/repository"
	identityUsecase "github.com/viettechno/vietgara-backend/internal/identity/usecase"
	inventoryHandler "github.com/viettechno/vietgara-backend/internal/inventory/handler"
	licenseHandler "github.com/viettechno/vietgara-backend/internal/license/handler"
	licenseUsecase "github.com/viettechno/vietgara-backend/internal/license/usecase"
	"github.com/viettechno/vietgara-backend/internal/middleware"
	notificationHandler "github.com/viettechno/vietgara-backend/internal/notification/handler"
	"github.com/viettechno/vietgara-backend/internal/platform/apidocs"
	"github.com/viettechno/vietgara-backend/internal/platform/audit"
	"github.com/viettechno/vietgara-backend/internal/platform/auth"
	platformdb "github.com/viettechno/vietgara-backend/internal/platform/db"
	"github.com/viettechno/vietgara-backend/internal/platform/googleid"
	"github.com/viettechno/vietgara-backend/internal/platform/httpapi"
	"github.com/viettechno/vietgara-backend/internal/platform/idempotency"
	"github.com/viettechno/vietgara-backend/internal/platform/kafka"
	"github.com/viettechno/vietgara-backend/internal/platform/mail"
	"github.com/viettechno/vietgara-backend/internal/platform/observability"
	"github.com/viettechno/vietgara-backend/internal/platform/outbox"
	"github.com/viettechno/vietgara-backend/internal/platform/storage"
	"github.com/viettechno/vietgara-backend/internal/platform/tracing"
	platformStaffHandler "github.com/viettechno/vietgara-backend/internal/platformstaff/handler"
	staffRepository "github.com/viettechno/vietgara-backend/internal/platformstaff/repository"
	"github.com/viettechno/vietgara-backend/internal/printagent/protocol"
	quoteHandler "github.com/viettechno/vietgara-backend/internal/quote/handler"
	receivableHandler "github.com/viettechno/vietgara-backend/internal/receivable/handler"
	receivableUsecase "github.com/viettechno/vietgara-backend/internal/receivable/usecase"
	repairorderHandler "github.com/viettechno/vietgara-backend/internal/repairorder/handler"
	reportingHandler "github.com/viettechno/vietgara-backend/internal/reporting/handler"
	supplierHandler "github.com/viettechno/vietgara-backend/internal/supplier/handler"
	supplierRepository "github.com/viettechno/vietgara-backend/internal/supplier/repository"
	supplierUsecase "github.com/viettechno/vietgara-backend/internal/supplier/usecase"
	supportHandler "github.com/viettechno/vietgara-backend/internal/support/handler"
	technicianHandler "github.com/viettechno/vietgara-backend/internal/technician/handler"
	tenantHandler "github.com/viettechno/vietgara-backend/internal/tenant/handler"
	tenantRepo "github.com/viettechno/vietgara-backend/internal/tenant/repository"
	tenantUsecase "github.com/viettechno/vietgara-backend/internal/tenant/usecase"
)

const (
	defaultMigrationsPath = "file://db/migrations"
	readinessTimeout      = 2 * time.Second
)

func main() {
	// Structured logs for the central log store (NFR-OB-03).
	slog.SetDefault(observability.NewLogger(os.Stderr, slog.LevelInfo))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)

	if err := run(ctx); err != nil {
		stop()
		slog.Error("server exited with error", "error", err)
		os.Exit(1)
	}

	stop()
}

func run(ctx context.Context) error {
	dsn := mustEnv("DATABASE_URL")

	if err := runMigrations(envOr("MIGRATION_DATABASE_URL", dsn)); err != nil {
		return err
	}

	connPool, err := platformdb.NewPgxPool(ctx, dsn)
	if err != nil {
		return err
	}

	pool := platformdb.NewPool(ctx, connPool)
	defer pool.Close()

	app, err := build(ctx, pool)
	if err != nil {
		return err
	}
	defer app.close()

	for _, worker := range app.workers {
		go worker(ctx)
	}

	return serve(ctx, app)
}

func runMigrations(dsn string) error {
	if !envBool("RUN_MIGRATIONS", true) {
		return nil
	}

	if err := appdb.RunMigrations(dsn, envOr("MIGRATIONS_PATH", defaultMigrationsPath)); err != nil {
		return err
	}

	// Local/CI convenience: create the non-superuser login the backend
	// connects as (staging/production users come from Terraform).
	if user := envOr("APP_DB_USER", ""); user != "" {
		return appdb.EnsureAppLogin(dsn, user, mustEnv("APP_DB_PASSWORD"))
	}

	return nil
}

// worker is a background loop that runs until ctx is cancelled.
type worker func(ctx context.Context)

type application struct {
	grpcServer    *grpc.Server
	httpServer    *http.Server
	agentHub      *documentHandler.AgentHub
	metricsServer *http.Server
	metrics       *observability.Metrics
	workers       []worker
	closers       []func()
}

func (a *application) close() {
	for _, c := range a.closers {
		c()
	}
}

const (
	// maxMessageBytes is the largest gRPC message: an Excel import of 5 MB.
	maxMessageBytes = 8 << 20
	// maxJSONBodyBytes is the request body limit of every REST route: the
	// 4 MiB the gRPC default allowed, as base64 in JSON. Imports are the one
	// exception (maxImportBodyBytes), so the raised gRPC limit cannot be used
	// to make the server buffer large anonymous requests.
	maxJSONBodyBytes = 6 << 20
	// maxImportBodyBytes holds a 5 MB workbook as base64 in JSON.
	maxImportBodyBytes = 7<<20 + 512<<10
)

// bodyLimit is the largest request body a REST route accepts.
func bodyLimit(r *http.Request) int64 {
	if strings.Contains(r.URL.Path, "/imports/") {
		return maxImportBodyBytes
	}

	return maxJSONBodyBytes
}

//nolint:funlen // the composition root wires every module in one place
func build(ctx context.Context, pool *platformdb.Pool) (*application, error) {
	app := &application{metrics: observability.NewMetrics()}

	app.metrics.Register(observability.NewPoolCollector(pool.Stat))
	app.metrics.Register(observability.NewOutboxCollector(func(ctx context.Context) (outbox.Backlog, error) {
		return outbox.ReadBacklog(ctx, pool)
	}))

	// Distributed tracing (NFR-OB-01): without OTEL_EXPORTER_OTLP_ENDPOINT,
	// spans are still created (every request still carries a trace id to
	// log) but are not exported anywhere.
	shutdownTracing, err := tracing.Init(ctx, "vietgara-backend", envOr("OTEL_EXPORTER_OTLP_ENDPOINT", ""))
	if err != nil {
		return nil, err
	}

	app.closers = append(app.closers, func() { _ = shutdownTracing(context.Background()) })

	tx := platformdb.NewTxManager(pool)
	signingKey := mustSigningKey("JWT_SIGNING_KEY")
	issuer := auth.NewTokenIssuer(signingKey,
		envDuration("JWT_ACCESS_TTL", 20*time.Minute), envDuration("JWT_REFRESH_TTL", 30*24*time.Hour))
	events := outbox.NewEventPublisher(pool)
	auditLog := audit.NewLogger(pool)

	redisClient, err := newRedis(ctx)
	if err != nil {
		return nil, err
	}

	if redisClient != nil {
		app.closers = append(app.closers, func() { _ = redisClient.Close() })
	}

	mailFrom := mail.From{Email: envOr("MAIL_FROM_ADDRESS", "no-reply@vietgara.vn"), Name: envOr("MAIL_FROM_NAME", "VietGara")}

	mailer, err := mail.New(mail.Config{
		Provider:         envOr("MAIL_PROVIDER", "smtp"),
		From:             mailFrom,
		SMTPHost:         envOr("SMTP_HOST", "localhost"),
		SMTPPort:         envInt("SMTP_PORT", 1025),
		SMTPUsername:     envOr("SMTP_USERNAME", ""),
		SMTPPassword:     envOr("SMTP_PASSWORD", ""),
		MailjetAPIKey:    envOr("MAILJET_API_KEY", ""),
		MailjetSecretKey: envOr("MAILJET_SECRET_KEY", ""),
	})
	if err != nil {
		return nil, err
	}

	testUserDomain, mailer, err := testUsersFromEnv(mailer, mailFrom)
	if err != nil {
		return nil, err
	}

	files, err := storage.New(ctx, storage.Config{
		Backend:       envOr("STORAGE_BACKEND", "local"),
		LocalDir:      envOr("STORAGE_LOCAL_DIR", "./.data/uploads"),
		PublicBaseURL: envOr("STORAGE_PUBLIC_BASE_URL", ""),
		Bucket:        envOr("STORAGE_GCS_BUCKET", ""),
		PrivateBucket: envOr("STORAGE_GCS_PRIVATE_BUCKET", ""),
		SigningKey:    []byte(envOr("STORAGE_SIGNING_KEY", "")),
	})
	if err != nil {
		return nil, err
	}

	// Identity & Access
	users := identityRepo.NewPostgresUserRepository(pool)

	var sessions interface {
		identityUsecase.SessionStore
		identityUsecase.OTPStore
	} = identityRepo.NewMemoryStore()

	if redisClient != nil {
		sessions = identityRepo.NewRedisStore(redisClient)
	} else {
		slog.Warn("REDIS_ADDR is not set: sessions, OTPs and the entitlement cache live in memory (single instance only)")
	}

	staffRepo := staffRepository.NewPostgres(pool)

	identityOpts, err := identityOptions(pool, auditLog, staffRepo)
	if err != nil {
		return nil, err
	}

	identityOpts = append(identityOpts, identityUsecase.WithOTPSecret(signingKey))

	identityUC := identityUsecase.NewIdentityUseCase(users, sessions, sessions, mailer, events, tx, issuer, identityOpts...)
	if err := identityUC.GrantPlatformAdmins(ctx, envList("PLATFORM_ADMIN_EMAILS")); err != nil {
		return nil, err
	}

	identitySrv := identityHandler.NewServer(identityUC, int64(issuer.AccessTTL().Seconds()), identityHandler.GoogleOAuthConfig{
		ClientID:      envOr("GOOGLE_CLIENT_ID", ""),
		ClientSecret:  envOr("GOOGLE_CLIENT_SECRET", ""),
		AuthEndpoint:  envOr("GOOGLE_AUTH_ENDPOINT", "https://accounts.google.com/o/oauth2/v2/auth"),
		TokenEndpoint: envOr("GOOGLE_TOKEN_ENDPOINT", "https://oauth2.googleapis.com/token"),
		UserInfoURL:   envOr("GOOGLE_USERINFO_URL", "https://openidconnect.googleapis.com/v1/userinfo"),
		AppBaseURL:    appBaseURL(),
	}).WithGoogleIDTokenVerifier(googleid.NewVerifier(envList("GOOGLE_MOBILE_CLIENT_IDS"),
		googleid.WithCertsURL(envOr("GOOGLE_CERTS_URL", googleid.DefaultCertsURL))))

	// Tenant/Garage Management
	garages := tenantRepo.NewPostgresGarageRepository(pool)
	accessReader := tenantRepo.NewPostgresAccessReader(pool)
	fileEntityChecks := &fileEntities{}
	fileModule := buildFiles(pool, files, garages, catalogueRepository.NewPostgresRepository(pool), fileEntityChecks)
	license := buildLicense(pool, tx, redisClient, events, auditLog, accessReader, garages, fileModule.uc)

	// File registry (Release 5.0): the garage logo and every later upload.

	tenantUC := tenantUsecase.NewTenantUseCase(tenantUsecase.Deps{
		Garages:     garages,
		Staff:       tenantRepo.NewPostgresStaffRepository(pool),
		Roles:       tenantRepo.NewPostgresRoleRepository(pool),
		Groups:      tenantRepo.NewPostgresGroupRepository(pool),
		Invitations: tenantRepo.NewPostgresInvitationRepository(pool),
		Access:      accessReader,
		Usage:       accessReader,
		Limits:      limitChecker{entitlements: license.entitlements},
		Users:       userDirectory{users: users},
		Logos:       tenantLogos{files: fileModule.uc, store: files},
		Mailer:      mailer,
		Events:      events,
		Audit:       auditLog,
		Tx:          tx,
		AppBaseURL:  appBaseURL(),
	})
	tenantSrv := tenantHandler.NewServer(tenantUC)
	platformStaff := buildPlatformStaff(staffRepo, auditLog, mailer, users)
	support := buildSupport(pool, tx, platformStaff.repo, auditLog, mailer)

	// Catalogue (Release 6.0): parts, units, categories and part images. What
	// refers to a part or a unit is filled in once Inventory, Quote and
	// Repair Order are built, since they convert quantities through it.
	catalogueRefs := &catalogueUsage{}
	catalogue := buildCatalogue(pool, fileModule, catalogueRefs)
	fileEntityChecks.parts = catalogue.uc
	quantities := partQuantities{uc: catalogue.uc}

	// Customer & Vehicle
	customerRepo := customerRepository.NewPostgresCustomerRepository(pool)
	vehicleRepo := customerRepository.NewPostgresVehicleRepository(pool)

	// Tax profiles (FR-CUS-07): quotes and settlements resolve who they are
	// billed to through them, and they in turn ask the two modules whether a
	// document was billed to a profile (filled in below).
	profileUsage := &taxProfileUsage{}
	taxProfileUC := customerUsecase.NewTaxProfileUseCase(
		customerRepository.NewPostgresTaxProfileRepository(pool), customerRepo, profileUsage,
	)

	// Repair Order (Release 1.3): the Kanban board, plus the
	// draft-creation-from-quote use case Quote depends on (FR-QUO-04).
	repairOrderIssueState := &repairOrderIssues{}
	repairOrder := buildRepairOrder(pool, events, garages, license.entitlements, repairOrderVehicles{vehicles: vehicleRepo}, quantities,
		repairOrderIssueState)

	// Quote & Pricing (Release 1.2)
	quoteNotifications := &quoteNotifier{}
	quote := buildQuote(pool, tx, events, quoteNotifications, garages, license.entitlements, customerRepo, vehicleRepo, repairOrder.uc,
		quoteBillingParties{profiles: taxProfileUC}, quantities, quoteJobs{jobs: catalogue.uc})

	// Inventory (Release 7.0): stock on hand, goods receipts with average
	// cost, part suppliers and the repair order stock issues kept by the
	// repair_order.* consumers (FR-INV-02/06/07/19/20).
	supplierRepo := supplierRepository.NewPostgresRepository(pool)
	inventory := buildInventory(pool, events, inventoryParts{partQuantities: quantities},
		inventoryGarages{garages: garages}, inventoryDirectory{suppliers: supplierRepo, users: users}, auditLog, license.entitlements)
	license.payments.SetStockCounts(stockCountAdvisor{garages: accessReader, tx: tx, inventory: inventory.uc})

	bookingRepo := bookingRepository.NewPostgresRepository(pool)
	catalogueRefs.inventory, catalogueRefs.quotes, catalogueRefs.repairOrders = inventory.repo, quote.quotes, repairOrder.repo
	catalogueRefs.bookings = bookingRepo
	repairOrderIssueState.inventory = inventory.uc

	supplierUC := supplierUsecase.NewUseCase(supplierRepo, supplierUsage{inventory: inventory.repo})
	supplierSrv := supplierHandler.NewServer(supplierUC)

	// Data Import (Release 7.2): Excel templates, preview and confirm for
	// parts, goods receipts and stock counts (FR-INV-14). It writes through
	// the Catalogue and Inventory use cases, so imported rows obey exactly
	// the same rules as the screens.
	dataImport := buildDataImport(pool, catalogue.uc, inventory.uc, supplierRepo, auditLog)

	usage := customerUsage{quotes: quote.quotes, repairOrders: repairOrder.uc, bookings: bookingRepo}
	history := vehicleHistory{
		quotes: quote.quotes, repairOrders: repairOrder.uc, settlements: billingRepository.NewPostgresRepository(pool),
	}
	vehicleUC := customerUsecase.NewVehicleUseCase(
		vehicleRepo, customerRepo, history, usage,
		customerUsecase.WithAuditor(auditLog),
	)
	customerUC := customerUsecase.NewCustomerUseCase(customerRepo, vehicleRepo, usage,
		customerUsecase.WithUserDirectory(linkUsers{identity: identityUC}), customerUsecase.WithAuditor(auditLog),
		customerUsecase.WithEvents(events), customerUsecase.WithTaxProfiles(customerRepository.NewPostgresTaxProfileRepository(pool)))
	customerSrv := customerHandler.NewServer(customerUC, vehicleUC)

	customerLinks := buildCustomerLinks(pool, customerRepo, identityUC, garages, auditLog)
	customerLinkSrv := customerHandler.NewLinkServer(customerLinks)

	taxProfileSrv := customerHandler.NewTaxProfileServer(taxProfileUC)

	// Billing & Settlement (Release 1.4): settlements from a closed
	// repair order, recorded payments.
	billing := buildBilling(pool, events, garages, users, license.entitlements, repairOrder.uc, auditLog,
		billingBillingParties{profiles: taxProfileUC})
	profileUsage.quotes, profileUsage.settlements = quote.quotes, billing.settlements

	// Document/Print (Release 1.4): quote, repair order and settlement
	// receipt PDFs, the stock movement report as Excel.
	reporting := buildReporting(billing.settlements, garages, repairOrder.repo, inventory.repo, users, catalogue.repo)

	document := buildDocument(pool, tx, quote.quotes, repairOrder.uc, billing.uc, inventory.uc, reporting.uc, garages, files, catalogue.uc)

	// Reporting (Release 1.5): revenue by period (FR-RPT-01), reusing
	// Billing & Settlement's own repository -- no tables of its own.

	// Notification (Release 1.5): the e-mail channel only (FR-NOT-04) --
	// registration confirmation and license renewal reminders. No RPCs of
	// its own; every e-mail is triggered by an event consumer (wireEvents).
	dataRequest := buildDataRequest(pool, garageTransactor{tx: tx}, mailer, customerUC, customerRepo, users, garages, signingKey)
	notification := buildNotification(pool, tx, mailer, users, customerRepo, repairOrder.uc, customerUC, garages, document.uc, license.entitlements, signingKey)
	quoteNotifications.uc = notification.uc
	inventory.uc.SetOrderMailer(inventoryOrderMailer{uc: notification.uc})

	// Receivables (Release 11.0): what customers owe, with its reminders and
	// reconciliation (FR-REC-01, 03, 04).
	receivable := buildReceivable(pool, tx, billing.uc, repairOrder.uc, customerRepo, garages, notification.uc, supplierRepo, users, auditLog, license.entitlements)
	document.uc.WithReceivables(documentReceivables{uc: receivable.uc}).WithPayables(documentPayables{uc: receivable.payables})

	// Booking (Release 14.0): booking settings and holidays, the slots computed
	// from them and the staff side of bookings (FR-BKG-01, 02, 05).
	booking := buildBooking(bookingDeps{
		repo: bookingRepo, quotes: quote, repairOrders: repairOrder, garages: garages, accessReader: accessReader,
		customers: customerUC, customerRepo: customerRepo,
		vehicles: vehicleUC, catalogue: catalogue.uc, files: fileModule.uc, licenses: license.enforcement,
		notification: notification.uc, otps: sessions, redis: redisClient, events: events, audit: auditLog,
		tx: garageTransactor{tx: tx}, signingKey: signingKey,
	})
	fileEntityChecks.bookings = booking.uc
	notification.uc.Bookings = bookingNotices{uc: booking.uc}

	// Mobile BFFs (Phase 2): the Technician App's work list (Release 2.2)
	// and the Customer App's vehicles and history (Release 2.4).
	technicianSrv := buildTechnician(tx, tenantUC, repairOrder.uc)
	customerPortalSrv := buildCustomerPortal(tx, identityUC, customerRepo, vehicleUC, history, garages, customerLinks)

	// Events: Kafka when brokers are configured, otherwise in-process.
	if err := wireEvents(app, pool, tx, tenantUC, inventory, repairOrder, notification, receivable, booking); err != nil {
		return nil, err
	}

	app.workers = append(app.workers, func(ctx context.Context) {
		dataRequest.publicCase.Schedule(ctx, envDuration("DATA_REQUEST_PURGE_INTERVAL", time.Hour))
	})

	// Unverified bookings are deleted an hour after their hold ended (LLD 12.5, D3).
	app.workers = append(app.workers, func(ctx context.Context) {
		booking.public.SchedulePurge(ctx, envDuration("BOOKING_PURGE_JOB_INTERVAL", bookingUsecase.DefaultPurgeInterval))
	})

	// Booking reminders go out 24 hours before the slot (FR-BKG-06, D27); the
	// blackbox stack shortens the interval.
	app.workers = append(app.workers, func(ctx context.Context) {
		booking.reminder.Schedule(ctx, envDuration("BOOKING_REMINDER_JOB_INTERVAL", bookingUsecase.DefaultReminderInterval))
	})

	app.workers = append(app.workers, func(ctx context.Context) {
		receivable.uc.Schedule(ctx, envDuration("RECEIVABLE_REMINDER_JOB_INTERVAL", receivableUsecase.DefaultReminderInterval))
	})

	app.workers = append(app.workers, func(ctx context.Context) {
		license.expiryJob.Schedule(ctx, envDuration("LICENSE_EXPIRY_JOB_INTERVAL", licenseUsecase.DefaultExpiryJobInterval))
	})

	if !testUserDomain.IsZero() {
		purge := identityUsecase.NewTestUserPurgeJob(users, testUserDomain,
			envDuration("TEST_USERS_RETENTION", identityUsecase.DefaultTestUserRetention))

		app.workers = append(app.workers, func(ctx context.Context) {
			purge.Schedule(ctx, identityUsecase.DefaultTestUserPurgeInterval)
		})
	}

	// Idempotency-Key replay for creations with financial impact (API
	// Specification Section 1.1); expired keys are purged hourly.
	idempotencyKeys := idempotency.NewStore(pool)

	app.workers = append(app.workers, func(ctx context.Context) {
		scheduleIdempotencyPurge(ctx, idempotencyKeys)
	})

	// The contact requests of the website, for platform staff (G-34); they
	// are deleted 12 months after they were sent, checked daily (CS-05).
	contactAdmin := contactUsecase.NewAdmin(contactRepository.NewPostgresRepository(pool), auditLog)

	app.workers = append(app.workers, func(ctx context.Context) {
		contactAdmin.SchedulePurge(ctx, contactPurgeInterval)
	})

	// gRPC server with the request pipeline of internal/middleware.
	policies := apiPolicies()
	app.grpcServer = grpc.NewServer(
		grpc.StatsHandler(otelgrpc.NewServerHandler()), // one span per request (NFR-OB-01)
		grpc.MaxRecvMsgSize(maxMessageBytes),           // Excel imports are uploaded as one message (Release 7.2)
		grpc.ChainUnaryInterceptor(
			app.metrics.Observe(),
			middleware.Auth(issuer, policies),
			middleware.EmailVerified(),
			middleware.Garage(tx, accessReader, platformStaff.repo, license.enforcement, support.uc),
			middleware.Idempotency(idempotencyKeys),
		),
	)

	identityv1.RegisterAuthServiceServer(app.grpcServer, identitySrv)
	identityv1.RegisterUserServiceServer(app.grpcServer, identitySrv)
	identityv1.RegisterMfaServiceServer(app.grpcServer, identitySrv)
	platformv1.RegisterPlatformStaffServiceServer(app.grpcServer, platformStaff.server)
	platformv1.RegisterPlatformAccessServiceServer(app.grpcServer, platformStaff.server)
	platformv1.RegisterContactRequestServiceServer(app.grpcServer, contactHandler.NewAdminServer(contactAdmin))
	supportv1.RegisterSupportServiceServer(app.grpcServer, support.server)
	supportv1.RegisterGarageSupportServiceServer(app.grpcServer, support.server)
	tenantv1.RegisterGarageServiceServer(app.grpcServer, tenantSrv)
	tenantv1.RegisterStaffServiceServer(app.grpcServer, tenantSrv)
	tenantv1.RegisterInvitationServiceServer(app.grpcServer, tenantSrv)
	tenantv1.RegisterRoleServiceServer(app.grpcServer, tenantSrv)
	tenantv1.RegisterStaffGroupServiceServer(app.grpcServer, tenantSrv)
	licensev1.RegisterLicenseServiceServer(app.grpcServer, license.server)
	licensev1.RegisterLicenseAdminServiceServer(app.grpcServer, license.server)
	customerv1.RegisterCustomerServiceServer(app.grpcServer, customerSrv)
	customerv1.RegisterVehicleServiceServer(app.grpcServer, customerSrv)
	customerv1.RegisterCustomerLinkServiceServer(app.grpcServer, customerLinkSrv)
	customerv1.RegisterCustomerTaxProfileServiceServer(app.grpcServer, taxProfileSrv)
	customerv1.RegisterDataRequestServiceServer(app.grpcServer, dataRequest.staff)
	customerv1.RegisterPublicDataRequestServiceServer(app.grpcServer, dataRequest.public)
	supplierv1.RegisterSupplierServiceServer(app.grpcServer, supplierSrv)
	filev1.RegisterFileServiceServer(app.grpcServer, fileModule.server)
	cataloguev1.RegisterCatalogueServiceServer(app.grpcServer, catalogue.server)
	cataloguev1.RegisterJobServiceServer(app.grpcServer, catalogue.jobs)
	quotev1.RegisterQuoteServiceServer(app.grpcServer, quote.server)
	quotev1.RegisterPublicQuoteServiceServer(app.grpcServer, quote.server)
	repairorderv1.RegisterRepairOrderServiceServer(app.grpcServer, repairOrder.server)
	inventoryv1.RegisterInventoryServiceServer(app.grpcServer, inventory.server)
	inventoryv1.RegisterPurchaseOrderServiceServer(app.grpcServer, inventoryHandler.NewPurchaseOrderServer(inventory.uc))
	inventoryv1.RegisterImportServiceServer(app.grpcServer, dataImport.server)
	billingv1.RegisterSettlementServiceServer(app.grpcServer, billing.server)
	documentv1.RegisterDocumentServiceServer(app.grpcServer, document.server)
	documentv1.RegisterPrintAgentServiceServer(app.grpcServer, document.agents)
	reportingv1.RegisterReportingServiceServer(app.grpcServer, reporting.server)
	platformv1.RegisterPlatformStatsServiceServer(app.grpcServer, buildPlatformStats(pool, testUserDomain.String()))
	notificationv1.RegisterNotificationServiceServer(app.grpcServer, notification.server)
	receivablev1.RegisterReceivableServiceServer(app.grpcServer, receivable.server)
	receivablev1.RegisterPayableServiceServer(app.grpcServer, receivable.payablesServer)
	bookingv1.RegisterBookingSettingsServiceServer(app.grpcServer, booking.settings)
	bookingv1.RegisterBookingServiceServer(app.grpcServer, booking.server)
	bookingv1.RegisterBayServiceServer(app.grpcServer, booking.bays)
	bookingv1.RegisterPublicBookingServiceServer(app.grpcServer, booking.pages)
	bookingv1.RegisterBookingOwnerServiceServer(app.grpcServer, booking.owner)
	technicianv1.RegisterTechnicianServiceServer(app.grpcServer, technicianSrv)
	customerportalv1.RegisterCustomerPortalServiceServer(app.grpcServer, customerPortalSrv)
	reflection.Register(app.grpcServer)

	mux, err := buildGateway(ctx, app, pool, identitySrv, notification, booking, buildContactRequests(pool, mailer, signingKey), files)
	if err != nil {
		return nil, err
	}

	// The print agents' WebSocket (Release 13.1) is served beside the
	// gateway, outside its body limit and response wrappers: it is
	// authenticated by the agent's key, not by a user's token.
	root := http.NewServeMux()
	root.Handle("GET "+protocol.ConnectPath, document.hub)
	root.Handle("/", httpapi.NoStore(httpapi.NoContentForDelete(httpapi.LimitBody(mux, bodyLimit))))

	app.agentHub = document.hub
	app.httpServer = &http.Server{Handler: root, ReadHeaderTimeout: 5 * time.Second}

	return app, nil
}

// wireEvents connects the outbox relay to Kafka (or the in-process
// dispatcher) and subscribes the module consumers.
func wireEvents(
	app *application, pool *platformdb.Pool, tx *platformdb.TxManager, tenantUC *tenantUsecase.TenantUseCase,
	inventory *inventoryModule, repairOrder *repairOrderModule, notification *notificationModule,
	receivable *receivableModule, booking *bookingModule,
) error {
	processor := outbox.NewProcessor(pool, tx)
	relayOpts := []outbox.RelayOption{outbox.WithInterval(envDuration("OUTBOX_RELAY_INTERVAL", outbox.DefaultRelayInterval))}

	brokers := envList("KAFKA_BROKERS")
	if len(brokers) == 0 {
		slog.Warn("KAFKA_BROKERS is not set: events are delivered in-process")

		dispatcher := outbox.NewDispatcher()
		tenantHandler.Subscribe(dispatcher, processor, tenantUC)
		inventoryHandler.Subscribe(dispatcher, processor, inventory.uc)
		repairorderHandler.Subscribe(dispatcher, processor, repairOrder.uc)
		notificationHandler.Subscribe(dispatcher, processor, notification.uc)
		receivableHandler.Subscribe(dispatcher, processor, receivable.uc)
		receivableHandler.SubscribePayables(dispatcher, processor, receivable.payables)
		bookingHandler.Subscribe(dispatcher, processor, booking.uc)
		app.workers = append(app.workers, outbox.NewRelay(pool, tx, dispatcher, relayOpts...).Run)

		return nil
	}

	prefix := envOr("KAFKA_TOPIC_PREFIX", kafka.DefaultTopicPrefix)

	producer, err := kafka.NewProducer(brokers, prefix)
	if err != nil {
		return err
	}

	app.closers = append(app.closers, producer.Close)

	consumer := kafka.NewConsumer(brokers, envOr("KAFKA_CONSUMER_GROUP", "vietgara-backend"), prefix)
	tenantHandler.Subscribe(consumer, processor, tenantUC)
	inventoryHandler.Subscribe(consumer, processor, inventory.uc)
	repairorderHandler.Subscribe(consumer, processor, repairOrder.uc)
	notificationHandler.Subscribe(consumer, processor, notification.uc)
	receivableHandler.Subscribe(consumer, processor, receivable.uc)
	receivableHandler.SubscribePayables(consumer, processor, receivable.payables)
	bookingHandler.Subscribe(consumer, processor, booking.uc)

	app.metrics.Register(observability.NewConsumerLagCollector(consumer.Lag))

	app.workers = append(app.workers,
		outbox.NewRelay(pool, tx, producer, relayOpts...).Run,
		func(ctx context.Context) {
			if err := consumer.Run(ctx); err != nil {
				slog.Error("kafka consumer stopped", "error", err)
			}
		},
	)

	return nil
}

// buildGateway serves the REST API from the gRPC server over an in-memory
// connection, plus the plain HTTP routes (Google OAuth, local files, API
// docs).
// apiPolicies is what every RPC of the API requires from its caller, merged
// from the modules (middleware.Auth rejects any method missing from it).
func apiPolicies() middleware.Policies {
	return middleware.Merge(
		identityHandler.Policies(), platformStaffHandler.Policies(), supportHandler.Policies(), tenantHandler.Policies(), licenseHandler.Policies(), customerHandler.Policies(),
		customerHandler.LinkPolicies(), customerHandler.TaxProfilePolicies(), dataRequestHandler.Policies(), dataRequestHandler.PublicPolicies(),
		quoteHandler.Policies(), repairorderHandler.Policies(), inventoryHandler.Policies(), inventoryHandler.PurchaseOrderPolicies(), billingHandler.Policies(),
		documentHandler.Policies(), reportingHandler.Policies(), reportingHandler.PlatformStatsPolicies(), supplierHandler.Policies(), fileHandler.Policies(), catalogueHandler.Policies(), catalogueHandler.JobPolicies(),
		technicianHandler.Policies(), customerportalHandler.Policies(), dataimportHandler.Policies(), notificationHandler.Policies(), receivableHandler.Policies(), receivableHandler.PayablePolicies(),
		bookingHandler.SettingsPolicies(), bookingHandler.Policies(), bookingHandler.BayPolicies(), bookingHandler.PublicPolicies(), bookingHandler.OwnerPolicies(),
		contactHandler.Policies(),
	)
}

func buildGateway(
	ctx context.Context, app *application, pool *platformdb.Pool, identitySrv *identityHandler.Server, notification *notificationModule,
	booking *bookingModule, contact *contactHandler.Server, files storage.Store,
) (*runtime.ServeMux, error) {
	listener := bufconn.Listen(1 << 20)

	go func() {
		if err := app.grpcServer.Serve(listener); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			slog.Error("in-memory gRPC listener stopped", "error", err)
		}
	}()

	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		return nil, fmt.Errorf("gateway connection: %w", err)
	}

	app.closers = append(app.closers, func() { _ = conn.Close() })

	mux := httpapi.NewMux()

	for _, register := range []func(context.Context, *runtime.ServeMux, *grpc.ClientConn) error{
		identityv1.RegisterAuthServiceHandler, identityv1.RegisterUserServiceHandler, identityv1.RegisterMfaServiceHandler,
		tenantv1.RegisterGarageServiceHandler, tenantv1.RegisterStaffServiceHandler,
		tenantv1.RegisterInvitationServiceHandler, tenantv1.RegisterRoleServiceHandler,
		tenantv1.RegisterStaffGroupServiceHandler,
		licensev1.RegisterLicenseServiceHandler, licensev1.RegisterLicenseAdminServiceHandler,
		platformv1.RegisterPlatformStaffServiceHandler, platformv1.RegisterPlatformAccessServiceHandler, platformv1.RegisterContactRequestServiceHandler,
		platformv1.RegisterPlatformStatsServiceHandler,
		supportv1.RegisterSupportServiceHandler, supportv1.RegisterGarageSupportServiceHandler,
		customerv1.RegisterCustomerServiceHandler, customerv1.RegisterVehicleServiceHandler,
		customerv1.RegisterCustomerLinkServiceHandler, customerv1.RegisterCustomerTaxProfileServiceHandler,
		customerv1.RegisterDataRequestServiceHandler, customerv1.RegisterPublicDataRequestServiceHandler,
		supplierv1.RegisterSupplierServiceHandler, filev1.RegisterFileServiceHandler,
		cataloguev1.RegisterCatalogueServiceHandler, cataloguev1.RegisterJobServiceHandler,
		quotev1.RegisterQuoteServiceHandler, quotev1.RegisterPublicQuoteServiceHandler,
		repairorderv1.RegisterRepairOrderServiceHandler, inventoryv1.RegisterInventoryServiceHandler, inventoryv1.RegisterPurchaseOrderServiceHandler,
		inventoryv1.RegisterImportServiceHandler,
		billingv1.RegisterSettlementServiceHandler, documentv1.RegisterDocumentServiceHandler, documentv1.RegisterPrintAgentServiceHandler,
		reportingv1.RegisterReportingServiceHandler, notificationv1.RegisterNotificationServiceHandler, receivablev1.RegisterReceivableServiceHandler, receivablev1.RegisterPayableServiceHandler,
		bookingv1.RegisterBookingSettingsServiceHandler, bookingv1.RegisterBookingServiceHandler, bookingv1.RegisterBayServiceHandler,
		bookingv1.RegisterPublicBookingServiceHandler, bookingv1.RegisterBookingOwnerServiceHandler,
		technicianv1.RegisterTechnicianServiceHandler, customerportalv1.RegisterCustomerPortalServiceHandler,
	} {
		if err := register(ctx, mux, conn); err != nil {
			return nil, err
		}
	}

	if err := identitySrv.RegisterHTTPRoutes(mux); err != nil {
		return nil, err
	}

	if err := registerPublicRoutes(mux, notification, booking, contact); err != nil {
		return nil, err
	}

	if envBool("API_DOCS_ENABLED", false) {
		if err := apidocs.Register(mux, openapi.Spec); err != nil {
			return nil, err
		}
	}

	if local, ok := files.(*storage.LocalStore); ok {
		serveFiles := local.Handler()

		if err := mux.HandlePath(http.MethodGet, storage.DefaultLocalBaseURL+"/{path=**}", func(w http.ResponseWriter, r *http.Request, _ map[string]string) {
			serveFiles.ServeHTTP(w, r)
		}); err != nil {
			return nil, err
		}
	}

	if err := registerProbes(mux, pool); err != nil {
		return nil, err
	}

	return mux, nil
}

// registerProbes adds the liveness and readiness endpoints.
func registerProbes(mux *runtime.ServeMux, pool *platformdb.Pool) error {
	if err := mux.HandlePath(http.MethodGet, "/healthz", func(w http.ResponseWriter, _ *http.Request, _ map[string]string) {
		httpapi.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	}); err != nil {
		return err
	}

	// Readiness (NFR-OB-02): the instance takes traffic only while the
	// database answers. /healthz stays a liveness check that never touches it.
	if err := mux.HandlePath(http.MethodGet, "/readyz", func(w http.ResponseWriter, r *http.Request, _ map[string]string) {
		ctx, cancel := context.WithTimeout(r.Context(), readinessTimeout)
		defer cancel()

		if err := pool.Ping(ctx); err != nil {
			slog.WarnContext(r.Context(), "readiness check failed", "error", err)
			httpapi.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable"})

			return
		}

		httpapi.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	}); err != nil {
		return err
	}

	return nil
}

func newRedis(ctx context.Context) (redis.UniversalClient, error) {
	addr := envOr("REDIS_ADDR", "")
	if addr == "" {
		return nil, nil //nolint:nilnil // no Redis configured: in-memory stores
	}

	client := redis.NewClient(&redis.Options{Addr: addr, Password: envOr("REDIS_PASSWORD", "")})
	if err := client.Ping(ctx).Err(); err != nil {
		return nil, fmt.Errorf("connect to redis at %s: %w", addr, err)
	}

	return client, nil
}

func serve(ctx context.Context, app *application) error {
	lis, err := (&net.ListenConfig{}).Listen(ctx, "tcp", ":"+envOr("GRPC_PORT", "50051"))
	if err != nil {
		return err
	}

	app.httpServer.Addr = ":" + envOr("HTTP_PORT", "8080")

	go func() {
		if err := app.httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("HTTP server exited", "error", err)
		}
	}()

	// The metrics listen on their own port, which the gateway does not
	// route and the deployment does not publish.
	metricsMux := http.NewServeMux()
	metricsMux.Handle("GET /metrics", app.metrics.Handler())

	app.metricsServer = &http.Server{Handler: metricsMux, ReadHeaderTimeout: 5 * time.Second}

	// Bound here, so a port in use stops the start instead of leaving an
	// instance that serves traffic and exports nothing.
	metricsLis, err := (&net.ListenConfig{}).Listen(ctx, "tcp", ":"+envOr("METRICS_PORT", "9090"))
	if err != nil {
		return fmt.Errorf("metrics listener: %w", err)
	}

	go func() {
		if err := app.metricsServer.Serve(metricsLis); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("metrics server exited", "error", err)
		}
	}()

	go func() {
		<-ctx.Done()
		slog.Info("shutting down")

		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()

		// Shutdown does not close the hijacked WebSockets of the print agents.
		app.agentHub.Close()

		if err := app.httpServer.Shutdown(shutdownCtx); err != nil {
			slog.Error("HTTP server shutdown failed", "error", err)
		}

		if err := app.metricsServer.Shutdown(shutdownCtx); err != nil {
			slog.Error("metrics server shutdown failed", "error", err)
		}

		app.grpcServer.GracefulStop()
	}()

	slog.Info("VietGara backend listening", "grpc", lis.Addr().String(), "http", app.httpServer.Addr)

	return app.grpcServer.Serve(lis)
}
