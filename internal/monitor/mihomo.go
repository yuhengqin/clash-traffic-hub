package monitor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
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
	ProviderChains []string `json:"providerChains"`
	ID             string   `json:"id"`
	Upload         int64    `json:"upload"`
	Download       int64    `json:"download"`
	Chains         []string `json:"chains"`
	Rule           string   `json:"rule"`
	RulePayload    string   `json:"rulePayload"`
	Metadata       struct {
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

var errControllerDenied = errors.New("Mihomo 拒绝访问，请检查控制器密钥和访问权限")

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

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, errControllerDenied
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status %d", resp.StatusCode)
	}

	return decodeConnections(resp.Body)
}

// 只有完整快照能更新基线。空数组表示连接全部关闭，缺失或 null 无法证明这一点。
func decodeConnections(r io.Reader) (*connectionsResponse, error) {
	decoder := json.NewDecoder(r)
	open, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	if open != json.Delim('{') {
		return nil, errors.New("连接快照必须是对象")
	}

	var upload, download *int64
	var connections []connection
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		name, _ := key.(string)
		switch {
		case strings.EqualFold(name, "uploadTotal"):
			err = decoder.Decode(&upload)
		case strings.EqualFold(name, "downloadTotal"):
			err = decoder.Decode(&download)
		case strings.EqualFold(name, "connections"):
			connections, err = decodeConnectionList(decoder)
		default:
			err = decoder.Decode(new(json.RawMessage))
		}
		if err != nil {
			return nil, err
		}
	}
	if _, err := decoder.Token(); err != nil {
		return nil, err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, errors.New("连接快照包含多余内容")
	}
	if connections == nil {
		return nil, errors.New("缺少有效的 connections 数组")
	}
	if upload == nil || download == nil || *upload < 0 || *download < 0 {
		return nil, errors.New("连接快照缺少有效的总流量计数")
	}
	return &connectionsResponse{UploadTotal: *upload, DownloadTotal: *download, Connections: connections}, nil
}

// 逐条解码，不让 Decoder 缓存整个响应。校验完成前不向采集器交付部分结果。
func decodeConnectionList(decoder *json.Decoder) ([]connection, error) {
	open, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	if open != json.Delim('[') {
		return nil, errors.New("缺少有效的 connections 数组")
	}
	type wireConnection struct {
		connection
		Upload   *int64 `json:"upload"`
		Download *int64 `json:"download"`
	}
	list := make([]connection, 0)
	var row wireConnection
	for decoder.More() {
		row = wireConnection{}
		if err := decoder.Decode(&row); err != nil {
			return nil, err
		}
		if strings.TrimSpace(row.ID) == "" || row.Upload == nil || row.Download == nil || *row.Upload < 0 || *row.Download < 0 {
			return nil, fmt.Errorf("第 %d 条连接缺少有效标识或流量计数", len(list)+1)
		}
		row.connection.Upload, row.connection.Download = *row.Upload, *row.Download
		if len(list) == cap(list) {
			// connection 较大，成倍扩容可减少大快照的重复拷贝。
			list = slices.Grow(list, len(list)+1)
		}
		list = append(list, row.connection)
	}
	if _, err := decoder.Token(); err != nil {
		return nil, err
	}
	seen := make(map[string]struct{}, len(list))
	for i := range list {
		id := list[i].ID
		if _, exists := seen[id]; exists {
			return nil, errors.New("连接快照包含重复标识")
		}
		seen[id] = struct{}{}
	}
	return list, nil
}
