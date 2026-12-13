package monitor

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"traffic-monitor/internal/storage"
)

func snapshotFiles(t *testing.T, root string) []string {
	t.Helper()
	out, err := filepath.Glob(filepath.Join(root, "cth-*", "*.db"))
	mustOK(t, err)
	return out
}

func TestRestoreOnlineBackupReplaysOnlyMissingTraffic(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 6, 2, 12, 4, 0, 0, time.UTC)
	at := now.UnixMilli() - minuteMS
	h := newSyncTestService(t, "hub", true, now)
	a := newSyncTestService(t, "a", false, now)
	connectSyncTestAgent(t, a, h.routes())
	mustOK(t, a.addToAggregateBuffer([]trafficLog{{Host: "a.test", Upload: 10}}, at))
	mustOK(t, a.syncOnce(ctx))
	original, err := hubInstance(ctx, h.db)
	mustOK(t, err)
	_, err = h.db.Exec("INSERT INTO app_settings VALUES('auto_switch_enabled','1'),('auto_restore_enabled','1')")
	mustOK(t, err)
	_, err = h.db.Exec("INSERT INTO auto_restore_sessions VALUES('test','original','current',10,'host',15)")
	mustOK(t, err)
	mustOK(t, h.addToAggregateBuffer([]trafficLog{{Host: "hub.test", Upload: 7}}, at))
	h.cfg.BackupDir = filepath.Join(t.TempDir(), "备份 # 100%")
	day, err := h.dailyBackup(ctx, now)
	mustOK(t, err)
	if day != "2026-06-02" {
		t.Fatal(day)
	}
	files := snapshotFiles(t, h.cfg.BackupDir)
	if len(files) != 1 {
		t.Fatal(files)
	}
	mustOK(t, offlineCommand([]string{"verify-backup", files[0]}))
	info, err := os.Stat(files[0])
	mustOK(t, err)
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatalf("unexpected permissions %v", info.Mode())
	}
	// 同一天的下一批已被原 Hub 确认。恢复时 Agent 的游标已越过这笔记录。
	mustOK(t, a.addToAggregateBuffer([]trafficLog{{Host: "a.test", Upload: 6}, {Host: "b.test", Upload: 5}}, at))
	mustOK(t, a.syncOnce(ctx))
	_, err = h.dailyBackup(ctx, now)
	mustOK(t, err)
	if len(snapshotFiles(t, h.cfg.BackupDir)) != 1 {
		t.Fatal("duplicate daily backup")
	}
	target := filepath.Join(t.TempDir(), "恢复 # 100%")
	mustOK(t, offlineCommand([]string{"restore-backup", files[0], target}))
	if offlineCommand([]string{"restore-backup", files[0], target}) == nil {
		t.Fatal("existing destination accepted")
	}
	db, err := storage.Open(filepath.Join(target, "traffic_monitor.db"), "hub")
	mustOK(t, err)
	defer db.Close()
	id, err := hubInstance(ctx, db)
	mustOK(t, err)
	if id == original {
		t.Fatal("old hub identity was reused")
	}
	restored := newTestServiceOnDB(db)
	restored.deviceID, restored.hubMode, restored.now = "hub", true, func() time.Time { return now }
	settings, err := loadAutoSwitchSettings(db)
	mustOK(t, err)
	var activeRestores int
	mustOK(t, db.QueryRow("SELECT count(*) FROM auto_restore_sessions").Scan(&activeRestores))
	if settings.Enabled || settings.RestoreEnabled || activeRestores != 0 {
		t.Fatal("restore enabled automatic actions")
	}
	check := func(want int64) {
		var up, rolled int64
		mustOK(t, db.QueryRow("SELECT SUM(upload),(SELECT SUM(upload) FROM rollups WHERE grain=3600000) FROM minutes").Scan(&up, &rolled))
		if up != want || rolled != want {
			t.Fatal(up, rolled, want)
		}
	}
	check(17)
	connectSyncTestAgent(t, a, restored.routes())
	mustOK(t, a.syncOnce(ctx))
	check(28)
	mustOK(t, a.syncOnce(ctx))
	check(28)
	mustOK(t, verifySnapshot(ctx, files[0], original))
}

func TestBackupRotationAndVerificationFailure(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 5, 31, 23, 0, 0, 0, time.UTC)
	s := newSyncTestService(t, "mac", false, now)
	s.cfg.BackupDir = t.TempDir()
	for i := 0; i < 9; i++ {
		day, err := s.dailyBackup(ctx, now.AddDate(0, 0, i))
		mustOK(t, err)
		if day != now.AddDate(0, 0, i).Format(time.DateOnly) {
			t.Fatal(day)
		}
	}
	files := snapshotFiles(t, s.cfg.BackupDir)
	if len(files) != 7 || !strings.HasPrefix(filepath.Base(files[0]), "2026-06-02-") {
		t.Fatal(files)
	}
	unrelated := filepath.Join(filepath.Dir(files[0]), "manual.db")
	mustOK(t, os.WriteFile(unrelated, []byte("untouched"), 0600))
	mustOK(t, os.WriteFile(files[0], []byte("damaged"), 0600))
	if _, err := s.dailyBackup(ctx, now.AddDate(0, 0, 9)); err == nil {
		t.Fatal("corrupt old backup silently replaced")
	}
	for _, path := range []string{files[0], unrelated} {
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
		if offlineCommand([]string{"verify-backup", path}) == nil {
			t.Fatal("invalid file accepted")
		}
		if offlineCommand([]string{"restore-backup", path, filepath.Join(t.TempDir(), "out")}) == nil {
			t.Fatal("invalid file restored")
		}
	}
	if _, err := os.Stat(files[6]); err != nil {
		t.Fatal("good backup lost")
	}
	if _, err := s.dailyBackup(ctx, now.AddDate(0, 0, 10)); err == nil {
		t.Fatal("corrupt file not reported")
	}
	if len(snapshotFiles(t, s.cfg.BackupDir)) != 9 {
		t.Fatal("seven good snapshots, one bad snapshot and the manual file must remain")
	}
	if _, err := os.Stat(files[1]); !os.IsNotExist(err) {
		t.Fatal("rotation stopped at bad snapshot")
	}
}

func TestBackupDisabledRejectedAndCancelled(t *testing.T) {
	t.Setenv("TRAFFIC_MONITOR_BACKUP_DIR", "relative")
	if _, err := loadConfig(); err == nil {
		t.Fatal("relative path accepted")
	}
	t.Setenv("TRAFFIC_MONITOR_BACKUP_DIR", "")
	cfg, err := loadConfig()
	mustOK(t, err)
	if cfg.BackupDir != "" {
		t.Fatal("default backup enabled")
	}
	s := newSyncTestService(t, "hub", true, time.Now())
	bad := filepath.Join(t.TempDir(), "file")
	mustOK(t, os.WriteFile(bad, []byte("reserved"), 0600))
	s.cfg.BackupDir = bad
	if _, err = s.dailyBackup(context.Background(), time.Now()); err == nil {
		t.Fatal("backup accepted non-directory")
	}
	s.cfg.BackupDir = t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = s.dailyBackup(ctx, time.Now()); err == nil || len(snapshotFiles(t, s.cfg.BackupDir)) != 0 {
		t.Fatal("cancelled backup published")
	}
	if offlineCommand([]string{"restore-backup"}) == nil || offlineCommand([]string{"unknown"}) == nil {
		t.Fatal("invalid command succeeded")
	}
}

func TestBackupRuntimeAndDiagnostics(t *testing.T) {
	cfg := config{ListenAddr: "127.0.0.1:0", BackupDir: t.TempDir(), HubMode: true}
	a, err := newApplication(cfg, filepath.Join(t.TempDir(), "hub.db"))
	mustOK(t, err)
	a.start()
	defer func() { mustOK(t, a.shutdown()) }()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		r := syncTestRequest(t, a.svc.routes(), "GET", "/api/diagnostics", nil)
		status := readSyncResponse[diagnostics](t, r)
		if strings.Contains(r.Body.String(), cfg.BackupDir) {
			t.Fatal("path leaked")
		}
		if status.Backup == nil || status.Backup.Failed {
			t.Fatal(fmt.Sprint(status.Backup))
		}
		if !status.Backup.Running && status.Backup.Day != "" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("backup did not complete")
}

func TestRestoredAgentDoesNotForkCurrentMinute(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 6, 1, 10, 1, 15, 0, time.UTC)
	h := newSyncTestService(t, "hub", true, now)
	a := newSyncTestService(t, "mac", false, now)
	a.cfg.BackupDir = t.TempDir()
	connectSyncTestAgent(t, a, h.routes())
	sample := func(n int64) *connectionsResponse {
		return &connectionsResponse{UploadTotal: n, Connections: []connection{testConnection("proxy", []string{"server"}, n, 0)}}
	}
	mustOK(t, a.processConnections(ctx, sample(10)))
	mustOK(t, a.syncOnce(ctx))
	_, err := a.dailyBackup(ctx, now)
	mustOK(t, err)
	mustOK(t, a.processConnections(ctx, sample(20)))
	mustOK(t, a.syncOnce(ctx))
	target := filepath.Join(t.TempDir(), "recovered")
	mustOK(t, offlineCommand([]string{"restore-backup", snapshotFiles(t, a.cfg.BackupDir)[0], target}))
	db, err := storage.Open(filepath.Join(target, "traffic_monitor.db"), "mac")
	mustOK(t, err)
	// 用模拟时刻确定首次启动下界，再走正式初始化加载已有同步版本。
	_, err = loadCaptureFloor(db, now)
	mustOK(t, err)
	mustOK(t, db.Close())
	app, err := newApplication(config{DeviceID: "mac", ListenAddr: "127.0.0.1:0"}, filepath.Join(target, "traffic_monitor.db"))
	mustOK(t, err)
	defer app.cancel()
	defer app.db.Close()
	defer app.listener.Close()
	r := app.svc
	r.now = func() time.Time { return now }
	h.now = r.now
	if r.captureFrom != now.Truncate(time.Minute).Add(time.Minute).UnixMilli() {
		t.Fatal(r.captureFrom)
	}
	connectSyncTestAgent(t, r, h.routes())
	// 已确认到 20，旧副本只能重放 10，不能继续生成同样采样次数的 15。
	mustOK(t, r.syncOnce(ctx))
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		n := calls.Add(1)
		_ = json.NewEncoder(w).Encode(sample(20 + 5*int64(n)))
	}))
	defer server.Close()
	r.client = server.Client()
	r.setMihomoSettings(mihomoSettings{URL: server.URL})
	r.collectOnce(ctx)
	if calls.Load() != 0 || r.collectorBaselineReady {
		t.Fatal("sample landed in old minute")
	}
	now = now.Add(time.Minute)
	again, err := loadCaptureFloor(app.db, now)
	mustOK(t, err)
	if again != r.captureFrom {
		t.Fatal("restart moved lower bound")
	}
	r.collectOnce(ctx)
	if !r.collectorBaselineReady {
		t.Fatal("baseline unavailable", r.samplingStatus)
	}
	now = now.Add(15 * time.Second)
	r.collectOnce(ctx)
	mustOK(t, r.syncOnce(ctx))
	var linked, upload int64
	mustOK(t, h.db.QueryRow("SELECT SUM(linked_up),(SELECT SUM(upload) FROM minutes) FROM meter_minutes").Scan(&linked, &upload))
	if linked != 25 || upload != 25 {
		t.Fatal(linked, upload)
	}
}
func TestBusyBackupAllowsSamplingAndFinalFlush(t *testing.T) {
	ctx := context.Background()
	s := newTestService(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := int64(calls.Add(1))
		_ = json.NewEncoder(w).Encode(connectionsResponse{UploadTotal: n, Connections: []connection{testConnection("id", []string{"proxy"}, n, 0)}})
	}))
	defer server.Close()
	s.setMihomoSettings(mihomoSettings{URL: server.URL})
	s.client = server.Client()
	s.maintenanceMu.Lock()
	done := make(chan struct{})
	go func() { defer close(done); s.collectOnce(ctx); s.collectOnce(ctx) }()
	select {
	case <-done:
		s.maintenanceMu.Unlock()
	case <-time.After(2 * time.Second):
		s.maintenanceMu.Unlock()
		<-done
		t.Fatal("slow backup blocked collector")
	}
	if calls.Load() != 2 || !s.lastCleanup.IsZero() {
		t.Fatal(calls.Load(), s.lastCleanup)
	}
	previous := collectorShutdownTimeout
	collectorShutdownTimeout = 100 * time.Millisecond
	defer func() { collectorShutdownTimeout = previous }()
	app := &application{svc: s, db: s.db, server: &http.Server{}, cancel: func() {}, backupsDone: make(chan struct{}), collectorDone: done}
	err := app.shutdown()
	if err == nil || !strings.Contains(err.Error(), "backup shutdown timed out") {
		t.Fatal(err)
	}
	var n int
	mustOK(t, s.db.QueryRow("SELECT SUM(upload) FROM minutes").Scan(&n))
	if n != 1 {
		t.Fatal("backup blocked final flush", n)
	}
	close(app.backupsDone)
}

// 备份之后，旧 Agent 已把本机时间 10:02 的直连记到中心。校慢设备时钟后，
// 从备份恢复的 Agent 在新的 10:02 采到了另一笔流量，两笔必须各自接受一次。
func TestRestoreAfterClockCorrectionSeparatesReplayGenerations(t *testing.T) {
	ctx := context.Background()
	origin := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	now := origin
	h := newSyncTestService(t, "hub", true, origin)
	h.now = func() time.Time { return now }
	a := newSyncTestService(t, "mac", false, origin)
	a.now = h.now
	connectSyncTestAgent(t, a, h.routes())
	sample := func(s *service, id, hop string, up int64) {
		t.Helper()
		mustOK(t, s.processConnections(ctx, &connectionsResponse{UploadTotal: up, Connections: []connection{testConnection(id, []string{hop}, up, 0)}}))
	}
	restore := func(s *service, at time.Time) *service {
		t.Helper()
		s.cfg.BackupDir = t.TempDir()
		_, err := s.dailyBackup(ctx, now)
		mustOK(t, err)
		target := filepath.Join(t.TempDir(), "out")
		mustOK(t, offlineCommand([]string{"restore-backup", snapshotFiles(t, s.cfg.BackupDir)[0], target}))
		file := filepath.Join(target, "traffic_monitor.db")
		db, err := storage.Open(file, "mac")
		mustOK(t, err)
		_, err = loadCaptureFloor(db, at)
		mustOK(t, err)
		mustOK(t, db.Close())
		app, err := newApplication(config{DeviceID: "mac", ListenAddr: "127.0.0.1:0"}, file)
		mustOK(t, err)
		t.Cleanup(func() { app.cancel(); app.listener.Close(); app.db.Close() })
		app.svc.now = h.now
		connectSyncTestAgent(t, app.svc, h.routes())
		return app.svc
	}
	sample(a, "first", "proxy", 4)
	mustOK(t, a.syncOnce(ctx))
	r := restore(a, origin.Add(time.Minute))
	now = origin.Add(2 * time.Minute)
	sample(a, "old", "DIRECT", 10)
	mustOK(t, a.syncOnce(ctx))
	sample(r, "new", "sg", 20)
	mustOK(t, r.syncOnce(ctx))
	check := func(want int64) {
		t.Helper()
		var linked, up, direct int64
		mustOK(t, h.db.QueryRow("SELECT SUM(linked_up),SUM(direct_up),(SELECT SUM(upload) FROM minutes) FROM meter_minutes").Scan(&linked, &direct, &up))
		if linked != want || up != want || direct != 10 {
			t.Fatal(linked, up, direct, want)
		}
	}
	check(34)
	again := restore(r, origin.Add(time.Minute))
	if again.captureFrom <= now.UnixMilli() {
		t.Fatal("capture can overwrite a minute contained in the backup")
	}
	now = now.Add(time.Minute)
	sample(again, "later", "sg", 7)
	mustOK(t, again.syncOnce(ctx))
	check(41)
	cursor := int64(0)
	epochs := map[string]bool{}
	var generations []string
	for page := 0; page < 4; page++ {
		b, v, err := again.readUploadBatch(ctx, cursor, 0)
		mustOK(t, err)
		if len(b.Buckets) == 0 || epochs[b.Epoch] || v <= cursor {
			t.Fatal("invalid replay boundary", v, cursor, len(epochs))
		}
		for _, row := range b.Buckets {
			if row.BucketStart != b.Buckets[0].BucketStart {
				t.Fatal("mixed generations")
			}
		}
		epochs[b.Epoch] = true
		generations = append(generations, b.Epoch)
		cursor = v
		if !b.More {
			break
		}
	}
	if len(epochs) != 3 {
		t.Fatal("missing upload generations", len(epochs))
	}
	mustOK(t, again.syncOnce(ctx))
	check(41)
	// 模拟第一段全过期，游标回到 0。下一段必须按实际首行选择第二个代次。
	tx, err := again.db.Begin()
	mustOK(t, err)
	boundary := origin.Add(time.Minute).UnixMilli()
	mustOK(t, storage.Expire(tx, storage.Limits{Minute: boundary, Hour: boundary, Day: boundary}, true))
	mustOK(t, tx.Commit())
	after, _, err := again.readUploadBatch(ctx, 0, 0)
	mustOK(t, err)
	if after.Epoch != generations[1] || !after.More {
		t.Fatal("expired prefix selected wrong epoch")
	}
	if res := syncTestRequest(t, again.routes(), "DELETE", "/api/traffic/logs", nil); res.Code != 200 {
		t.Fatal(res.Code)
	}
	var n int
	mustOK(t, again.db.QueryRow("SELECT COUNT(*) FROM upload_epochs").Scan(&n))
	if n != 0 {
		t.Fatal("clear kept stale upload boundaries")
	}
	now = now.Add(time.Minute)
	sample(again, "later", "sg", 10)
	mustOK(t, again.syncOnce(ctx))
	check(44)
}
