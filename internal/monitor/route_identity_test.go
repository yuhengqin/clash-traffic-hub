package monitor

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestProviderAndRuleIdentityAcrossPaths(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Minute)
	a := newSyncTestService(t, "client", false, now)
	h := newSyncTestService(t, "hub", true, now)
	connectSyncTestAgent(t, a, h.routes())
	payload, err := decodeConnections(strings.NewReader(`{"uploadTotal":60,"downloadTotal":0,"connections":[
 {"id":"a","metadata":{"host":"one.test","process":"curl"},"chains":["node","group"],"providerChains":["p1",""],"rule":"match","upload":10,"download":0},
 {"id":"b","metadata":{"host":"one.test","process":"curl"},"chains":["node","group"],"providerChains":["p2"],"rule":"match","upload":20,"download":0},
 {"id":"c","metadata":{"host":"one.test","process":"curl"},"chains":["node","group"],"providerChains":["p2"],"rule":"other","upload":30,"download":0}]}`))
	mustOK(t, err)
	ctx := context.Background()
	mustOK(t, a.processConnections(ctx, payload))
	at := now.UnixMilli()
	for _, s := range []*service{a, h} {
		got, err := s.queryConnectionDetails(ctx, "process", "curl", "one.test", at, at)
		mustOK(t, err)
		if len(got) != 3 || got[0].RuleGroup != "other" || got[2].Providers[0] != "p1" || got[1].Providers[0] != "p2" || got[1].Chains[0] != "node" {
			t.Fatal(got)
		}
		q, err := s.readTraffic(ctx, at, at, nil)
		mustOK(t, err)
		var p2 int64
		_, err = q.walkPaths(ctx, at, at, 0, 0, "", nil, func(e aggregatedEntry, unplaced bool) error {
			if decodeRoute(e.Chains).Providers[0] == "p2" {
				p2 += e.Upload
			}
			return nil
		})
		q.tx.Rollback()
		mustOK(t, err)
		if p2 != 50 {
			t.Fatal(p2)
		}
		if s == a {
			mustOK(t, a.syncOnce(ctx))
			mustOK(t, a.syncOnce(ctx))
		}
	}
}
