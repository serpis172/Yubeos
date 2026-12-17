// Command yubeosd is the Yubeos API daemon: HTTPS REST/WebSocket server with the embedded web UI.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"golang.org/x/crypto/acme/autocert"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/serpis172/Yubeos/internal/access"
	"github.com/serpis172/Yubeos/internal/addons"
	"github.com/serpis172/Yubeos/internal/api"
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
	"github.com/serpis172/Yubeos/internal/priv"
	"github.com/serpis172/Yubeos/internal/repopapers"
	"github.com/serpis172/Yubeos/internal/shares"
	"github.com/serpis172/Yubeos/internal/storage"
	"github.com/serpis172/Yubeos/internal/terminal"
	"github.com/serpis172/Yubeos/internal/tlsutil"
	"github.com/serpis172/Yubeos/internal/version"
	"github.com/serpis172/Yubeos/internal/vms"
	"github.com/serpis172/Yubeos/web"
)

const demoListen = "127.0.0.1:8443"

func main() { os.Exit(run(os.Args[1:], os.Environ())) }

func run(args []string, environ []string) int {
	fs := flag.NewFlagSet("yubeosd", flag.ContinueOnError)
	var (
		cfgPath    = fs.String("config", "", "path to config file (JSON); empty = defaults + environment")
		demo       = fs.Bool("demo", false, "run with mock hardware and NO authentication; development only (loopback by default)")
		demoPublic = fs.Bool("allow-demo-public", false, "allow --demo to listen on a non-loopback address (dangerous: no authentication)")
		demoSeed   = fs.Int64("demo-seed", 42, "seed for deterministic demo data (used from Phase 2)")
		listen     = fs.String("listen", "", "override server.listen")
		stateDir   = fs.String("state-dir", "", "state directory (default /var/lib/yubeos; demo: user cache dir)")
		privSocket = fs.String("priv-socket", "/run/yubeos/priv.sock", "yubeos-priv socket (not used in --demo)")
		usersSock  = fs.String("users-socket", "/run/yubeos-userd/users.sock", "yubeos-userd socket: Linux account creation (not used in --demo)")
		noTLS      = fs.Bool("no-tls", false, "serve plain HTTP (only with --demo, e.g. behind the Vite dev proxy)")
		logLevel   = fs.String("log-level", "", "override logging.level")
		showVer    = fs.Bool("version", false, "print version and exit")
	)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *showVer {
		fmt.Printf("yubeosd %s (%s)\n", version.Version, version.Commit)
		return 0
	}

	cfg, err := config.Load(*cfgPath, environ)
	if err != nil {
		fmt.Fprintln(os.Stderr, "yubeosd:", err)
		return 2
	}
	if *noTLS && !*demo {
		fmt.Fprintln(os.Stderr, "yubeosd: --no-tls is only allowed together with --demo")
		return 2
	}
	def := config.Default()
	if *demo {
		// Unprivileged-friendly defaults, unless the operator explicitly chose otherwise.
		if cfg.Server.Listen == def.Server.Listen {
			cfg.Server.Listen = demoListen
		}
		if cfg.Server.HTTPRedirect == def.Server.HTTPRedirect {
			cfg.Server.HTTPRedirect = ""
		}
	}
	if *listen != "" {
		cfg.Server.Listen = *listen
	}
	if *logLevel != "" {
		cfg.Logging.Level = *logLevel
	}
	if err := cfg.Validate(); err != nil {
		fmt.Fprintln(os.Stderr, "yubeosd:", err)
		return 2
	}
	if *demo && !*demoPublic && !isLoopbackListen(cfg.Server.Listen) {
		fmt.Fprintf(os.Stderr, "yubeosd: --demo has NO authentication and refuses to listen on %q; use a loopback address (e.g. %s) or pass --allow-demo-public\n",
			cfg.Server.Listen, demoListen)
		return 2
	}

	log := newLogger(cfg.Logging)
	if *demo {
		log.Warn("DEMO MODE: mock hardware, NO AUTHENTICATION — never expose this to a network", "seed", *demoSeed)
	}
	for _, w := range cfg.Warnings() {
		log.Warn(w)
	}

	state := *stateDir
	if state == "" {
		if *demo {
			base, err := os.UserCacheDir()
			if err != nil {
				base = os.TempDir()
			}
			state = filepath.Join(base, "yubeos-demo")
		} else {
			state = "/var/lib/yubeos"
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	latestSchema, err := db.LatestMigration(db.Migrations())
	if err != nil {
		log.Error("schema version", "err", err)
		return 1
	}
	// A restore queued from Settings → System is applied here, before SQLite is opened: the archive replaces the
	// database the daemon is about to use, and doing that under a running process would race every request.
	if res, applied, err := backup.ApplyPending(state, "", latestSchema, time.Now()); err != nil {
		log.Error("the queued restore failed; the current database was kept", "err", err)
	} else if applied {
		log.Warn("queued restore applied", "members", len(res.Members), "preRestoreBackup", res.PreRestoreBackup)
	}

	database, err := db.Open(ctx, filepath.Join(state, "yubeos.db"), db.Migrations(), log)
	if err != nil {
		log.Error("database", "err", err)
		return 1
	}
	defer database.Close()
	cls, err := newClassifier(cfg)
	if err != nil {
		log.Error("network settings", "err", err)
		return 1
	}
	var (
		authSvc  *auth.Service
		tokens   *auth.Tokens // API bearer tokens (nil in --demo: nothing to authenticate against)
		addonMgr *addons.Manager
	)
	if !*demo { // demo mode has its own fake principal and no login
		authSvc = newAuthService(cfg, database, priv.NewClient(*privSocket), log)
		tokens = &auth.Tokens{DB: database.DB, Clk: clock.Real{}}
		go purgeLoop(ctx, authSvc, log)
	}

	// Dashboard metrics: one collector goroutine per provider feeding a 1 h in-memory store; per-minute rollups go
	// to SQLite for the longer ranges. --demo uses deterministic mock data.
	store := metrics.NewStore(time.Now)
	var (
		rollup   *metrics.Rollup
		addonSvc addons.Service = addons.Demo{}
		prefSt   prefs.Store    // nil in demo: in-memory
	)
	if *demo {
		go metrics.NewCollector(store, log, metrics.NewMock(time.Now().UnixNano())).Run(ctx)
	} else {
		helper := priv.NewClient(*privSocket)
		fsys := metrics.FS{}
		providers := []metrics.Provider{metrics.NewCPU(fsys), metrics.NewMemory(fsys), metrics.NewSystem(fsys),
			metrics.NewNetwork(fsys), metrics.NewDisks(fsys), metrics.NewRAPL(helper)}
		if gpu := metrics.NewNVIDIA(); gpu != nil { // nil = no nvidia-smi: no GPU widget (a typed nil must not enter the slice)
			providers = append(providers, gpu)
		}
		go metrics.NewCollector(store, log, providers...).Run(ctx)
		rollup = metrics.NewRollup(database.DB, log, nil)
		go rollup.Run(ctx, store)
		addonSvc = addons.Priv{Caller: helper}
		prefSt = prefs.DB{SQL: database.DB, Now: time.Now}
	}

	// Terminal sessions: shells come from the root helper (pty.spawn) in production, from this process in --demo.
	termCfg := terminal.Config{MaxPerUser: cfg.Terminal.MaxSessionsPerUser,
		DetachedTTL: time.Duration(cfg.Terminal.DetachedTTLMinutes) * time.Minute,
		IdleTimeout: time.Duration(cfg.Terminal.IdleTimeoutMinutes) * time.Minute,
		Record:      cfg.Terminal.RecordSessions,
		RecordDir:   filepath.Join(state, "recordings")}
	var termSvc *terminal.Manager
	if *demo {
		termSvc = terminal.New(terminal.LocalSpawner{Shell: cfg.Terminal.Shell}, log, termCfg)
	} else {
		termSvc = terminal.New(terminal.PrivSpawner{Client: priv.NewClient(*privSocket), Shell: cfg.Terminal.Shell}, log, termCfg)
	}
	go termSvc.Run(ctx)
	defer termSvc.Close()

	// Yubeos access model: groups and inherited rules on roots and folders that the File Explorer consults on every
	// request (docs/modules/access.md). The daemon is the only writer, so mutations invalidate the cached snapshot.
	accessPolicy := &access.Policy{Store: &access.Store{DB: database.DB}}
	auditLog := audit.New(database, clock.Real{}, log)

	// File Explorer: real roots in production, a seeded temporary tree in --demo.
	var fileSvc *files.Service
	if *demo {
		demoFiles := filepath.Join(state, "demo-files")
		if err := os.MkdirAll(demoFiles, 0o755); err != nil {
			log.Error("demo files", "err", err)
			return 1
		}
		if fileSvc, err = files.Demo(demoFiles); err != nil {
			log.Error("demo files", "err", err)
			return 1
		}
		fileSvc = fileSvc.WithAuthorizer(accessPolicy)
	} else {
		// files.roots carries per-root groups and a mode; the service resolves the caller's Linux groups per request
		// (docs/modules/files.md §3, ROADMAP Item 7 stage 1).
		specs := make([]files.Spec, 0, len(cfg.Files.Roots))
		for _, r := range cfg.Files.Roots {
			specs = append(specs, files.Spec{Path: r.Path, Label: r.Label, Groups: r.Groups, ReadOnly: r.ReadOnly()})
		}
		// Every operation runs as the caller's Linux account through a per-user worker (ADR-0015 stage 3): the
		// daemon keeps the access model, the kernel enforces the account's permissions.
		fileSvc = files.NewSpecs(specs, cfg.Files.FollowSymlinks).WithAuthorizer(accessPolicy).
			WithWorker(&files.PrivWorkers{Caller: priv.NewClient(*privSocket)})
	}

	// Disk Manager: ZFS through the shell in production, deterministic fixtures in --demo.
	var storageSvc *storage.Service
	if *demo {
		storageSvc = &storage.Service{B: storage.NewMock(), Meta: &storage.MetaMem{}, Plans: storage.NewPlans(),
			Policies: storage.PolicyDB{SQL: database.DB}}
	} else {
		runner := storage.ExecRunner{}
		sysfs := storage.SysFS{SMART: runner}
		storageSvc = &storage.Service{
			B: storage.ZFS{Run: runner, DisksFn: sysfs.Disks},
			// zpool and zfs writes need root: /dev/zfs. The helper rebuilds both argv from the validated intent.
			Writes:   storage.NewPrivilegedWrites(priv.NewClient(*privSocket)),
			Meta:     storage.MetaDB{SQL: database.DB},
			Plans:    storage.NewPlans(),
			Policies: storage.PolicyDB{SQL: database.DB},
		}
	}
	// Automatic snapshots: the policies the page stores are applied on an hourly timer (Item 6).
	go (&storage.PolicyRunner{Svc: storageSvc, Log: log}).Run(ctx)

	// Health alerts: a poller evaluates the pool/disk state the Disk Manager collects and keeps one row per
	// (rule, subject) in SQLite; a webhook and a mail channel live in the database settings and are never returned
	// (Item 5). A mail password is treated like the webhook URL: stored, never echoed.
	//
	// The add-on manager is built before the collector and the poller start: the collector reads its restart ring,
	// so writing it later would be a data race with the poller's first run.
	addonMgr = &addons.Manager{Caller: priv.NewClient(*privSocket), Dir: filepath.Join(state, "addons"), Demo: *demo}
	backupDir := filepath.Join(state, "backups")
	alertSvc := &health.Service{Store: &health.SQLStore{SQL: database.DB}, Settings: health.SQLSettings{SQL: database.DB},
		RuleStore: health.SQLRules{SQL: database.DB}, SMTP: health.SQLSMTP{SQL: database.DB}, Log: log}
	alertCollect := func(ctx context.Context) ([]health.Observation, error) {
		obs, err := health.Observe(ctx, storageSvc)
		// Failed sign-ins are the one security signal the daemon already records; the rule reads the throttle's
		// per-address counts and never a username.
		if authSvc != nil {
			fails, ferr := authSvc.RecentAuthFailures(ctx, 10*time.Minute)
			if ferr != nil {
				log.Warn("auth failure counter failed", "err", ferr)
			}
			for _, f := range fails {
				obs = append(obs, health.Observation{Kind: "auth", Subject: "ip:" + f.IP, Label: f.IP, Failures: f.Count})
			}
			devs, derr := authSvc.RecentNewDevices(ctx, 24*time.Hour)
			if derr != nil {
				log.Warn("new device counter failed", "err", derr)
			}
			for _, d := range devs {
				obs = append(obs, health.Observation{Kind: "device", Subject: "user:" + d.User, Label: d.User, NewDevices: d.Count})
			}
			lockouts, lerr := authSvc.RecentLockouts(ctx, time.Hour)
			if lerr != nil {
				log.Warn("lockout counter failed", "err", lerr)
			}
			for _, l := range lockouts {
				obs = append(obs, health.Observation{Kind: "lockout", Subject: "user:" + l.User, Label: l.User, Lockouts: l.Count})
			}
		}
		// The host itself: load per core and memory pressure. No observation where /proc is not readable.
		if o, ok := health.ObserveSystem(); ok {
			obs = append(obs, o)
		}
		// Repeated add-on restarts or crash loops are a real failure worth surfacing.
		if addonMgr != nil {
			restarts := addonMgr.RecentRestarts(ctx, time.Hour)
			for _, r := range restarts {
				obs = append(obs, health.Observation{Kind: "addon", Subject: "addon:" + r.ID, Label: r.ID, Restarts: r.Count})
			}
		}
		// A backup older than the schedule is a real failure: nobody notices a silent one until it is needed.
		if newest, ok := backup.Latest(backupDir); ok {
			obs = append(obs, health.Observation{Kind: "backup", Subject: "backup", Label: "scheduled backup",
				BackupAgeHours: int(time.Since(newest).Hours())})
		}
		return obs, err
	}
	go (&health.Runner{Svc: alertSvc, Collect: alertCollect, Log: log}).Run(ctx)

	// Long-running work gets a row in `jobs` (GET /jobs): the snapshot policy can be applied on demand and the page
	// follows it instead of a spinner. The registry keeps seven days of finished jobs.
	// One bus for every change a second tab should see without polling (GET /ws/events, docs/ROADMAP.md A-20). The job
	// registry feeds it; alerts, add-ons and drift can publish here too without touching the transport.
	eventHub := events.NewHub()
	jobSvc := &jobs.Service{DB: database.DB, Log: log, OnEvent: func(j jobs.Job) { eventHub.Publish(events.TopicJob, j) }}
	go func() {
		t := time.NewTicker(6 * time.Hour)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if n, err := jobSvc.Prune(ctx, 7*24*time.Hour); err == nil && n > 0 {
					log.Info("old jobs pruned", "count", n)
				}
			}
		}
	}()

	// The audit viewer's log tab reads `journalctl -u <unit>` through the helper; --demo answers canned lines.
	var journalReader journal.Reader = journal.Demo{}
	if !*demo {
		journalReader = journal.Priv{Caller: priv.NewClient(*privSocket)}
	}

	// Virtual Machines: libvirt through the helper's typed vm.* methods; deterministic domains in --demo.
	var vmSvc *vms.Service
	if *demo {
		vmSvc = &vms.Service{B: vms.NewMock()}
	} else {
		vmSvc = &vms.Service{B: vms.Priv{Caller: priv.NewClient(*privSocket)}}
	}

	// Sharing: rendered Samba/NFS configuration applied through the helper; in-memory in --demo.
	var shareSvc *shares.Service
	if *demo {
		// The demo File Explorer serves <state>/demo-files, not files.roots: sharing must accept the folder the
		// explorer actually shows, or every share taken from it is refused as outside the roots.
		shareSvc = &shares.Service{Store: &shares.Mem{}, Applier: &shares.MemoryApplier{},
			Roots: []string{filepath.Join(state, "demo-files")}, Accounts: &shares.MemoryAccounts{}}
		shareSvc.SeedDemo(ctx)
	} else {
		shareCaller := priv.NewClient(*privSocket)
		shareSvc = &shares.Service{Store: shares.DB{SQL: database.DB},
			Applier: shares.PrivApplier{Caller: shareCaller}, Roots: cfg.Files.RootPaths(),
			Accounts: shares.PrivAccounts{Caller: shareCaller}}
	}

	// Repo-Papers: deterministic ranking over cached data; --demo uses fixtures so it works offline.
	var rpSvc *repopapers.Service
	if *demo {
		rpSvc = &repopapers.Service{Store: repopapers.NewMem(), Src: repopapers.Demo{}}
	} else {
		token := ""
		if cfg.RepoPapers.GithubTokenFile != "" {
			if b, err := os.ReadFile(cfg.RepoPapers.GithubTokenFile); err == nil {
				token = strings.TrimSpace(string(b))
			} else {
				log.Warn("github token file not readable", "path", cfg.RepoPapers.GithubTokenFile, "err", err)
			}
		}
		rpSvc = &repopapers.Service{Store: repopapers.DB{SQL: database.DB}, Src: &repopapers.HTTP{Token: token}}
		go rpRefreshLoop(ctx, rpSvc, log)
	}

	// Add-on catalogue + lifecycle: Docker work happens in the helper (the manager itself is built above the health
	// poller, which reads its restart ring).
	addonCatalog := &addons.CatalogClient{DB: database.DB}
	// The CasaOS-format app store ships with the binary; every app is converted into a Yubeos package on install.
	addonStore := &addons.Store{}
	var addonLogs addons.LogSource = addons.PrivLogs{Caller: priv.NewClient(*privSocket)}
	if *demo {
		addonLogs = addons.DemoLogs{}
	}

	// Linux accounts are created by yubeos-userd (its own root service: useradd writes /etc, which yubeos-priv is not
	// allowed to do); --demo records the call locally so the page's flow can be tried without root.
	var linuxUsers identity.LinuxUsers = &identity.MemoryLinuxUsers{}
	if !*demo {
		linuxUsers = identity.PrivLinuxUsers{Caller: priv.NewClient(*usersSock)}
	}

	// The browser export archives the same files `yubeosctl backup` does; the package path is used when no
	// --config was given.
	configForBackup := *cfgPath
	if configForBackup == "" {
		if _, err := os.Stat("/etc/yubeos/config.yaml"); err == nil {
			configForBackup = "/etc/yubeos/config.yaml"
		}
	}
	// Scheduled backups: one archive every backup.scheduleHours under <state-dir>/backups, keeping backup.keep of
	// them. Each run is a job, so it appears in the activity tray, and the backup.stale rule reads the newest file.
	backupSched := &backup.Scheduler{DB: database, Dir: backupDir, ConfigPath: configForBackup,
		AppVersion: version.Version, Every: time.Duration(cfg.Backup.ScheduleHours) * time.Hour, Keep: cfg.Backup.Keep,
		Jobs: jobSvc, Log: log}
	go backupSched.Run(ctx)

	handler := api.New(api.Options{Config: cfg, Log: log, Clock: clock.Real{}, Demo: *demo, UI: web.FS(), Auth: authSvc, Net: cls,
		DB: database, ConfigPath: configForBackup, StateDir: state, LatestSchema: latestSchema,
		LinuxUsers: linuxUsers,
		Metrics:    store, Rollup: rollup, Prefs: prefSt, Addons: addonSvc, Terminal: termSvc, Tokens: tokens, Files: fileSvc,
		Storage: storageSvc, Shares: shareSvc, AddonsCatalog: addonCatalog, AddonsMgr: addonMgr,
		AddonsStore: addonStore, AddonLogs: addonLogs, RepoPapers: rpSvc,
		VMs: vmSvc, Access: accessPolicy, Accounts: identity.SQLStore{DB: database.DB}, Audit: auditLog,
		Alerts: alertSvc, AlertsCollect: alertCollect, Logs: journalReader, Jobs: jobSvc, Backups: backupSched,
		Events: eventHub, LockdownFile: filepath.Join(state, "lockdown")})
	srv := &http.Server{
		Addr:              cfg.Server.Listen,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second, // no Read/WriteTimeout: uploads, WebSockets and terminals are long-lived
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}

	scheme := "https"
	var certs *tlsutil.Manager
	var acmeMgr *autocert.Manager
	switch {
	case *noTLS:
		scheme = "http"
	case cfg.Server.TLS.Mode == "acme": // Let's Encrypt: TLS-ALPN-01 on the HTTPS port, HTTP-01 on the redirect port
		acmeMgr = tlsutil.NewACME(filepath.Join(state, "tls", "acme"), cfg.Server.TLS.ACMEDomains, cfg.Server.TLS.ACMEEmail, cfg.Server.TLS.ACMEDirectory)
		srv.TLSConfig = acmeMgr.TLSConfig()
		srv.TLSConfig.MinVersion = tls.VersionTLS12
		log.Info("tls certificates via ACME", "domains", cfg.Server.TLS.ACMEDomains)
	default:
		certs, err = newCertManager(cfg.Server, filepath.Join(state, "tls"))
		if err != nil {
			log.Error("tls setup failed", "err", err)
			return 1
		}
		srv.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: certs.GetCertificate}
		log.Info("tls certificate loaded", "mode", cfg.Server.TLS.Mode, "sha256", certs.Fingerprint())
		go certs.Run(ctx, 6*time.Hour, log.Warn) // renew self-signed before expiry / pick up replaced files
		go reloadOnSIGHUP(ctx, certs, log)
	}

	ln, err := net.Listen("tcp", srv.Addr)
	if err != nil {
		log.Error("listen failed", "addr", srv.Addr, "err", err)
		return 1
	}
	log.Info("yubeosd started", "version", version.Version, "url", scheme+"://"+displayAddr(ln.Addr()), "state", state)

	errc := make(chan error, 1)
	go func() {
		if scheme == "https" {
			errc <- srv.ServeTLS(ln, "", "")
		} else {
			errc <- srv.Serve(ln)
		}
	}()

	// The HTTP→HTTPS redirect is a convenience: if it cannot start (port 80 busy, no CAP_NET_BIND_SERVICE)
	// the HTTPS service keeps running.
	var redirect *http.Server
	if scheme == "https" && cfg.Server.HTTPRedirect != "" {
		redirect = &http.Server{
			Addr:              cfg.Server.HTTPRedirect,
			Handler:           withACMEChallenge(acmeMgr, redirectHandler(cfg.Server.Listen, cfg.Server.AllowedHosts)),
			ReadHeaderTimeout: 5 * time.Second,
		}
		go func() {
			log.Info("http→https redirect enabled", "addr", redirect.Addr)
			if err := redirect.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Warn("http→https redirect disabled: cannot listen", "addr", redirect.Addr, "err", err)
			}
		}()
	}

	select {
	case <-ctx.Done():
		log.Info("shutting down")
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			log.Error("server error", "err", err)
			return 1
		}
	}
	sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if redirect != nil {
		_ = redirect.Shutdown(sctx)
	}
	if err := srv.Shutdown(sctx); err != nil {
		log.Warn("graceful shutdown incomplete", "err", err)
	}
	return 0
}

// newClassifier builds the client-IP/origin classifier from config (trusted proxies, allow-list, overlay policy).
func newClassifier(cfg config.Config) (*netx.Classifier, error) {
	trusted, err := netx.ParseNets(cfg.Server.TrustedProxies)
	if err != nil {
		return nil, err
	}
	allow, err := netx.ParseNets(cfg.Access.AllowCIDRs)
	if err != nil {
		return nil, err
	}
	return &netx.Classifier{Trusted: trusted, Allow: allow, OverlayLocal: cfg.Server.TreatOverlayAsLocal}, nil
}

func newAuthService(cfg config.Config, d *db.DB, p priv.Caller, log *slog.Logger) *auth.Service {
	idle := time.Duration(cfg.Auth.SessionIdleMinutes) * time.Minute
	return auth.NewService(auth.Deps{
		Config: auth.Config{Require2FA: cfg.Auth.Require2FA, TrustedDeviceDays: cfg.Auth.TrustedDeviceDays,
			AdminRemoteTrustedDeviceDays: cfg.Auth.AdminRemoteTrustedDeviceDays, AllowPasskeySole: cfg.Auth.AllowPasskeyAsSoleFactor, Issuer: "Yubeos"},
		Priv: p,
		// Accounts live in the daemon database; a Linux account that is not there yet is imported on its first login, so
		// an installation that never opened Settings → Access behaves exactly as before (docs/AUTHENTICATION.md §9).
		Identity: &identity.Cached{TTL: 60 * time.Second, Inner: &identity.DB{Store: identity.SQLStore{DB: d.DB}, Fallback: identity.Linux{
			AdminGroup: cfg.Auth.AdminGroup, UserGroup: cfg.Auth.UserGroup, AllowRoot: cfg.Auth.AllowRoot}}},
		Accounts: identity.SQLStore{DB: d.DB},
		Sessions: auth.NewSessions(d, clock.Real{}, auth.SessionConfig{
			IdleLocal: idle, IdleRemote: time.Duration(cfg.Auth.RemoteIdleMinutes) * time.Minute,
			MaxAge: time.Duration(cfg.Auth.SessionMaxHours) * time.Hour}),
		Throttle: auth.NewThrottle(d, clock.Real{}, auth.ThrottleConfig{
			LockoutThreshold: cfg.Auth.LockoutThreshold, LockoutDuration: time.Duration(cfg.Auth.LockoutMinutes) * time.Minute,
			GlobalWindow: time.Duration(cfg.Auth.GlobalFailureWindowMinutes) * time.Minute, GlobalMaxFailures: cfg.Auth.GlobalFailureLimit}),
		Audit: audit.New(d, clock.Real{}, log), Clock: clock.Real{}, Log: log, Breach: breachChecker(cfg),
	})
}

// breachChecker returns the HIBP k-anonymity client when auth.breachCheck is on, nil otherwise (A-12).
func breachChecker(cfg config.Config) auth.PasswordBreachChecker {
	if !cfg.Auth.BreachCheck {
		return nil
	}
	return &auth.HIBP{}
}

// rpRefreshLoop refreshes Repo-Papers sources every 6 hours (docs/modules/repo-papers.md §5).
func rpRefreshLoop(ctx context.Context, s *repopapers.Service, log *slog.Logger) {
	t := time.NewTicker(6 * time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := s.Refresh(ctx); err != nil {
				log.Warn("repo-papers refresh incomplete", "err", err)
			}
		}
	}
}

// purgeLoop removes expired sessions and old throttling records every 10 minutes.
func purgeLoop(ctx context.Context, s *auth.Service, log *slog.Logger) {
	t := time.NewTicker(10 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := s.Purge(ctx); err != nil {
				log.Warn("purge failed", "err", err)
			}
		}
	}
}

func newLogger(c config.Logging) *slog.Logger {
	var lvl slog.Level
	_ = lvl.UnmarshalText([]byte(c.Level))
	opts := &slog.HandlerOptions{Level: lvl}
	if c.Format == "text" {
		return slog.New(slog.NewTextHandler(os.Stderr, opts))
	}
	return slog.New(slog.NewJSONHandler(os.Stderr, opts))
}

// newCertManager selects the certificate source from config outside the ACME path (handled by autocert in main).
// withACMEChallenge lets the ACME manager answer HTTP-01 challenges on the redirect listener (nil: unchanged).
func withACMEChallenge(m *autocert.Manager, next http.Handler) http.Handler {
	if m == nil {
		return next
	}
	return m.HTTPHandler(next)
}

func newCertManager(s config.Server, dir string) (*tlsutil.Manager, error) {
	switch s.TLS.Mode {
	case "files":
		return tlsutil.NewManager(tlsutil.FileLoader(s.TLS.CertFile, s.TLS.KeyFile))
	case "selfsigned":
		return tlsutil.NewManager(tlsutil.SelfSignedLoader(dir, s.AllowedHosts))
	default:
		return nil, fmt.Errorf("tls mode %q is not implemented yet", s.TLS.Mode)
	}
}

func reloadOnSIGHUP(ctx context.Context, m *tlsutil.Manager, log *slog.Logger) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGHUP)
	defer signal.Stop(ch)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ch:
			switch changed, err := m.Reload(); {
			case err != nil:
				log.Warn("SIGHUP: certificate reload failed", "err", err)
			case changed:
				log.Info("SIGHUP: certificate reloaded", "sha256", m.Fingerprint())
			default:
				log.Info("SIGHUP: certificate unchanged")
			}
		}
	}
}

// redirectHandler answers plain HTTP with a temporary redirect to the HTTPS listener. When allowedHosts is set,
// other Host headers are refused (no open redirect through a forged Host).
func redirectHandler(httpsListen string, allowedHosts []string) http.Handler {
	_, port, _ := net.SplitHostPort(httpsListen)
	allowed := make(map[string]bool, len(allowedHosts))
	for _, h := range allowedHosts {
		allowed[strings.ToLower(strings.Trim(h, "[]"))] = true
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if hh, _, err := net.SplitHostPort(host); err == nil {
			host = hh
		}
		host = strings.Trim(strings.ToLower(host), "[]")
		if len(allowed) > 0 && !allowed[host] {
			http.Error(w, "host not allowed", http.StatusForbidden)
			return
		}
		target := "https://" + hostForURL(host)
		if port != "" && port != "443" {
			target += ":" + port
		}
		http.Redirect(w, r, target+r.URL.RequestURI(), http.StatusTemporaryRedirect)
	})
}

func hostForURL(h string) string {
	if strings.Contains(h, ":") { // IPv6 literal
		return "[" + h + "]"
	}
	return h
}

// isLoopbackListen reports whether a listen address binds only to loopback (an empty host means all interfaces).
func isLoopbackListen(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil || host == "" {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func displayAddr(a net.Addr) string {
	s := a.String()
	for _, p := range []string{"[::]:", "0.0.0.0:"} {
		if strings.HasPrefix(s, p) {
			return "localhost:" + strings.TrimPrefix(s, p)
		}
	}
	return s
}
