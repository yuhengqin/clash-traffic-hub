package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"traffic-monitor/internal/replication"
)

type reportedProvider struct {
	Device  string `json:"device"`
	Fetched int64  `json:"fetched"`
	replication.ProviderUsage
}
type providerWire struct {
	Vehicle string    `json:"vehicleType"`
	Updated time.Time `json:"updatedAt"`
	Info    *struct {
		Upload   *int64 `json:"upload"`
		Download *int64 `json:"download"`
		Total    int64  `json:"total"`
		Expire   int64  `json:"expire"`
	} `json:"subscriptionInfo"`
}

func (s *service) runProviders(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Minute)
	defer ticker.Stop()
	for {
		// 部分控制器没有订阅接口，失败仅影响这份可选对照数据。
		s.refreshProviders(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-s.providerChanged:
		}
	}
}

func (s *service) refreshProviders(ctx context.Context) error {
	s.mu.Lock()
	s.providerRequest++
	ticket := s.providerRequest
	cfg, gen := s.mihomoSettings, s.controllerGeneration
	s.mu.Unlock()
	if cfg.URL == "" {
		return nil
	}
	items, fetchErr := s.controllerProviders(ctx, cfg)
	snap := replication.ProviderSnapshot{Items: items}
	if id := s.cfg.FlClashProfileID; id > 0 {
		// 两类数据独立。缺失或已切换的本机配置必须撤下旧报告，不能阻断流量上报。
		var err error
		snap.FlClash, err = readFlClash(ctx, id, cfg.URL)
		if err != nil && fetchErr == nil {
			fetchErr = err
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if gen != s.controllerGeneration || ticket != s.providerRequest {
		return errors.New("采集地址已变化，请重试")
	}
	if fetchErr == nil || s.cfg.FlClashProfileID > 0 {
		snap.Fetched = s.currentTime().UnixMilli()
		s.setProvidersLocked(localDeviceID(s.deviceID), &snap)
	}
	s.providerUnavailable = fetchErr != nil
	return fetchErr
}

func (s *service) controllerProviders(ctx context.Context, cfg mihomoSettings) ([]replication.ProviderUsage, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cfg.URL+"/providers/proxies", nil)
	if err != nil {
		return nil, err
	}
	if cfg.Secret != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.Secret)
	}
	client := http.Client{Timeout: 10 * time.Second}
	if s.client != nil {
		client = *s.client
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	unavailable := errors.New("控制器暂未提供可用的订阅信息")
	if resp.StatusCode != http.StatusOK {
		return nil, unavailable
	}
	var payload struct {
		Providers map[string]providerWire `json:"providers"`
	}
	limit := &io.LimitedReader{R: resp.Body, N: 16 << 20}
	dec := json.NewDecoder(limit)
	if dec.Decode(&payload) != nil || dec.Decode(new(json.RawMessage)) != io.EOF || limit.N <= 0 || payload.Providers == nil {
		return nil, unavailable
	}
	snap := replication.ProviderSnapshot{Fetched: s.currentTime().UnixMilli(), Items: []replication.ProviderUsage{}}
	for name, p := range payload.Providers {
		// Compatible 是策略组生成的兼容条目，不能用来识别订阅。
		if strings.EqualFold(p.Vehicle, "Compatible") || name == "default" || strings.Contains(name, "://") || strings.TrimSpace(name) == "" {
			continue
		}
		item := replication.ProviderUsage{Name: name}
		if !p.Updated.IsZero() {
			item.Updated = p.Updated.UnixMilli()
		}
		if v := p.Info; v != nil {
			if v.Upload != nil && v.Download != nil && *v.Upload >= 0 && *v.Download >= 0 && *v.Upload <= replication.MaxMinuteBytes-*v.Download {
				used := *v.Upload + *v.Download
				item.Used = &used
			}
			if v.Total > 0 {
				item.Total = &v.Total
			}
			if v.Expire > 0 && v.Expire <= 253402300799 {
				item.Expire = v.Expire * 1000
			}
		}
		snap.Items = append(snap.Items, item)
	}
	if !snap.Valid() {
		return nil, unavailable
	}
	sort.Slice(snap.Items, func(i, j int) bool { return snap.Items[i].Name < snap.Items[j].Name })
	return snap.Items, nil
}

func (s *service) setProvidersLocked(device string, p *replication.ProviderSnapshot) {
	if s.providers == nil {
		s.providers = map[string]*replication.ProviderSnapshot{}
	}
	s.providers[device] = p
}

func (s *service) profileReports() map[string]*replication.FlClashUsage {
	s.mu.Lock()
	defer s.mu.Unlock()
	reports := map[string]*replication.FlClashUsage{}
	for device, snap := range s.providers {
		if snap.FlClash != nil {
			reports[device] = snap.FlClash
		}
	}
	return reports
}

func (s *service) providerReports() []reportedProvider {
	s.mu.Lock()
	defer s.mu.Unlock()
	reports := []reportedProvider{}
	for device, snap := range s.providers {
		for _, item := range snap.Items {
			reports = append(reports, reportedProvider{Device: device, Fetched: snap.Fetched, ProviderUsage: item})
		}
	}
	sort.Slice(reports, func(i, j int) bool {
		a, b := reports[i], reports[j]
		if a.Name == b.Name {
			if a.Fetched == b.Fetched {
				return a.Device < b.Device
			}
			return a.Fetched > b.Fetched
		}
		return a.Name < b.Name
	})
	return reports
}
func (s *service) handleProviders(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		writeMethodNotAllowed(w)
		return
	}
	if r.Method == http.MethodPost {
		if err := s.refreshProviders(r.Context()); err != nil {
			if errors.Is(err, errProfileUnavailable) {
				writeError(w, 502, errProfileUnavailable)
			} else {
				writeError(w, 502, errors.New("无法读取本机订阅，请检查控制器是否支持订阅信息"))
			}
			return
		}
	}
	s.mu.Lock()
	failed := s.providerUnavailable
	s.mu.Unlock()
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]any{"sources": s.providerReports(), "profiles": s.profileReports(), "unavailable": failed})
}
