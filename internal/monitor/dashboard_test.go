package monitor

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/xml"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

func TestRoutesServeLicense(t *testing.T) {
	svc := newTestService(t)

	req := localTestRequest(http.MethodGet, "/LICENSE", nil)
	rec := httptest.NewRecorder()

	svc.routes().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("unexpected status: %d body=%s", rec.Code, rec.Body.String())
	}
	if contentType := rec.Header().Get("Content-Type"); !strings.Contains(contentType, "text/plain") {
		t.Fatalf("expected text/plain content type, got %q", contentType)
	}
	for _, want := range []string{
		"MIT License",
		"Permission is hereby granted, free of charge",
	} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("expected license response to contain %q", want)
		}
	}
}

func dashboardRequest(h http.Handler, method, target string, lan bool, ifNoneMatch string) *httptest.ResponseRecorder {
	req := localTestRequest(method, target, nil)
	if lan {
		req.Host = "192.168.0.105:18080"
		req.RemoteAddr = "192.168.0.50:54321"
	}
	if ifNoneMatch != "" {
		req.Header.Set("If-None-Match", ifNoneMatch)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func checkStaticResponse(t *testing.T, rec *httptest.ResponseRecorder, status int, body []byte) string {
	t.Helper()
	if rec.Code != status || !bytes.Equal(rec.Body.Bytes(), body) {
		t.Fatalf("HTTP %d，正文 %d 字节；期望 HTTP %d 且正文与预期的 %d 字节相同", rec.Code, rec.Body.Len(), status, len(body))
	}
	etag := rec.Header().Get("ETag")
	if etag == "" || rec.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("缓存响应头不正确: %v", rec.Header())
	}
	return etag
}

// 使用宽松的标记解析读取属性，允许模块、多个样式表和相对 URL。
func dashboardReferences(t *testing.T, html []byte) map[string]string {
	t.Helper()
	references := make(map[string]string)
	decoder := xml.NewDecoder(bytes.NewReader(html))
	decoder.Strict = false
	decoder.Entity = xml.HTMLEntity
	base := url.URL{Scheme: "http", Host: "localhost", Path: "/"}
	for {
		token, err := decoder.RawToken()
		if err == io.EOF {
			return references
		}
		if err != nil {
			t.Fatal(err)
		}
		tag, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		attrs := make(map[string]string)
		for _, attr := range tag.Attr {
			attrs[strings.ToLower(attr.Name.Local)] = attr.Value
		}
		var ref, wantType string
		switch strings.ToLower(tag.Name.Local) {
		case "link":
			rels := strings.Fields(strings.ToLower(attrs["rel"]))
			ref = attrs["href"]
			switch {
			case slices.Contains(rels, "stylesheet"):
				wantType = "text/css; charset=utf-8"
			case slices.Contains(rels, "modulepreload"):
				wantType = "text/javascript; charset=utf-8"
			case slices.Contains(rels, "icon") && strings.HasSuffix(ref, ".svg"):
				wantType = "image/svg+xml"
			default:
				continue
			}
		case "script":
			if _, external := attrs["src"]; !external {
				continue
			}
			ref, wantType = attrs["src"], "text/javascript; charset=utf-8"
		default:
			continue
		}
		target, err := base.Parse(ref)
		if ref == "" || err != nil {
			t.Fatalf("无效资源引用 %q: %v", ref, err)
		}
		if target.Scheme == base.Scheme && target.Host == base.Host {
			references[target.RequestURI()] = wantType
		}
	}
}

func TestDashboardEntryPoint(t *testing.T) {
	h := (&service{}).routes()
	index, err := fs.ReadFile(webAssets, dashboardDir+"/index.html")
	if err != nil {
		t.Fatal(err)
	}
	page := dashboardRequest(h, "GET", "/", false, "")
	tag := checkStaticResponse(t, page, 200, index)
	if got := checkStaticResponse(t, dashboardRequest(h, "GET", "/index.html", false, ""), 200, index); got != tag {
		t.Fatalf("首页别名 ETag %s，期望 %s", got, tag)
	}
	for _, want := range []string{
		`<title>Clash Traffic Hub</title>`, "Clash Traffic Hub 开发版 · 协议 5",
		`href="https://github.com/yuhengqin/clash-traffic-hub"`, `href="/LICENSE"`,
	} {
		if !strings.Contains(page.Body.String(), want) {
			t.Errorf("首页缺少 %q", want)
		}
	}
	types := make(map[string]bool)
	for target, wantType := range dashboardReferences(t, page.Body.Bytes()) {
		t.Run(target, func(t *testing.T) {
			u, err := url.ParseRequestURI(target)
			if err != nil {
				t.Fatal(err)
			}
			body, err := fs.ReadFile(webAssets, dashboardDir+u.Path)
			if err != nil {
				t.Fatal(err)
			}
			rec := dashboardRequest(h, "GET", target, false, "")
			checkStaticResponse(t, rec, 200, body)
			if got := rec.Header().Get("Content-Type"); got != wantType {
				t.Errorf("Content-Type = %q，期望 %q", got, wantType)
			}
			types[wantType] = true
		})
	}
	if !types["text/css; charset=utf-8"] || !types["text/javascript; charset=utf-8"] {
		t.Error("首页必须引用本地样式表和脚本")
	}
}

func TestDashboardAssetRoutes(t *testing.T) {
	t.Setenv("TRAFFIC_MONITOR_LAN_HOST", "192.168.0.105")
	h := (&service{hubMode: true}).routes()
	var total, transfer int
	index, err := fs.ReadFile(webAssets, dashboardDir+"/index.html")
	if err != nil {
		t.Fatal(err)
	}
	// 首屏包括入口、图标、样式和预加载的模块。另用 Playwright 校验实际网络请求，
	// 按需加载的窗口继续计入完整产物上限和本机、局域网资源检查。
	initial := dashboardReferences(t, index)
	initial["/index.html"] = "text/html; charset=utf-8"
	missing := []string{"/app.js", "/App.vue", "/core/store.ts", "/assets/", "/styles/", "/core/", "/nonexistent.js", "/core/../index.html", "/api/traffic/%2e%2e/settings", "//index.html"}
	checkFile := func(target string, body []byte) {
		t.Run(target, func(t *testing.T) {
			for _, lan := range []bool{false, true} {
				get := dashboardRequest(h, "GET", target, lan, "")
				tag := checkStaticResponse(t, get, 200, body)
				head := dashboardRequest(h, "HEAD", target, lan, "")
				if got := checkStaticResponse(t, head, 200, nil); got != tag {
					t.Errorf("HEAD ETag = %q，GET ETag = %q", got, tag)
				}
				if got := head.Header().Get("Content-Type"); got == "" || got != get.Header().Get("Content-Type") {
					t.Errorf("HEAD 与 GET 类型不一致: %v / %v", head.Header(), get.Header())
				}
			}
		})
	}
	err = fs.WalkDir(webAssets, dashboardDir, func(name string, entry fs.DirEntry, err error) error {
		if err != nil || name == dashboardDir {
			return err
		}
		u := url.URL{Path: strings.TrimPrefix(name, dashboardDir)}
		target := u.EscapedPath()
		if entry.IsDir() {
			missing = append(missing, target, target+"/")
			return nil
		}
		body, err := fs.ReadFile(webAssets, name)
		if err != nil {
			return err
		}
		total += len(body)
		if _, required := initial[target]; required {
			req := localTestRequest("GET", target, nil)
			req.Header.Set("Accept-Encoding", "gzip, deflate")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("加载 %s: HTTP %d", target, rec.Code)
			}
			transfer += rec.Body.Len()
		}
		checkFile(target, body)
		if target == "/index.html" {
			checkFile("/", body)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("嵌入资源 %d 字节，首屏传输 %d 字节", total, transfer)
	if transfer > 300*1024 {
		t.Errorf("首屏传输 %d 字节，超过 300 KiB", transfer)
	}
	if total > 1024*1024 {
		t.Errorf("看板构建产物共 %d 字节，超过 1 MiB", total)
	}
	for _, target := range missing {
		for _, method := range []string{"GET", "HEAD"} {
			for lan, want := range map[bool]int{false: 404, true: 403} {
				if rec := dashboardRequest(h, method, target, lan, ""); rec.Code != want {
					t.Errorf("%s %s LAN=%t: HTTP %d，期望 %d", method, target, lan, rec.Code, want)
				}
			}
		}
	}
	for _, method := range []string{"POST", "PUT", "DELETE", "OPTIONS"} {
		for lan, want := range map[bool]int{false: 405, true: 403} {
			if rec := dashboardRequest(h, method, "/", lan, ""); rec.Code != want {
				t.Errorf("%s / LAN=%t: HTTP %d，期望 %d", method, lan, rec.Code, want)
			}
		}
	}
}

func TestDashboardCacheAcrossUpgrade(t *testing.T) {
	t.Setenv("TRAFFIC_MONITOR_LAN_HOST", "192.168.0.105")
	index := []byte(`<link href="./styles/base.css" rel="stylesheet"><script type="module" src="./features/chart.mjs"></script>`)
	module := "/features/chart.mjs"
	stylesheet := "/styles/base.css"
	style := []byte("body { color: black }")
	version := func(js string) fstest.MapFS {
		return fstest.MapFS{
			dashboardDir + "/index.html": {Data: index},
			dashboardDir + module:        {Data: []byte(js)},
			dashboardDir + stylesheet:    {Data: style},
		}
	}
	const oldJS = "export const version = 1"
	const newJS = "export const version = 2"
	files := version(oldJS)
	before := (&service{hubMode: true, staticFS: files}).routes()
	// 路由建成后替换源文件，以确认 ETag 和正文均为启动时的快照。
	files[dashboardDir+module] = &fstest.MapFile{Data: []byte(newJS)}
	page := dashboardRequest(before, "GET", "/", true, "")
	pageTag := checkStaticResponse(t, page, 200, index)
	jsTag := checkStaticResponse(t, dashboardRequest(before, "GET", module, true, ""), 200, []byte(oldJS))
	styleTag := checkStaticResponse(t, dashboardRequest(before, "GET", stylesheet, true, ""), 200, style)
	sum := sha256.Sum256([]byte(oldJS))
	if want := fmt.Sprintf("\"%x\"", sum[:16]); jsTag != want {
		t.Fatalf("ETag = %q，期望 %q", jsTag, want)
	}
	for _, validator := range []string{jsTag, "W/" + jsTag, `"another", W/` + jsTag + `, "last"`, "*"} {
		for _, method := range []string{"GET", "HEAD"} {
			rec := dashboardRequest(before, method, module, true, validator)
			if tag := checkStaticResponse(t, rec, 304, nil); tag != jsTag {
				t.Errorf("%s If-None-Match=%q 返回 ETag %q", method, validator, tag)
			}
		}
	}

	after := (&service{hubMode: true, staticFS: version(newJS)}).routes()
	// 刷新已打开的页面。首页未变，浏览器复用其正文并分别验证它引用的资源。
	refresh := dashboardRequest(after, "GET", "/", true, pageTag)
	if tag := checkStaticResponse(t, refresh, 304, nil); tag != pageTag {
		t.Fatalf("未改变的首页返回了新的 ETag %q", tag)
	}
	refs := dashboardReferences(t, page.Body.Bytes())
	if len(refs) != 2 || refs[module] == "" || refs[stylesheet] == "" {
		t.Fatalf("页面引用不匹配: %v", refs)
	}
	for target, contentType := range refs {
		if target == stylesheet {
			rec := dashboardRequest(after, "GET", target, true, styleTag)
			if tag := checkStaticResponse(t, rec, 304, nil); tag != styleTag {
				t.Errorf("未改变的样式表返回了新的 ETag %q", tag)
			}
			continue
		}
		rec := dashboardRequest(after, "GET", target, true, jsTag)
		newTag := checkStaticResponse(t, rec, 200, []byte(newJS))
		if newTag == jsTag || rec.Header().Get("Content-Type") != contentType {
			t.Errorf("升级后的模块响应头不正确: %v", rec.Header())
		}
	}
}

func TestDashboardAssetContentTypes(t *testing.T) {
	files := fstest.MapFS{}
	wantTypes := map[string]string{
		"index.html":        "text/html; charset=utf-8",
		"core/state.js":     "text/javascript; charset=utf-8",
		"features/view.mjs": "text/javascript; charset=utf-8",
		"styles/base.css":   "text/css; charset=utf-8",
		"icon.svg":          "image/svg+xml",
		"data.json":         "application/json; charset=utf-8",
		"photo.png":         "image/png",
		"untyped":           "text/plain; charset=utf-8",
	}
	for name := range wantTypes {
		files[dashboardDir+"/"+name] = &fstest.MapFile{Data: []byte("sample")}
	}
	h := (&service{staticFS: files}).routes()
	for name, want := range wantTypes {
		rec := dashboardRequest(h, "GET", "/"+name, false, "")
		checkStaticResponse(t, rec, 200, files[dashboardDir+"/"+name].Data)
		if got := rec.Header().Get("Content-Type"); got != want {
			t.Errorf("%s Content-Type = %q，期望 %q", name, got, want)
		}
	}
}

func TestHubLANManifestWithoutRoutes(t *testing.T) {
	t.Setenv("TRAFFIC_MONITOR_LAN_HOST", "192.168.0.105")
	s := &service{hubMode: true, staticFS: fstest.MapFS{
		dashboardDir + "/components/table.js":    {Data: []byte("export default 1")},
		dashboardDir + "/api/settings":           {},
		dashboardDir + "/api/auto-switch/groups": {},
	}}
	h := s.withCORS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	for target, want := range map[string]int{
		"/components/table.js": 204, "/components/": 403, "/app.js": 403,
		"/api/settings": 403, "/api/auto-switch/groups": 403,
	} {
		if rec := dashboardRequest(h, "GET", target, true, ""); rec.Code != want {
			t.Errorf("GET %s: HTTP %d，期望 %d", target, rec.Code, want)
		}
	}
	manifest, err := loadStaticManifest(nil)
	if err != nil || len(manifest) != 0 {
		t.Fatalf("未提供文件系统时清单应为空: %d 个资源，err=%v", len(manifest), err)
	}
}

func TestDashboardGzip(t *testing.T) {
	body := bytes.Repeat([]byte("const traffic = 1;\n"), 200)
	h := (&service{staticFS: fstest.MapFS{
		dashboardDir + "/asset.js": {Data: body},
	}}).routes()
	get := func(method, encoding, etag string) *httptest.ResponseRecorder {
		req := localTestRequest(method, "/asset.js", nil)
		req.Header.Set("Accept-Encoding", encoding)
		req.Header.Set("If-None-Match", etag)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Header().Get("Vary") != "Accept-Encoding" {
			t.Errorf("压缩内容缺少协商头: %v", rec.Header())
		}
		return rec
	}
	plainTag := checkStaticResponse(t, get("GET", "", ""), 200, body)
	for _, encoding := range []string{"br", "gzip;q=0", "*;q=1,gzip; q=0.00", "xgzip", "gzip;q=bad"} {
		rec := get("GET", encoding, "")
		if rec.Header().Get("Content-Encoding") != "" || checkStaticResponse(t, rec, 200, body) != plainTag {
			t.Fatalf("客户端 %q 应收到未压缩原文", encoding)
		}
	}
	for _, encoding := range []string{"gzip", "br, GZip; q=0.5", "*"} {
		rec := get("GET", encoding, plainTag)
		tag := rec.Header().Get("ETag")
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Encoding") != "gzip" ||
			tag == "" || tag == plainTag || rec.Body.Len() >= len(body) {
			t.Fatalf("未正确区分压缩响应: %v", rec.Header())
		}
		reader, err := gzip.NewReader(rec.Body)
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := io.ReadAll(reader)
		if err != nil || !bytes.Equal(decoded, body) {
			t.Fatalf("解压后正文不匹配: %v", err)
		}
		if err := reader.Close(); err != nil {
			t.Fatal(err)
		}
		head := get("HEAD", encoding, "")
		if checkStaticResponse(t, head, 200, nil) != tag || head.Header().Get("Content-Encoding") != "gzip" {
			t.Errorf("HEAD 未返回相同的压缩响应头: %v", head.Header())
		}
		if checkStaticResponse(t, get("GET", encoding, tag), 304, nil) != tag {
			t.Error("未命中同一压缩版本的缓存")
		}
		checkStaticResponse(t, get("GET", "identity", tag), 200, body)
	}
}
