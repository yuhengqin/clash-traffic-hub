package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"time"
)

const (
	Minute = int64(time.Minute / time.Millisecond)
	Hour   = 60 * Minute
	Day    = 24 * Hour
)

type Limits struct{ Minute, Hour, Day int64 }
type reader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func ReadLimits(db reader) (Limits, error) {
	return ReadLimitsContext(context.Background(), db)
}

func ReadLimitsContext(ctx context.Context, db reader) (Limits, error) {
	var l Limits
	err := db.QueryRowContext(ctx, "SELECT minute_start,hour_start,day_start FROM retention").Scan(&l.Minute, &l.Hour, &l.Day)
	return l, err
}

type Path struct{ Source, Host, Process, Outbound, Chains, Rule string }
type Values struct{ Upload, Download, Count int64 }
type Row struct {
	Device, Destination    string
	NeedsAck               bool
	Start, Origin, Version int64
	Path                   Path
	Values
}

type observedHour struct {
	device string
	hour   int64
}

// Writer 的字典缓存与预编译语句只在本次事务内有效。
type Writer struct {
	tx          *sql.Tx
	Limits      Limits
	labels      map[string]int64
	paths       map[Path]int64
	cuts        map[int64]int64
	observed    map[observedHour]int64
	insertFirst bool
	stmts       map[string]*sql.Stmt
}

func NewWriter(tx *sql.Tx) (*Writer, error) {
	l, err := ReadLimits(tx)
	if err != nil {
		return nil, err
	}
	return &Writer{
		tx: tx, Limits: l, labels: make(map[string]int64), paths: make(map[Path]int64),
		cuts: make(map[int64]int64), observed: make(map[observedHour]int64), stmts: make(map[string]*sql.Stmt),
	}, nil
}

func (w *Writer) statement(q string) (*sql.Stmt, error) {
	if s := w.stmts[q]; s != nil {
		return s, nil
	}
	s, err := w.tx.Prepare(q)
	if err == nil {
		w.stmts[q] = s
	}
	return s, err
}

func (w *Writer) exec(q string, args ...any) error {
	s, err := w.statement(q)
	if err != nil {
		return err
	}
	_, err = s.Exec(args...)
	return err
}

// 默认只查询已有字典项。连续遇到新值时先尝试插入，冲突后恢复查询优先。
// 只在确实插入一行时使用 LastInsertId，避免误用连接上一次插入的 ID。
func (w *Writer) intern(sel, insert string, args ...any) (int64, error) {
	lookup := func() (int64, error) {
		s, err := w.statement(sel)
		if err != nil {
			return 0, err
		}
		var id int64
		err = s.QueryRow(args...).Scan(&id)
		return id, err
	}
	if !w.insertFirst {
		id, err := lookup()
		if err != sql.ErrNoRows {
			return id, err
		}
	}
	s, err := w.statement(insert)
	if err != nil {
		return 0, err
	}
	result, err := s.Exec(args...)
	if err != nil {
		return 0, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	w.insertFirst = n == 1
	if w.insertFirst {
		return result.LastInsertId()
	}
	return lookup()
}

func (w *Writer) label(v string) (int64, error) {
	if id := w.labels[v]; id != 0 {
		return id, nil
	}
	id, err := w.intern("SELECT id FROM labels WHERE value=?", "INSERT INTO labels(value) VALUES(?) ON CONFLICT(value) DO NOTHING", v)
	if err == nil {
		w.labels[v] = id
	}
	return id, err
}
func (w *Writer) path(p Path) (int64, error) {
	if id := w.paths[p]; id != 0 {
		return id, nil
	}
	var args [6]any
	for i, v := range [...]string{p.Source, p.Host, p.Process, p.Outbound, p.Chains, p.Rule} {
		id, err := w.label(v)
		if err != nil {
			return 0, err
		}
		args[i] = id
	}
	id, err := w.intern("SELECT id FROM paths WHERE (source,host,process,outbound,chains,rule)=(?,?,?,?,?,?)",
		"INSERT INTO paths(source,host,process,outbound,chains,rule) VALUES(?,?,?,?,?,?) ON CONFLICT DO NOTHING", args[:]...)
	if err == nil {
		w.paths[p] = id
	}
	return id, err
}

func (w *Writer) Observe(device string, start int64) error {
	if start < w.Limits.Day {
		return nil
	}
	key := observedHour{device, start / Hour * Hour}
	bit := int64(1) << (start / Minute % 60)
	if w.observed[key]&bit != 0 {
		return nil
	}
	if err := w.exec(`INSERT INTO observations VALUES(?,?,?) ON CONFLICT DO UPDATE SET mask=mask|excluded.mask
 WHERE (mask & excluded.mask)=0`, key.hour, device, bit); err != nil {
		return err
	}
	w.observed[key] |= bit
	return nil
}

// 同一原始分钟内各维度独立取累计最大值。分钟淘汰后仍可使用同一份收据。
func (w *Writer) delta(row Row) (Values, error) {
	raw, err := json.Marshal([7]string{row.Path.Source, row.Path.Host, row.Destination, row.Path.Process, row.Path.Outbound, row.Path.Chains, row.Path.Rule})
	if err != nil {
		return Values{}, err
	}
	key := sha256.Sum256(raw)
	s, err := w.statement("SELECT upload,download,count FROM receipts WHERE minute_id=? AND fingerprint=?")
	if err != nil {
		return Values{}, err
	}
	var prev Values
	err = s.QueryRow(row.Origin, key[:]).Scan(&prev.Upload, &prev.Download, &prev.Count)
	if err != nil && err != sql.ErrNoRows {
		return Values{}, err
	}
	v := Values{max(0, row.Upload-prev.Upload), max(0, row.Download-prev.Download), max(0, row.Count-prev.Count)}
	if v == (Values{}) {
		return v, nil
	}
	return v, w.exec(`INSERT INTO receipts VALUES(?,?,?,?,?) ON CONFLICT DO UPDATE SET
 upload=upload+excluded.upload,download=download+excluded.download,count=count+excluded.count`, row.Origin, key[:], v.Upload, v.Download, v.Count)
}

func (w *Writer) Add(row Row) error {
	if err := w.Observe(row.Device, row.Start); err != nil {
		return err
	}
	if row.Origin != 0 {
		v, err := w.delta(row)
		if err != nil || v == (Values{}) {
			return err
		}
		row.Values = v
	}
	path, err := w.path(row.Path)
	if err != nil {
		return err
	}
	// Agent 即使在保留期之外也要能先写入本地待发记录。
	if row.Start >= w.Limits.Minute || row.Version > 0 {
		dest, err := w.label(row.Destination)
		if err != nil {
			return err
		}
		if err = w.exec(`INSERT INTO minutes VALUES(?,?,?,?,?,?,?,?,?,?)
   ON CONFLICT(bucket_start,device_id,path_id,destination,agent_minute_id) DO UPDATE SET
   upload=upload+excluded.upload,download=download+excluded.download,count=count+excluded.count,sync_ver=excluded.sync_ver,needs_ack=MAX(needs_ack,excluded.needs_ack)`,
			row.Start, row.Device, path, dest, row.Origin, row.Upload, row.Download, row.Count, row.Version, row.NeedsAck); err != nil {
			return err
		}
	}
	if row.Start < w.Limits.Day {
		return nil
	}
	day := row.Start / Day * Day
	cut, ok := w.cuts[day]
	if !ok {
		err = w.tx.QueryRow("SELECT cut FROM billing_cuts WHERE day=?", day).Scan(&cut)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		w.cuts[day] = cut
	}
	for _, grain := range []int64{Day, Hour} {
		if grain == Hour && row.Start < w.Limits.Hour {
			continue
		}
		at := row.Start / grain * grain
		if row.Start >= cut {
			at = max(at, cut)
		}
		if err = w.exec(`INSERT INTO rollups VALUES(?,?,?,?,?,?,?) ON CONFLICT DO UPDATE SET
   upload=upload+excluded.upload,download=download+excluded.download,count=count+excluded.count`,
			grain, at, row.Device, path, row.Upload, row.Download, row.Count); err != nil {
			return err
		}
	}
	return nil
}

// Place 在首次接收时固定校时结果，查重早于保留期判断。重试即使跨日，
// 也不能移动既有记录或将已经退休的原始分钟带回保留区间。
func (w *Writer) Place(device, epoch string, original, corrected, oldest int64) (int64, int64, error) {
	lookup, err := w.statement(`SELECT id,bucket_start FROM agent_minutes
  WHERE device_id=? AND epoch=? AND agent_bucket_start=?`)
	if err != nil {
		return 0, 0, err
	}
	var id, start int64
	err = lookup.QueryRow(device, epoch, original).Scan(&id, &start)
	if err != sql.ErrNoRows {
		return id, start, err
	}
	retired, err := w.statement(`SELECT EXISTS(SELECT 1 FROM retired WHERE device_id=? AND epoch=? AND hour=? AND mask&?<>0)`)
	if err != nil {
		return 0, 0, err
	}
	var gone bool
	if err = retired.QueryRow(device, epoch, original/Hour, 1<<(original/Minute%60)).Scan(&gone); err != nil || gone {
		return 0, 0, err
	}
	if corrected < oldest {
		return 0, 0, Retire(w.tx, device, epoch, original)
	}
	insert, err := w.statement(`INSERT INTO agent_minutes(device_id,epoch,agent_bucket_start,bucket_start)
  VALUES(?,?,?,?) RETURNING id`)
	if err != nil {
		return 0, 0, err
	}
	err = insert.QueryRow(device, epoch, original, corrected).Scan(&id)
	return id, corrected, err
}
