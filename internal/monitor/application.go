package monitor

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"traffic-monitor/internal/replication"
	"traffic-monitor/internal/storage"
)

// collectorShutdownTimeout bounds the wait for the collector goroutine during
// shutdown. It is a variable so tests can shorten it.
var collectorShutdownTimeout = 5 * time.Second

type service struct {
	staticFS             fs.FS
	staticOnce           sync.Once
	staticAssets         staticAssetManifest
	staticErr            error
	controlMu            sync.Mutex // 串行化控制器切换、配置写入与已完成采样的应用。
	controllerGeneration uint64
	windowStart          int64
	watch                replication.Watch
	sampled              chan struct{}
	watching             bool // 仅上传协程访问
	remoteInstance       string

	deviceID               string
	hubMode                bool
	uploadURL              string
	uploadInterval         time.Duration
	uploadClient           *http.Client
	clockOffsetMS          int64 // owned by the uploader
	lastLoggedShiftMS      int64 // owned by the uploader
	summaryWake            chan struct{}
	maintenanceMu          sync.Mutex   // 串行执行 WAL 检查点和逐日补建，先于 trafficMu 获取。
	trafficMu              sync.RWMutex // protects buffer-to-database transfers and summary reads
	syncVer                int64        // protected by trafficMu
	db                     *sql.DB
	client                 *http.Client
	now                    func() time.Time
	cfg                    config
	mu                     sync.Mutex
	mihomoSettings         mihomoSettings
	domainGroupingEnabled  bool
	filterDirectTraffic    bool
	lastConnections        map[string]connection
	collectorBaselineReady bool
	samplingStatus         string // 最近一次本机采样结果，仅在 mu 下读写。
	lastUploadTotal        int64
	lastDownloadTotal      int64
	lastAutoSwitchAt       int64
	lastAutoSwitchMin      int64
	lastCleanup            time.Time
	lastVacuum             time.Time
	lastCheckpoint         time.Time
	lastSummaryBuild       time.Time
	aggregateBuffer        map[bucketKey]*aggregatedEntry
	hostMinuteWindows      map[string]*hostTrafficWindow
	aggregateRetentionDays int
}

// application owns the runtime components (database, service, HTTP server and
// collector) so that every platform entrypoint can start them and later stop
// them through one idempotent shutdown path.
type application struct {
	cfg           config
	db            *sql.DB
	svc           *service
	server        *http.Server
	listener      net.Listener
	ctx           context.Context
	cancel        context.CancelFunc
	collectorDone chan struct{}
	uploaderDone  chan struct{}
	summaryDone   chan struct{}
	serverErr     chan error
	shutdownOnce  sync.Once
	shutdownErr   error
}

var webAssets fs.FS

func Run(assets fs.FS, deviceID, uploadURL string) {
	webAssets = assets
	defaultDeviceID, defaultUploadURL = deviceID, uploadURL
	if err := runPlatform(); err != nil {
		reportPlatformFatal(err)
		os.Exit(1)
	}
}

func newApplication(cfg config, dbPath string) (*application, error) {
	cfg.DeviceID = localDeviceID(cfg.DeviceID)
	if cfg.DeviceID == "all" {
		return nil, errors.New("TRAFFIC_MONITOR_DEVICE_ID cannot be all")
	}
	cfg.UploadInterval = uploadIntervalOrDefault(cfg.UploadInterval)
	open := storage.Open
	if cfg.HubMode {
		open = storage.OpenHub
	}
	db, err := open(dbPath, cfg.DeviceID)
	if err != nil {
		return nil, err
	}

	app := &application{
		cfg:           cfg,
		db:            db,
		collectorDone: make(chan struct{}),
		serverErr:     make(chan error, 1),
	}

	closeDBOnError := func(cause error) (*application, error) {
		if closeErr := db.Close(); closeErr != nil {
			log.Printf("close database after failed startup: %v", closeErr)
		}
		return nil, cause
	}

	runtimeSettings, err := resolveMihomoSettings(db, cfg.MihomoURL, cfg.MihomoSecret)
	if err != nil {
		return closeDBOnError(fmt.Errorf("resolve mihomo settings: %w", err))
	}

	var syncVer int64
	if err := db.QueryRow(`SELECT COALESCE(MAX(sync_ver), 0) FROM traffic_aggregated WHERE device_id = ?`,
		cfg.DeviceID).Scan(&syncVer); err != nil {
		return closeDBOnError(fmt.Errorf("load local sync version: %w", err))
	}
	// The cursor can outlive every aggregate after retention or a manual clear.
	cursor, err := readUploadCursor(context.Background(), db, cfg.DeviceID)
	if err != nil {
		return closeDBOnError(fmt.Errorf("load upload cursor: %w", err))
	}
	syncVer = maxInt64(syncVer, cursor)

	svc := &service{
		deviceID:               cfg.DeviceID,
		sampled:                make(chan struct{}, 1),
		hubMode:                cfg.HubMode,
		uploadURL:              cfg.UploadURL,
		uploadInterval:         cfg.UploadInterval,
		syncVer:                syncVer,
		db:                     db,
		client:                 &http.Client{Timeout: 10 * time.Second},
		now:                    time.Now,
		cfg:                    cfg,
		mihomoSettings:         runtimeSettings,
		domainGroupingEnabled:  loadDomainGroupingEnabled(db),
		filterDirectTraffic:    loadFilterDirectTraffic(db),
		aggregateRetentionDays: loadRetentionDays(db),
		lastConnections:        make(map[string]connection),
		lastVacuum:             time.Now(),
		aggregateBuffer:        make(map[bucketKey]*aggregatedEntry),
		hostMinuteWindows:      make(map[string]*hostTrafficWindow),
	}

	if svc.hubMode {
		svc.summaryWake = make(chan struct{}, 1)
	}
	handler := svc.routes()
	if svc.staticErr != nil {
		return closeDBOnError(fmt.Errorf("加载看板静态资源: %w", svc.staticErr))
	}
	listener, err := net.Listen("tcp", cfg.ListenAddr)
	if err != nil {
		return closeDBOnError(fmt.Errorf("listen on %s: %w", cfg.ListenAddr, err))
	}
	app.svc = svc
	app.listener = listener
	app.server = &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return app.ctx },
	}
	app.ctx, app.cancel = context.WithCancel(context.Background())

	return app, nil
}

func (a *application) start() {
	if a.svc.hubMode {
		a.summaryDone = make(chan struct{})
		go func() {
			defer close(a.summaryDone)
			a.svc.runSummaryWorker(a.ctx)
		}()
	}
	collectorDone := a.collectorDone
	go func() {
		defer close(collectorDone)
		a.svc.runCollector(a.ctx)
	}()

	if a.svc.uploadURL != "" {
		a.uploaderDone = make(chan struct{})
		go func() {
			defer close(a.uploaderDone)
			a.svc.runUploader(a.ctx)
		}()
	}

	go func() {
		log.Printf("%s listening on %s", productName, a.cfg.ListenAddr)
		if err := a.server.Serve(a.listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			select {
			case a.serverErr <- fmt.Errorf("http server: %w", err):
			default:
			}
		}
	}()
}

func (a *application) errors() <-chan error {
	return a.serverErr
}

func (a *application) shutdown() error {
	a.shutdownOnce.Do(func() {
		a.shutdownErr = a.shutdownApplication()
	})
	return a.shutdownErr
}

func (a *application) shutdownApplication() error {
	a.cancel()

	var errs []error

	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelShutdown()
	if err := a.server.Shutdown(shutdownCtx); err != nil {
		log.Printf("shutdown server: %v", err)
		errs = append(errs, fmt.Errorf("shutdown server: %w", err))
	}

	workerCtx, stopWaiting := context.WithTimeout(context.Background(), collectorShutdownTimeout)
	defer stopWaiting()
	for _, worker := range []struct {
		name string
		done <-chan struct{}
	}{{"collector", a.collectorDone}, {"uploader", a.uploaderDone}, {"summary", a.summaryDone}} {
		if worker.done == nil {
			continue
		}
		select {
		case <-worker.done:
		case <-workerCtx.Done():
			errs = append(errs, fmt.Errorf("%s shutdown timed out", worker.name))
		}
	}

	if len(errs) > 0 {
		// HTTP handlers or the collector are still running; flushing or closing
		// the database now would race with them. Process exit closes the DB.
		errs = append(errs, errors.New("skipping final flush and database close: shutdown deadline exceeded"))
		return errors.Join(errs...)
	}

	var flushErr error
	if a.uploaderDone != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		flushErr = a.svc.flushAggregateEntriesContext(ctx, func(*aggregatedEntry) bool { return true })
		if err := a.svc.syncOnce(ctx); err != nil {
			log.Printf("final upload failed: %v", err)
		}
		cancel()
	} else {
		flushErr = a.svc.flushAggregateBuffer()
	}
	if flushErr != nil {
		errs = append(errs, fmt.Errorf("flush aggregate buffer: %w", flushErr))
	}
	if !a.svc.hubMode {
		if err := storage.BackfillSummary(a.db, time.Now().UnixMilli()); err != nil {
			log.Printf("build traffic summary on shutdown: %v", err)
			errs = append(errs, fmt.Errorf("build traffic summary: %w", err))
		}
	}
	if err := a.db.Close(); err != nil {
		log.Printf("close database on shutdown: %v", err)
		errs = append(errs, fmt.Errorf("close database: %w", err))
	}
	return errors.Join(errs...)
}

func openDatabaseForDevice(path, deviceID string) (*sql.DB, error) {
	return storage.Open(path, localDeviceID(deviceID))
}
