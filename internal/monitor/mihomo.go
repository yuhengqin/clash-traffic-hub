package monitor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

type controllableProxyGroup struct {
	Name string   `json:"name"`
	Type string   `json:"type"`
	Now  string   `json:"now"`
	All  []string `json:"all"`
}

type connection struct {
	ID          string   `json:"id"`
	Upload      int64    `json:"upload"`
	Download    int64    `json:"download"`
	Chains      []string `json:"chains"`
	Rule        string   `json:"rule"`
	RulePayload string   `json:"rulePayload"`
	Metadata    struct {
		SourceIP      string `json:"sourceIP"`
		Host          string `json:"host"`
		DestinationIP string `json:"destinationIP"`
		Process       string `json:"process"`
	} `json:"metadata"`
}

type connectionsResponse struct {
	Connections   []connection `json:"connections"`
	UploadTotal   int64        `json:"uploadTotal"`
	DownloadTotal int64        `json:"downloadTotal"`
}

type mihomoProxyInfo struct {
	Type string   `json:"type"`
	Now  string   `json:"now"`
	All  []string `json:"all"`
}

type mihomoProxiesResponse struct {
	Proxies map[string]mihomoProxyInfo `json:"proxies"`
}

func normalizeProxyGroupType(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "selector", "select":
		return "select"
	case "fallback":
		return "fallback"
	default:
		return ""
	}
}

func (s *service) listControllableProxyGroups(ctx context.Context, settings mihomoSettings) ([]controllableProxyGroup, error) {
	if settings.URL == "" {
		return nil, errors.New("mihomo url is not configured")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, settings.URL+"/proxies", nil)
	if err != nil {
		return nil, err
	}
	if settings.Secret != "" {
		req.Header.Set("Authorization", "Bearer "+settings.Secret)
	}

	client := s.client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status %d", resp.StatusCode)
	}

	var payload mihomoProxiesResponse
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, err
	}

	groups := make([]controllableProxyGroup, 0)
	for name, proxy := range payload.Proxies {
		groupType := normalizeProxyGroupType(proxy.Type)
		if groupType == "" {
			continue
		}

		groups = append(groups, controllableProxyGroup{
			Name: name,
			Type: groupType,
			Now:  strings.TrimSpace(proxy.Now),
			All:  append([]string(nil), proxy.All...),
		})
	}

	sort.Slice(groups, func(i, j int) bool {
		return groups[i].Name < groups[j].Name
	})

	return groups, nil
}

func (s *service) switchProxyGroup(ctx context.Context, settings mihomoSettings, group controllableProxyGroup, targetProxy string) error {
	group.Type = normalizeProxyGroupType(group.Type)
	if group.Type == "" {
		return errors.New("proxy group type is not controllable")
	}

	targetProxy = strings.TrimSpace(targetProxy)
	if targetProxy == "" {
		return errors.New("target proxy is required")
	}
	if !containsString(group.All, targetProxy) {
		return fmt.Errorf("target proxy %q is not available in group %q", targetProxy, group.Name)
	}

	body, err := json.Marshal(map[string]string{"name": targetProxy})
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPut, settings.URL+"/proxies/"+url.PathEscape(group.Name), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if settings.Secret != "" {
		req.Header.Set("Authorization", "Bearer "+settings.Secret)
	}

	client := s.client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}

	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("unexpected status %d", resp.StatusCode)
	}
	return nil
}

func (s *service) fetchConnections(ctx context.Context, settings mihomoSettings) (*connectionsResponse, error) {
	if settings.URL == "" {
		return nil, errors.New("mihomo url is not configured")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, settings.URL+"/connections", nil)
	if err != nil {
		return nil, err
	}

	if settings.Secret != "" {
		req.Header.Set("Authorization", "Bearer "+settings.Secret)
	}

	client := s.client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status %d", resp.StatusCode)
	}

	var payload connectionsResponse
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, err
	}

	return &payload, nil
}
