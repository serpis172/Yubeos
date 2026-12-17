// Package api wires the HTTP surface of yubeosd: routing, middleware and handlers.
package api

import (
	"context"
	"encoding/json"
	"io/fs"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/serpis172/Yubeos/internal/access"
	"github.com/serpis172/Yubeos/internal/addons"
	"github.com/serpis172/Yubeos/internal/audit"
	"github.com/serpis172/Yubeos/internal/auth"
	"github.com/serpis172/Yubeos/internal/backup"
	"github.com/serpis172/Yubeos/internal/clock"
	"github.com/serpis172/Yubeos/internal/config"
	"github.com/serpis172/Yubeos/internal/db"
	"github.com/serpis172/Yubeos/internal/events"
	"github.com/serpis172/Yubeos/internal/files"
	"github.com/serpis172/Yubeos/internal/health"
	"github.com/serpis172/Yubeos/internal/identity"
	"github.com/serpis172/Yubeos/internal/jobs"
	"github.com/serpis172/Yubeos/internal/journal"
	"github.com/serpis172/Yubeos/internal/metrics"
	"github.com/serpis172/Yubeos/internal/netx"
	"github.com/serpis172/Yubeos/internal/prefs"
	"github.com/serpis172/Yubeos/internal/problem"
	"github.com/serpis172/Yubeos/internal/repopapers"
	"github.com/serpis172/Yubeos/internal/shares"
	"github.com/serpis172/Yubeos/internal/storage"
	"github.com/serpis172/Yubeos/internal/terminal"
	"github.com/serpis172/Yubeos/internal/vms"
)

// Options are the dependencies of the API server.
type Options struct {
	Config config.Config
	Log    *slog.Logger
	Clock  clock.Clock
	Demo   bool
	UI     fs.FS            // embedded web build; may be empty
	Auth   *auth.Service    // nil: every authenticated route answers 401 (no login configured)
	Net    *netx.Classifier // client IP / origin classification (default: no trusted proxies)
	// Metrics is the in-memory 1 h store the dashboard reads (nil: /metrics/* and /ws/metrics answer 503).
	Metrics *metrics.Store
	// Rollup answers history ranges beyond the ring from per-minute rows in SQLite (nil: ring only).
	Rollup *metrics.Rollup
	// Prefs persists per-user interface preferences (nil: in memory, lost on restart).
	Prefs prefs.Store
	// Addons lists installed add-ons (nil: empty list).
	Addons addons.Service
	// Terminal owns browser terminal sessions (nil: /terminal/* answer 404).
	Terminal *terminal.Manager
	// Tokens authenticates long-lived API bearer tokens (nil: bearer authentication unavailable).
	Tokens *auth.Tokens
	// Files serves the configured file roots (nil: /files/* answer 503).
	Files *files.Service
	// Access is the Yubeos access model the File Explorer consults (nil: /access/* answer 503 and only files.roots
	// groups decide), docs/modules/access.md.
	Access *access.Policy
	// Accounts is the Yubeos account store (/users/* and the session's Linux mapping; nil: no account management).
	Accounts identity.AccountStore
	// LinuxUsers creates the Linux account behind a Yubeos account (Settings → Access). It calls yubeos-userd, the
	// dedicated root account service; nil means the page can only map an existing account (docs/modules/access.md §6).
	LinuxUsers identity.LinuxUsers
	// Audit receives the access-management events (nil: they are only logged).
	Audit *audit.Log
	// Storage serves the Disk Manager (nil: /storage/* answer 503).
	Storage *storage.Service
	// Shares serves SMB/NFS sharing (nil: /shares/* answer 503).
	Shares *shares.Service
	// AddonsCatalog and AddonsMgr implement the Phase 7 catalogue and lifecycle (nil: install/remove unavailable).
	AddonsCatalog *addons.CatalogClient
	AddonsMgr     *addons.Manager
	// AddonsStore is the CasaOS-format app store (nil: /addons/store answers an empty list).
	AddonsStore *addons.Store
	// AddonLogs reads the container log of an installed add-on (nil: 503).
	AddonLogs addons.LogSource
	// RepoPapers serves the ranked repo/paper lists (nil: /repopapers/* answer 503).
	RepoPapers *repopapers.Service
	// VMs serves the Virtual Machines section (nil: /vms/* answer 503).
	VMs *vms.Service
	// Sleep implements the global login cool-down delay (nil: time.Sleep; tests inject a no-op).
	Sleep func(time.Duration)
	// LockdownFile is the flag file shared with `yubeosctl lockdown` ("" disables the switch).
	LockdownFile string
	// HostFacts overrides host probing (tests). Default: real probing, cached for factsTTL.
	HostFacts func() hostFacts
	// DB is the daemon database, used by GET /system/export (nil: the export answers 503).
	DB *db.DB
	// ConfigPath is the configuration file the export archives ("" : only the database).
	ConfigPath string
	// StateDir is where a queued restore is written (POST /system/restore; "" disables the route).
	StateDir string
	// LatestSchema is the newest migration this binary knows, used to refuse a newer archive (0 disables the route).
	LatestSchema int
	// Jobs is the registry of long-running work (/jobs, snapshot policy apply); nil answers 503.
	Jobs *jobs.Service
	// Backups runs the scheduled state export and POST /backups (nil: the route answers 503).
	Backups *backup.Scheduler
	// Alerts owns the health inbox (nil: /alerts/* answer 503), docs/ROADMAP.md Item 5.
	Alerts *health.Service
	// AlertsCollect reads the current pool/disk state for POST /alerts/check (nil: the check answers 503).
	AlertsCollect func(context.Context) ([]health.Observation, error)
	// Logs reads the recent lines of one Yubeos unit (nil: /system/logs answers 503), docs/ROADMAP.md Item 12.
	Logs journal.Reader
	// Events is the bus behind GET /ws/events (nil: the route answers 503), docs/ROADMAP.md A-20.
	Events *events.Hub
}

// testContractHook is set only by contract_test.go: it wraps every handler built by New so the whole API test suite
// validates its JSON responses against api/openapi.yaml.
var testContractHook func(http.Handler) http.Handler

// Server holds shared state for handlers.
type Server struct {
	opts  Options
	start time.Time
	cls   *netx.Classifier

	ld       *lockdown
	ws       wsLimiter
	memPrefs *prefs.Mem
	idem     *idempotencyStore

	// Serial consoles opened by POST /vms/{name}/console, waiting for their WebSocket (vm_console.go).
	vmConsMu sync.Mutex
	vmCons   map[string]*vmConsoleEntry

	factsMu  sync.Mutex
	facts    hostFacts
	factsAt  time.Time
	factsSet bool

	cdMu     sync.Mutex
	cdLogged time.Time
}

// factsTTL bounds how often the host is probed (exec.LookPath x N, /etc/os-release, kernel) per process.
const factsTTL = 30 * time.Second

// New returns the fully wired http.Handler.
func New(o Options) http.Handler {
	if o.Log == nil {
		o.Log = slog.Default()
	}
	if o.Clock == nil {
		o.Clock = clock.Real{}
	}
	if o.Net == nil {
		o.Net = &netx.Classifier{}
	}
	s := &Server{opts: o, start: o.Clock.Now(), cls: o.Net, ld: &lockdown{path: o.LockdownFile}, memPrefs: &prefs.Mem{}, idem: newIdempotencyStore()}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.healthz)
	mux.Handle("GET /api/v1/system/info", s.require(RoleUser, s.systemInfo))
	s.registerAuthRoutes(mux)
	s.registerTokenRoutes(mux)
	s.registerUserRoutes(mux)
	s.registerFactorRoutes(mux)
	s.registerMetricsRoutes(mux)
	s.registerPrefsRoutes(mux)
	s.registerFileRoutes(mux)
	s.registerAccessRoutes(mux)
	s.registerStorageRoutes(mux)
	s.registerDatasetRoutes(mux)
	s.registerShareRoutes(mux)
	s.registerRepoPapersRoutes(mux)
	s.registerTerminalRoutes(mux)
	s.registerVMRoutes(mux)
	s.registerAuditRoutes(mux)
	s.registerAlertRoutes(mux)
	s.registerLogRoutes(mux)
	s.registerBackupRoutes(mux)
	s.registerRestoreRoutes(mux)
	s.registerJobRoutes(mux)
	s.registerBackupRunRoutes(mux)
	s.registerEvents(mux)
	mux.Handle("GET /api/v1/addons", s.require(RoleUser, s.addonsList))
	s.registerAddonLifecycleRoutes(mux)
	s.registerAddonStoreRoutes(mux)
	// Anything else under /api/ or /ws/ is a JSON 404, never the SPA shell.
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) { problem.NotFound(w, r) })
	mux.HandleFunc("/ws/", func(w http.ResponseWriter, r *http.Request) { problem.NotFound(w, r) })
	mux.Handle("/", spa(o.UI))

	var handler http.Handler = chain(mux,
		requestID,
		accessLog(o.Log),
		recoverer(o.Log),
		securityHeaders,
		accessGuard(o.Net),
		lockdownGuard(s.ld, o.Net),
		hsts(o.Config.Server.Exposure == "remote"),
		hostGuard(o.Config.Server.AllowedHosts),
		limitBody,
		gzipMW,
		etagMiddleware,
		s.idem.middleware,
	)
	if testContractHook != nil {
		handler = testContractHook(handler)
	}
	return handler
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) healthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) systemInfo(w http.ResponseWriter, _ *http.Request) {
	now := s.opts.Clock.Now()
	writeJSON(w, http.StatusOK, buildSystemInfo(s.opts.Demo, s.cachedFacts(now), now, s.start))
}

// cachedFacts returns host facts, probing at most once per factsTTL.
func (s *Server) cachedFacts(now time.Time) hostFacts {
	s.factsMu.Lock()
	defer s.factsMu.Unlock()
	if s.factsSet && now.Sub(s.factsAt) < factsTTL {
		return s.facts
	}
	probe := s.opts.HostFacts
	if probe == nil {
		probe = func() hostFacts { return readHostFacts(s.opts.Demo) }
	}
	s.facts, s.factsAt, s.factsSet = probe(), now, true
	return s.facts
}
