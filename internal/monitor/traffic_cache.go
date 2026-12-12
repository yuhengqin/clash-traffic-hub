package monitor

import (
	"context"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// 只复用通过路由鉴权的流量 GET。目录、设置和控制接口不参与共享。
const (
	maxHistoryItems = 16
	maxHistoryRows  = 1024
	maxLabelBytes   = 128 << 10
	historyTTL      = time.Minute
)

type trafficReads struct {
	mu      sync.Mutex
	running map[string]*trafficCall
	history map[string]historyResult
}

type trafficCall struct {
	done    chan struct{}
	end     int64
	cancel  context.CancelFunc
	waiters int
	result  *trafficResult
}

type historyResult struct {
	end    int64
	until  time.Time
	result *trafficResult
}

// 共享不可变的查询结果，直接编码到各自的连接，避免再复制一份完整 JSON。
type trafficResult struct {
	status int
	data   any
}

func (p trafficResult) send(w http.ResponseWriter) {
	if err, ok := p.data.(error); ok {
		writeError(w, p.status, err)
		return
	}
	writeJSON(w, p.status, p.data)
}

// 避免保留大列表或带地址与代理链的连接明细。
func (p trafficResult) cacheable() bool {
	if p.status != http.StatusOK {
		return false
	}
	switch v := p.data.(type) {
	case []trendPoint:
		return len(v) <= maxHistoryRows
	case []aggregatedData:
		if len(v) > maxHistoryRows {
			return false
		}
		n := 0
		for _, row := range v {
			n += len(row.Label)
		}
		return n <= maxLabelBytes
	}
	return false
}

// 补传以实际落点为准。设备集合、配置、保留边界改变或清空时传 0。
// 旧快照仍可完成原请求，之后的请求不会加入它，旧结果也不能重新入缓存。
func (g *trafficReads) invalidate(since int64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for key, c := range g.running {
		if c.end == 0 || c.end >= since {
			delete(g.running, key)
		}
	}
	for key, item := range g.history {
		if item.end >= since {
			delete(g.history, key)
		}
	}
}

func (g *trafficReads) leave(key string, c *trafficCall) {
	g.mu.Lock()
	defer g.mu.Unlock()
	c.waiters--
	if c.waiters == 0 {
		if g.running[key] == c {
			delete(g.running, key)
		}
		c.cancel()
	}
}

func (g *trafficReads) finish(key string, c *trafficCall, now time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	defer close(c.done)
	defer c.cancel()
	if g.running[key] != c {
		return
	}
	delete(g.running, key)
	if c.end <= 0 || c.result == nil || !c.result.cacheable() {
		return
	}
	if g.history == nil {
		g.history = make(map[string]historyResult)
	}
	if len(g.history) >= maxHistoryItems {
		var oldest string
		for k, item := range g.history {
			if oldest == "" || item.until.Before(g.history[oldest].until) {
				oldest = k
			}
		}
		delete(g.history, oldest)
	}
	g.history[key] = historyResult{c.end, now.Add(historyTTL), c.result}
}

func (s *service) shareTraffic(next func(*http.Request) trafficResult) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeMethodNotAllowed(w)
			return
		}
		if len(r.URL.RawQuery) > 4096 {
			next(r).send(w)
			return
		}
		ctx := r.Context()
		if ctx.Err() != nil {
			return
		}
		now := s.currentTime()
		key := r.URL.Path + "?" + r.URL.RawQuery
		end := parseInt64(r.URL.Query().Get("end"), 0)
		// 账期和比较还依赖当前补传状态，与实时区间一样只合并在途请求。
		if r.URL.Path == "/api/traffic/plan" || r.URL.Path == "/api/traffic/explore" || r.URL.Path == "/api/traffic/insights" || end >= now.Truncate(time.Minute).UnixMilli() {
			key += "\x00" + strconv.FormatInt(now.UnixMilli()/minuteMS, 10)
			end = 0
		}
		g := &s.reads
		g.mu.Lock()
		if item, ok := g.history[key]; ok {
			if end > 0 && now.Before(item.until) {
				g.mu.Unlock()
				item.result.send(w)
				return
			}
			delete(g.history, key)
		}
		if c := g.running[key]; c != nil {
			c.waiters++
			g.mu.Unlock()
			select {
			case <-ctx.Done():
				g.leave(key, c)
			case <-c.done:
				if ctx.Err() == nil {
					if c.result == nil {
						writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "查询中断，请重新加载"})
						return
					}
					c.result.send(w)
				}
			}
			return
		}
		// 首个请求断开时仍可有其他等待者。最后一个等待者退出才中断 SQL。
		shared, cancel := context.WithCancel(context.WithoutCancel(ctx))
		c := &trafficCall{done: make(chan struct{}), cancel: cancel, waiters: 1, end: end}
		if g.running == nil {
			g.running = make(map[string]*trafficCall)
		}
		g.running[key] = c
		g.mu.Unlock()
		stop := context.AfterFunc(ctx, func() { g.leave(key, c) })
		func() {
			defer stop()
			defer g.finish(key, c, now)
			res := next(r.WithContext(shared))
			if shared.Err() == nil {
				c.result = &res
			}
		}()
		if ctx.Err() == nil && c.result != nil {
			c.result.send(w)
		}
	}
}
