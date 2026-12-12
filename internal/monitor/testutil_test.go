package monitor

import (
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
	"traffic-monitor/internal/storage"
)

func localTestRequest(method, target string, body io.Reader) *http.Request {
	req := httptest.NewRequest(method, target, body)
	req.Host = "127.0.0.1:18080"
	req.RemoteAddr = "127.0.0.1:50000"
	return req
}

func newTestService(t *testing.T) *service {
	t.Helper()

	dbPath := filepath.Join(t.TempDir(), "traffic.db")
	db, err := openDatabase(dbPath)
	if err != nil {
		t.Fatalf("openDatabase: %v", err)
	}
	t.Cleanup(func() {
		_ = db.Close()
	})

	return newTestServiceOnDB(db)
}

func newTestServiceOnDB(db *sql.DB) *service {
	s := &service{
		db:                    db,
		now:                   time.Now,
		domainGroupingEnabled: loadDomainGroupingEnabled(db),
		filterDirectTraffic:   loadFilterDirectTraffic(db),

		lastConnections:   make(map[string]connectionCounters),
		aggregateBuffer:   make(map[bucketKey]*aggregatedEntry),
		hostMinuteWindows: make(map[string]*hostTrafficWindow),
	}
	if err := s.loadPolicy(); err != nil {
		panic(err)
	}
	return s
}

func testConnection(id string, chains []string, upload, download int64) connection {
	conn := connection{
		ID:       id,
		Upload:   upload,
		Download: download,
		Chains:   chains,
	}
	conn.Metadata.SourceIP = "192.168.1.2"
	conn.Metadata.Host = "example.com"
	conn.Metadata.DestinationIP = "1.1.1.1"
	conn.Metadata.Process = "chrome"
	return conn
}

func insertTestAggregates(t *testing.T, db *sql.DB, entries []aggregatedEntry) {
	t.Helper()

	tx, err := db.Begin()
	mustOK(t, err)
	defer tx.Rollback()
	w, err := storage.NewWriter(tx)
	mustOK(t, err)
	for _, e := range entries {
		mustOK(t, w.Add(storage.Row{Device: localDeviceID(e.DeviceID), Destination: e.DestinationIP, Start: e.BucketStart,
			Path:   storage.Path{Source: e.SourceIP, Host: e.Host, Process: e.Process, Outbound: e.Outbound, Chains: e.Chains, Rule: defaultString(e.RuleGroup, unknownRuleGroup)},
			Values: storage.Values{Upload: e.Upload, Download: e.Download, Count: e.Count}}))
	}
	mustOK(t, tx.Commit())
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func openDatabase(path string) (*sql.DB, error) {
	return openDatabaseForDevice(path, "local")
}

func init() { webAssets = os.DirFS("../..") }
