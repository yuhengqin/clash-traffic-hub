package monitor

import (
	"database/sql"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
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
	return &service{
		db:                     db,
		now:                    time.Now,
		domainGroupingEnabled:  loadDomainGroupingEnabled(db),
		filterDirectTraffic:    loadFilterDirectTraffic(db),
		aggregateRetentionDays: loadRetentionDays(db),
		lastConnections:        make(map[string]connection),
		aggregateBuffer:        make(map[string]*aggregatedEntry),
		hostMinuteWindows:      make(map[string]*hostTrafficWindow),
	}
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

func insertTestLogs(t *testing.T, db *sql.DB, logs []trafficLog) {
	t.Helper()

	for _, entry := range logs {
		chainsRaw, err := json.Marshal(entry.Chains)
		if err != nil {
			t.Fatalf("marshal chains: %v", err)
		}

		ruleGroup := entry.RuleGroup
		if ruleGroup == "" {
			ruleGroup = unknownRuleGroup
		}

		_, err = db.Exec(
			`INSERT INTO traffic_logs (timestamp, source_ip, host, destination_ip, process, outbound, chains, rule_group, upload, download)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			entry.Timestamp,
			entry.SourceIP,
			entry.Host,
			entry.DestinationIP,
			entry.Process,
			entry.Outbound,
			string(chainsRaw),
			ruleGroup,
			entry.Upload,
			entry.Download,
		)
		if err != nil {
			t.Fatalf("insert log: %v", err)
		}
	}
}

func insertTestAggregates(t *testing.T, db *sql.DB, entries []aggregatedEntry) {
	t.Helper()

	for _, entry := range entries {
		ruleGroup := entry.RuleGroup
		if ruleGroup == "" {
			ruleGroup = unknownRuleGroup
		}

		_, err := db.Exec(
			`INSERT INTO traffic_aggregated
			 (bucket_start, bucket_end, source_ip, host, destination_ip, process, outbound, chains, rule_group, upload, download, count)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			entry.BucketStart,
			entry.BucketEnd,
			entry.SourceIP,
			entry.Host,
			entry.DestinationIP,
			entry.Process,
			entry.Outbound,
			entry.Chains,
			ruleGroup,
			entry.Upload,
			entry.Download,
			entry.Count,
		)
		if err != nil {
			t.Fatalf("insert aggregate: %v", err)
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func openDatabase(path string) (*sql.DB, error) {
	return openDatabaseForDevice(path, "local")
}

func init() { webAssets = os.DirFS("../..").(fs.ReadFileFS) }
