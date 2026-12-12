package monitor

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"traffic-monitor/internal/storage"
)

// 首次配置可按当前规则估算保留期内的历史。后续规则仅从下个分钟边界生效。
// 账期日历固定，改变重置方式请停用旧套餐、建立独立的新套餐。
type subscriptionRule struct {
	Reading    *subscriptionReading `json:"reading,omitempty"`
	AllProxies bool                 `json:"allProxies,omitempty"`
	FlClash    bool                 `json:"flClash,omitempty"`
	Name       string               `json:"name"`
	Active     bool                 `json:"active"`
	Quota      int64                `json:"quotaBytes,omitempty"`
	Include    []string             `json:"include"`
	Providers  []string             `json:"providers"`
	Rates      map[string]int64     `json:"rates"`
}
type subscriptionChange struct {
	From int64 `json:"from"`
	subscriptionRule
}
type subscriptionCalendar struct {
	Device   string `json:"device,omitempty"`
	ID       int64  `json:"id"`
	ResetDay int    `json:"resetDay"`
	TimeZone string `json:"timeZone"`
	Since    int64  `json:"since"`
}
type subscription struct {
	subscriptionCalendar
	Changes []subscriptionChange `json:"changes"`
}
type subscriptionBook struct {
	Revision int64          `json:"revision"`
	Plans    []subscription `json:"plans"`
}
type subscriptionEdit struct {
	Revision int64 `json:"revision"`
	subscriptionCalendar
	subscriptionRule
}

func loadSubscriptions(ctx context.Context, tx *sql.Tx) (subscriptionBook, error) {
	b := subscriptionBook{Plans: []subscription{}}
	var raw string
	err := tx.QueryRowContext(ctx, "SELECT value FROM app_settings WHERE key='subscriptions'").Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return b, nil
	}
	if err != nil {
		return b, err
	}
	if err = json.Unmarshal([]byte(raw), &b); err != nil {
		return b, err
	}
	for _, p := range b.Plans {
		if len(p.Changes) == 0 || p.ID < 1 {
			return b, errors.New("套餐规则记录不完整")
		}
	}
	return b, nil
}
func (c subscriptionCalendar) schedule() (*billingPlan, error) {
	if c.TimeZone == "" || c.TimeZone == "Local" || c.ResetDay < 0 || c.ResetDay > 31 {
		return nil, errors.New("请检查重置日和时区")
	}
	loc, err := time.LoadLocation(c.TimeZone)
	if err != nil {
		return nil, errors.New("无法识别套餐时区")
	}
	return &billingPlan{ResetDay: c.ResetDay, TimeZone: c.TimeZone, loc: loc}, nil
}
func (e subscriptionEdit) validate(now int64) error {
	calendar, err := e.schedule()
	if err != nil {
		return err
	}
	if (e.ResetDay == 0 && (e.Since <= 0 || e.Since > now || e.Since%minuteMS != 0)) || (e.ResetDay != 0 && e.Since != 0) {
		return errors.New("不重置的套餐需要有效的起算时间")
	}
	name := func(s string) bool {
		return s != "" && s == strings.TrimSpace(s) && len(s) <= 512 && !strings.ContainsAny(s, "\r\n\x00") && !strings.Contains(s, "://")
	}
	if !name(e.Name) || e.Quota < 0 || (e.Quota == 0 && !e.AllProxies) || e.Quota > 1<<53-1 || e.ID < 0 {
		return errors.New("请填写套餐名称和有效额度")
	}
	if e.Device == "all" || e.Device != normalizeDeviceQuery(e.Device) {
		return errors.New("请选择有效的计入设备")
	}
	filterCount := len(e.Include) + len(e.Providers)
	if r := e.Reading; r != nil {
		if !e.AllProxies || e.FlClash || e.ResetDay == 0 || e.Quota <= 0 {
			return errors.New("手动校准需要单设备的全部代理流量、月度额度和重置日，不能同时使用 FlClash 报告")
		}
		if r.Used == nil || *r.Used < 0 || *r.Used > 1<<53-1 {
			return errors.New("请填写有效的本期已用量，未使用可填 0")
		}
		if r.At <= 0 || r.At%minuteMS != 0 || r.At > now || r.At < calendar.cycles(time.UnixMilli(now)).Current {
			return errors.New("校准时间须在本周期内，且不能晚于当前时间")
		}
	}
	if e.FlClash && !e.AllProxies {
		return errors.New("FlClash 的订阅报告只能与单设备全部代理流量对照")
	}
	if e.AllProxies && (e.Device == "" || filterCount != 0) {
		return errors.New("计入全部代理流量时，请指定一台设备并清空订阅和节点筛选")
	}
	if (!e.AllProxies && filterCount == 0) || filterCount > 256 || len(e.Rates) > 256 {
		return errors.New("请填写订阅来源或计入的节点和策略组，最多 256 项")
	}
	for _, list := range [][]string{e.Include, e.Providers} {
		seen := map[string]bool{}
		for _, n := range list {
			if !name(n) || seen[n] {
				return errors.New("订阅、节点和策略组名称须有效且不能重复")
			}
			seen[n] = true
		}
	}
	for n, v := range e.Rates {
		if !name(n) || v < 1 || v > 100000 {
			return errors.New("节点倍率应为 0.001 至 100")
		}
	}
	return nil
}
func (s *service) prepareSubscriptionCuts(tx *sql.Tx, book subscriptionBook, l storage.Limits, now int64) error {
	for _, p := range book.Plans {
		if p.ResetDay == 0 {
			if err := storage.SplitAt(tx, l, p.Since); err != nil {
				return err
			}
			continue
		}
		calendar, err := p.schedule()
		if err != nil {
			return err
		}
		if err = s.prepareCuts(tx, calendar, l, now); err != nil {
			return err
		}
	}
	return nil
}
func (s *service) saveSubscription(ctx context.Context, e subscriptionEdit) (int, error) {
	s.controlMu.Lock()
	defer s.controlMu.Unlock()
	s.trafficMu.Lock()
	defer s.trafficMu.Unlock()
	now := s.currentTime().UnixMilli()
	if err := e.validate(now); err != nil {
		return 400, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 500, err
	}
	defer tx.Rollback()
	book, err := loadSubscriptions(ctx, tx)
	if err != nil {
		return 500, err
	}
	if book.Revision != e.Revision {
		return 409, errors.New("套餐刚被修改，请重新打开后核对")
	}
	if e.Device != "" {
		var found bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM devices WHERE device_id=?)", e.Device).Scan(&found); err != nil {
			return 500, err
		}
		if !found {
			return 400, errors.New("找不到这台设备，请刷新后重新选择")
		}
	}
	l, err := storage.ReadLimitsContext(ctx, tx)
	if err != nil {
		return 500, err
	}
	var item *subscription
	for i := range book.Plans {
		p := &book.Plans[i]
		if p.ID == e.ID {
			item = p
			continue
		}
		if p.Changes[len(p.Changes)-1].Name == e.Name {
			return 400, errors.New("套餐名称已存在")
		}
	}
	if e.ID == 0 {
		if len(book.Plans) >= 32 {
			return 400, errors.New("最多可配置 32 个套餐")
		}
		e.ID = int64(len(book.Plans) + 1)
		book.Plans = append(book.Plans, subscription{subscriptionCalendar: e.subscriptionCalendar, Changes: []subscriptionChange{{From: 0, subscriptionRule: e.subscriptionRule}}})
	} else {
		if item == nil {
			return 404, errors.New("找不到此套餐")
		}
		if item.subscriptionCalendar != e.subscriptionCalendar {
			return 400, errors.New("已有套餐的设备范围和账期不能修改，请新建套餐")
		}
		from := now/minuteMS*minuteMS + minuteMS
		latest := item.Changes[len(item.Changes)-1].From
		if latest > from {
			return 409, errors.New("设备时钟早于最近的规则生效时间，请核对系统时间")
		}
		if latest == from {
			item.Changes = item.Changes[:len(item.Changes)-1]
		}
		item.Changes = append(item.Changes, subscriptionChange{From: from, subscriptionRule: e.subscriptionRule})
		for len(item.Changes) > 1 && item.Changes[1].From <= l.Day {
			item.Changes = item.Changes[1:]
		}
		if err = storage.SplitAt(tx, l, from); err != nil {
			return 500, err
		}
	}
	if e.Reading != nil {
		if err = storage.SplitAt(tx, l, e.Reading.At+minuteMS); err != nil {
			return 500, err
		}
	}
	if err = s.prepareSubscriptionCuts(tx, book, l, now); err != nil {
		return 500, err
	}
	book.Revision++
	raw, err := json.Marshal(book)
	if err != nil {
		return 500, err
	}
	if err = storeInTx(tx, nil, map[string]string{"subscriptions": string(raw)}); err != nil {
		return 500, err
	}
	if err = tx.Commit(); err != nil {
		return 500, err
	}
	s.reads.invalidate(0)
	return 200, nil
}

func (s *service) handleSubscriptions(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	switch r.Method {
	case http.MethodGet:
		tx, err := s.db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
		if err != nil {
			writeError(w, 500, errors.New("无法读取套餐配置"))
			return
		}
		defer tx.Rollback()
		book, err := loadSubscriptions(r.Context(), tx)
		if err != nil {
			writeError(w, 500, errors.New("无法读取套餐配置"))
			return
		}
		writeJSON(w, 200, book)
	case http.MethodPut:
		var e subscriptionEdit
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(&e) != nil || dec.Decode(new(json.RawMessage)) != io.EOF {
			writeError(w, 400, errors.New("请检查套餐格式"))
			return
		}
		code, err := s.saveSubscription(r.Context(), e)
		if err != nil {
			policyError(w, code, err)
			return
		}
		writeJSON(w, 200, map[string]any{"revision": e.Revision + 1})
	default:
		writeMethodNotAllowed(w)
	}
}
