package monitor

import (
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"

	"traffic-monitor/internal/replication"
)

// 看板只能读，设备凭据只可校时与上报本机。Hub 仅加载高熵访问令牌的摘要。
type accessList struct {
	viewer [sha256.Size]byte
	agents map[string][sha256.Size]byte
}

func loadAccess(path string) (*accessList, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, errors.New("无法打开局域网访问配置")
	}
	defer f.Close()
	var cfg struct {
		Viewer string            `json:"viewerSHA256"`
		Agents map[string]string `json:"agentsSHA256"`
	}
	dec := json.NewDecoder(io.LimitReader(f, 1<<20))
	dec.DisallowUnknownFields()
	invalid := errors.New("请检查访问配置中的设备 ID 和唯一的 SHA-256 令牌摘要")
	if stat, err := f.Stat(); err != nil || !stat.Mode().IsRegular() || stat.Size() > 1<<20 {
		return nil, invalid
	}
	if dec.Decode(&cfg) != nil || dec.Decode(new(json.RawMessage)) != io.EOF || cfg.Agents == nil {
		return nil, invalid
	}
	acl := &accessList{agents: map[string][sha256.Size]byte{}}
	seen := map[[sha256.Size]byte]bool{}
	parse := func(raw string) ([sha256.Size]byte, bool) {
		var value [sha256.Size]byte
		b, err := hex.DecodeString(raw)
		if err != nil || len(b) != len(value) {
			return value, false
		}
		copy(value[:], b)
		if seen[value] || value == sha256.Sum256(nil) {
			return value, false
		}
		seen[value] = true
		return value, true
	}
	var ok bool
	if acl.viewer, ok = parse(cfg.Viewer); !ok {
		return nil, invalid
	}
	for id, raw := range cfg.Agents {
		digest, ok := parse(raw)
		if !ok || id == "" || id == "all" || id != replication.NormalizeDeviceID(id) {
			return nil, invalid
		}
		acl.agents[id] = digest
	}
	return acl, nil
}

func (cfg *config) loadAccessSettings() error {
	cert, key := os.Getenv("TRAFFIC_MONITOR_TLS_CERT"), os.Getenv("TRAFFIC_MONITOR_TLS_KEY")
	if cert != "" || key != "" {
		pair, err := tls.LoadX509KeyPair(cert, key)
		if err != nil {
			return errors.New("请检查 HTTPS 证书和私钥文件")
		}
		cfg.TLS = &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12}
	}
	if file := os.Getenv("TRAFFIC_MONITOR_ACCESS_FILE"); file != "" {
		if !cfg.HubMode || cfg.TLS == nil {
			return errors.New("局域网令牌验证要求设置 Hub 模式及 HTTPS 证书和私钥")
		}
		acl, err := loadAccess(file)
		if err != nil {
			return err
		}
		cfg.Access = acl
	}
	if file := os.Getenv("TRAFFIC_MONITOR_UPLOAD_TOKEN_FILE"); file != "" {
		target, err := url.Parse(cfg.UploadURL)
		if err != nil || target.Scheme != "https" || target.Hostname() == "" || target.User != nil || target.RawQuery != "" || target.Fragment != "" {
			return errors.New("启用设备令牌时请填写不含凭据和参数的 HTTPS Hub 地址")
		}
		f, err := os.Open(file)
		if err != nil {
			return errors.New("无法读取上报令牌文件")
		}
		defer f.Close()
		raw, err := io.ReadAll(io.LimitReader(f, 4097))
		value := strings.TrimSpace(string(raw))
		if err != nil || len(raw) > 4096 || len(value) < 32 || strings.ContainsAny(value, "\r\n\t ") {
			return errors.New("上报令牌应为至少 32 个字符的单行随机值")
		}
		cfg.uploadToken = value
	}
	return nil
}

func (s *service) authorize(w http.ResponseWriter, r *http.Request, local bool) bool {
	acl := s.cfg.Access
	if acl == nil || r.URL.Path == "/health" {
		return true
	}
	agent := r.URL.Path == "/api/ingest/buckets" || r.URL.Path == "/api/time"
	if local && !agent {
		return true
	}
	if r.TLS == nil {
		http.Error(w, "HTTPS required", http.StatusForbidden)
		return false
	}
	user, secret, ok := r.BasicAuth()
	expected, known := acl.viewer, user == "viewer"
	if agent {
		expected, known = acl.agents[strings.TrimPrefix(user, "agent.")]
		known = known && strings.HasPrefix(user, "agent.")
	}
	hash := sha256.Sum256([]byte(secret))
	if ok && known && len(secret) >= 32 && subtle.ConstantTimeCompare(hash[:], expected[:]) == 1 {
		return true
	}
	if !agent {
		w.Header().Set("WWW-Authenticate", `Basic realm="Traffic Hub", charset="UTF-8"`)
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Error(w, "authentication required", http.StatusUnauthorized)
	return false
}
func (s *service) signUpload(r *http.Request) error {
	if s.cfg.uploadToken == "" {
		return nil
	}
	if r.URL.Scheme != "https" || r.URL.User != nil {
		return errors.New("设备令牌只可用于 HTTPS 上报")
	}
	r.SetBasicAuth("agent."+localDeviceID(s.deviceID), s.cfg.uploadToken)
	return nil
}
