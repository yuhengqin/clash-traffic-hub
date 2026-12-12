package storage

import (
	"database/sql"
	"sort"
)

// 已有版本 5 的账期表每个 UTC 日只有一个切点。额外切点独立保存，读取与补传
// 共用同一组不可合并的边界，节点倍率和订阅规则变动也按分钟切段。
const billingSchema = `CREATE TABLE IF NOT EXISTS period_edges (
 day INTEGER NOT NULL, cut INTEGER NOT NULL, PRIMARY KEY(day,cut)
) WITHOUT ROWID;
CREATE VIEW IF NOT EXISTS period_cuts AS
 SELECT day,cut FROM billing_cuts UNION ALL SELECT day,cut FROM period_edges;`

func CutBounds(cuts []int64, at, grain int64) (int64, int64) {
	lo := at / grain * grain
	hi := lo + grain
	n := sort.Search(len(cuts), func(i int) bool { return cuts[i] > at })
	if n > 0 {
		lo = max(lo, cuts[n-1])
	}
	if n < len(cuts) {
		hi = min(hi, cuts[n])
	}
	return lo, hi
}

func dayCuts(tx *sql.Tx, day int64) ([]int64, error) {
	rows, err := tx.Query("SELECT cut FROM period_cuts WHERE day=? ORDER BY cut", day)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var cuts []int64
	for rows.Next() {
		var at int64
		if err = rows.Scan(&at); err != nil {
			return nil, err
		}
		cuts = append(cuts, at)
	}
	return cuts, rows.Err()
}

// 仅重建包含新切点的那一段。细层不再完整时保持原桶，selectRange 会明确
// 标记不可拆分。空桶没有可丢失的数据，提前建好边界便于后续离线补传。
func SplitAt(tx *sql.Tx, l Limits, cut int64) error {
	day, hour := cut/Day*Day, cut/Hour*Hour
	if cut == day || day < l.Day {
		return nil
	}
	cuts, err := dayCuts(tx, day)
	if err != nil {
		return err
	}
	left, right := CutBounds(cuts, cut, Day)
	if left == cut {
		return nil
	}
	if day < l.Hour || cut != hour && hour < l.Minute {
		var exists bool
		if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM rollups WHERE grain=? AND bucket_start>=? AND bucket_start<?)", Day, left, right).Scan(&exists); err != nil || exists {
			return err
		}
	} else {
		if cut != hour {
			a, b := CutBounds(cuts, cut, Hour)
			if _, err = tx.Exec("DELETE FROM rollups WHERE grain=? AND bucket_start>=? AND bucket_start<?", Hour, a, b); err != nil {
				return err
			}
			if _, err = tx.Exec(`INSERT INTO rollups SELECT ?,CASE WHEN bucket_start<? THEN ? ELSE ? END,device_id,path_id,
    SUM(upload),SUM(download),SUM(count) FROM minutes WHERE bucket_start>=? AND bucket_start<? GROUP BY 2,3,4`,
				Hour, cut, a, cut, a, b); err != nil {
				return err
			}
		}
		if _, err = tx.Exec("DELETE FROM rollups WHERE grain=? AND bucket_start>=? AND bucket_start<?", Day, left, right); err != nil {
			return err
		}
		if _, err = tx.Exec(`INSERT INTO rollups SELECT ?,CASE WHEN bucket_start<? THEN ? ELSE ? END,device_id,path_id,
   SUM(upload),SUM(download),SUM(count) FROM rollups WHERE grain=? AND bucket_start>=? AND bucket_start<? GROUP BY 2,3,4`,
			Day, cut, left, cut, Hour, left, right); err != nil {
			return err
		}
	}
	_, err = tx.Exec("INSERT INTO period_edges(day,cut) VALUES(?,?)", day, cut)
	return err
}
