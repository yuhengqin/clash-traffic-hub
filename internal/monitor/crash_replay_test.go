package monitor

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"traffic-monitor/internal/replication"
	"traffic-monitor/internal/storage"
)

// 子进程把确认响应写入管道后直接退出，不执行 Shutdown、Close 或检查点。
func TestCrashAfterAcknowledgement(t *testing.T) {
	if os.Getenv("CTH_CRASH_TEST_CHILD") == "1" {
		// 只创建新的测试数据库。即使有人误设环境变量也不能打开已有库。
		f, err := os.OpenFile("crash-fixture.db", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		mustOK(t, err)
		mustOK(t, f.Close())
		db, err := storage.Open("crash-fixture.db", "hub")
		mustOK(t, err)
		s := newTestServiceOnDB(db)
		s.deviceID = "hub"
		s.hubMode = true
		at := time.Now().UTC().Truncate(time.Minute).UnixMilli()
		b := syncTestBatch(t, s, "client", syncTestBucket(at, 37))
		raw, err := json.Marshal(b)
		mustOK(t, err)
		rec := httptest.NewRecorder()
		s.handleIngestBuckets(rec, localTestRequest("POST", "/api/ingest/buckets", bytes.NewReader(raw)))
		ack := readSyncResponse[replication.Ack](t, rec)
		if !ack.Confirms(b) {
			t.Fatal("invalid ack")
		}
		mustOK(t, json.NewEncoder(os.Stdout).Encode(b))
		os.Exit(17)
	}
	dir := t.TempDir()
	bin, err := os.Executable()
	mustOK(t, err)
	cmd := exec.Command(bin, "-test.run=^TestCrashAfterAcknowledgement$")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "CTH_CRASH_TEST_CHILD=1")
	raw, err := cmd.Output()
	if e, ok := err.(*exec.ExitError); !ok || e.ExitCode() != 17 {
		t.Fatalf("child: %v %s", err, raw)
	}
	var b replication.Batch
	mustOK(t, json.Unmarshal(raw, &b))
	db, err := storage.Open(filepath.Join(dir, "crash-fixture.db"), "hub")
	mustOK(t, err)
	defer db.Close()
	s := newTestServiceOnDB(db)
	s.deviceID = "hub"
	s.hubMode = true
	for i := 0; i < 2; i++ {
		var up, down, receipts, levels int
		mustOK(t, db.QueryRow(`SELECT SUM(upload),SUM(download),(SELECT COUNT(*) FROM receipts),
             (SELECT COUNT(*) FROM rollups WHERE upload=37 AND download=74) FROM minutes`).Scan(&up, &down, &receipts, &levels))
		if up != 37 || down != 74 || receipts != 1 || levels != 2 {
			t.Fatalf("after %d retries: %d/%d, receipts=%d levels=%d", i, up, down, receipts, levels)
		}
		if i == 0 {
			ack := readSyncResponse[replication.Ack](t, syncTestRequest(t, s.routes(), "POST", "/api/ingest/buckets", b))
			if !ack.Confirms(b) {
				t.Fatal("ack after recovery")
			}
		}
	}
}
