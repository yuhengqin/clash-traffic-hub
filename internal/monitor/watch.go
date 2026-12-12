package monitor

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"time"

	"traffic-monitor/internal/replication"
)

func hubInstance(ctx context.Context, db *sql.DB) (string, error) {
	var id string
	err := db.QueryRowContext(ctx, "SELECT value FROM app_settings WHERE key='hub_instance_id'").Scan(&id)
	return id, err
}

func (s *service) handleTime(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}
	q := r.URL.Query()
	waitMS, err := strconv.ParseInt(defaultString(q.Get("waitMs"), "0"), 10, 64)
	if err != nil || waitMS < 0 || waitMS > replication.MaxWait.Milliseconds() {
		writeError(w, 400, errors.New("invalid waitMs"))
		return
	}
	start := time.Now()
	if s.watch.Wait(r.Context(), s.currentTime(), time.Duration(waitMS)*time.Millisecond) != nil {
		return
	}
	result := replication.HubTime{Metering: true, ProtocolVersion: replication.ProtocolVersion}
	result.WaitMS = time.Since(start).Milliseconds()
	result.HubID, err = hubInstance(r.Context(), s.db)
	if err != nil {
		writeError(w, 500, errors.New("cannot identify hub"))
		return
	}
	result.ServerTimeMS = s.currentTime().UnixMilli()
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, result)
}
