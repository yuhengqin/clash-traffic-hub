package monitor

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEmbeddedDashboardRefreshAndControls(t *testing.T) {
	content, err := fs.ReadFile(webAssets, "web/index.html")
	if err != nil {
		t.Fatalf("read embedded index.html: %v", err)
	}

	html := string(content)
	if !strings.Contains(html, `href="/styles.css"`) {
		t.Fatalf("expected embedded index.html to load external stylesheet")
	}
	if !strings.Contains(html, `src="/app.js"`) {
		t.Fatalf("expected embedded index.html to load external app script")
	}
	if !strings.Contains(html, `id="statusBanner"`) || !strings.Contains(html, `id="dashboardShell"`) {
		t.Fatalf("expected embedded index.html to preserve dashboard shell regions")
	}

	scriptContent, err := fs.ReadFile(webAssets, "web/app.js")
	if err != nil {
		t.Fatalf("read embedded app.js: %v", err)
	}

	script := string(scriptContent)
	if !strings.Contains(script, `elements.refreshBtn.addEventListener("click", loadData)`) {
		t.Fatalf("expected manual refresh handler to remain available")
	}
	if !strings.Contains(script, `elements.range.addEventListener("change", () => {`) {
		t.Fatalf("expected range change handler to exist")
	}
	if !strings.Contains(script, "if (Number(elements.range.value) !== -1) updateCustomInputs()") {
		t.Fatalf("expected preset range change to keep custom inputs in sync")
	}
	if !strings.Contains(script, `elements.start.addEventListener("change", () => {`) {
		t.Fatalf("expected custom start time change handler to exist")
	}
	if !strings.Contains(script, `elements.end.addEventListener("change", () => {`) {
		t.Fatalf("expected custom end time change handler to exist")
	}
	if !strings.Contains(script, `elements.range.value = "-1"`) {
		t.Fatalf("expected manual datetime edits to switch range into custom mode")
	}
	if !strings.Contains(script, `elements.start.addEventListener("change", () => {`) || !strings.Contains(script, `loadData()`) {
		t.Fatalf("expected manual time edits to request fresh data")
	}
	for _, marker := range []string{
		"window.setInterval(refreshVisible, REFRESH_MS)", "document.hidden || state.pending",
		"document.addEventListener(\"visibilitychange\"", "applyDeviceCatalog(catalog)",
		"live: live ? 1 : undefined", "离线或休眠", "state.autoSwitch.groupsReady", "elements.settingsUrl.required = !state.hubMode",
		"dimension: elements.dimension.value, label: focus", "utcOffset:", "state.pages[key]",
	} {
		if !strings.Contains(script, marker) {
			t.Errorf("missing dashboard behavior %q", marker)
		}
	}
	for _, id := range []string{"primarySearch", "detailSearch", "primaryPager", "secondaryPager", "detailPager", "clearScope", "deviceStatus", "lastRefresh"} {
		if !strings.Contains(html, `id="`+id+`"`) {
			t.Errorf("missing dashboard control %q", id)
		}
	}
	if !strings.Contains(script, "await loadSettings()") {
		t.Fatalf("expected initial page boot to load saved mihomo settings before fetching data")
	}
	if !strings.Contains(script, "if (state.settingsRequired)") || !strings.Contains(script, "await loadData()") {
		t.Fatalf("expected initial page boot to gate data loading on saved mihomo settings")
	}
	if !strings.Contains(html, `id="settingsPanel"`) || !strings.Contains(html, `id="settingsBtn"`) {
		t.Fatalf("expected embedded index.html to include mihomo settings entry points")
	}
	for _, want := range []string{
		`id="autoSwitchBtn"`,
		`id="autoSwitchModal"`,
		`class="modal-shell hidden"`,
		`id="autoSwitchPanel"`,
		`class="panel auto-switch-panel modal-panel"`,
		`id="autoSwitchCancelBtn"`,
		`id="autoRestoreEnabled"`,
		`id="autoRestoreQuietMinutes"`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("expected embedded index.html to contain %q", want)
		}
	}
	if !strings.Contains(script, `sendJSON("/api/settings", "PUT", payload)`) {
		t.Fatalf("expected embedded index.html to save mihomo settings through the settings API")
	}
	for _, want := range []string{
		`elements.autoSwitchBtn.addEventListener("click", openAutoSwitchPanel)`,
		`elements.autoSwitchCancelBtn.addEventListener("click", closeAutoSwitchPanel)`,
		`state.autoSwitch.draftTargets = collectAutoSwitchGroupTargets()`,
		`state.autoSwitch.editedFields.clear()`,
		`state.autoSwitch.editedFields.add(event.target)`,
		`syncAutoSwitchForm(state.autoSwitch.editedFields)`,
		`if (editedFields?.has(field)) return`,
		`mergeAutoSwitchGroups(groups, state.autoSwitch.draftTargets)`,
		`if (!state.autoSwitch.groupsReady || elements.autoSwitchSaveBtn.disabled) return`,
		`state.autoSwitchOpen = false`,
		`autoRestoreEnabled: document.getElementById("autoRestoreEnabled")`,
		`autoRestoreQuietMinutes: document.getElementById("autoRestoreQuietMinutes")`,
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("expected embedded app.js to contain %q", want)
		}
	}
	for _, label := range []string{"今天", "昨天", "3 天", "7 天", "15 天", "30 天", "自定义"} {
		if !strings.Contains(html, label) {
			t.Fatalf("expected range option %q to exist", label)
		}
	}
	for _, label := range []string{"最近 1 小时", "最近 24 小时"} {
		if strings.Contains(html, label) {
			t.Fatalf("expected old range option %q to be removed", label)
		}
	}
}

func TestEmbeddedIndexIncludesDirectTrafficFilterToggle(t *testing.T) {
	content, err := fs.ReadFile(webAssets, "web/index.html")
	if err != nil {
		t.Fatalf("read embedded index.html: %v", err)
	}
	html := string(content)

	scriptContent, err := fs.ReadFile(webAssets, "web/app.js")
	if err != nil {
		t.Fatalf("read embedded app.js: %v", err)
	}
	script := string(scriptContent)

	for _, want := range []string{
		`id="filterDirectTraffic"`,
		"过滤 DIRECT 直连流量",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("expected embedded index.html to contain %q", want)
		}
	}

	for _, want := range []string{
		`filterDirectTraffic: document.getElementById("filterDirectTraffic")`,
		`elements.filterDirectTraffic.checked = Boolean(state.filterDirectTraffic)`,
		`fetchJSON("/api/settings")`,
		`filterDirectTraffic: elements.filterDirectTraffic.checked`,
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("expected embedded app.js to contain %q", want)
		}
	}
}

func TestEmbeddedIndexIncludesGithubAndLicenseFooter(t *testing.T) {
	content, err := fs.ReadFile(webAssets, "web/index.html")
	if err != nil {
		t.Fatalf("read embedded index.html: %v", err)
	}

	html := string(content)
	for _, unwanted := range []string{
		`id="primaryHint"`,
		`id="secondaryHint"`,
		`id="detailHint"`,
		`class="panel-subtitle"`,
	} {
		if strings.Contains(html, unwanted) {
			t.Fatalf("expected embedded index.html to remove verbose helper text marker %q", unwanted)
		}
	}

	for _, want := range []string{
		`id="runtimeSummary"`,
		`id="selectionPath"`,
		`id="overviewSection"`,
		`id="drilldownSection"`,
		`class="panel card card-count"`,
		`class="panel card card-upload"`,
		`class="panel card card-download"`,
		`class="panel card card-total"`,
		`id="secondaryTitle"`,
		`id="detailTitle"`,
		`<title>Clash Traffic Hub</title>`,
		`alt="Clash Traffic Hub"`,
		`href="https://github.com/yuhengqin/clash-traffic-hub"`,
		`>GitHub<`,
		`href="/LICENSE"`,
		`>MIT License<`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("expected embedded index.html to contain %q", want)
		}
	}
}

func TestEmbeddedSummaryModeMarkers(t *testing.T) {
	indexContent, err := fs.ReadFile(webAssets, "web/index.html")
	if err != nil {
		t.Fatalf("read embedded index.html: %v", err)
	}
	html := string(indexContent)

	scriptContent, err := fs.ReadFile(webAssets, "web/app.js")
	if err != nil {
		t.Fatalf("read embedded app.js: %v", err)
	}
	script := string(scriptContent)

	styleContent, err := fs.ReadFile(webAssets, "web/styles.css")
	if err != nil {
		t.Fatalf("read embedded styles.css: %v", err)
	}
	styles := string(styleContent)

	for _, want := range []string{
		`class="mode-switch"`,
		`data-mode="summary"`,
		`id="secondaryChart"`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("expected embedded index.html to contain %q", want)
		}
	}
	for _, want := range []string{
		"MODE_STORAGE_KEY",
		"function renderSecondaryChart(",
		"function renderPrimaryChart(",
		`const summary = state.mode === "summary" ? "1" : ""`,
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("expected embedded app.js to contain %q", want)
		}
	}
	// Switching modes keeps the selected calendar range.
	syncRangeOptions := extractJSFunction(script, "syncRangeOptions")
	if !strings.Contains(syncRangeOptions, "updateCustomInputs()") || strings.Contains(syncRangeOptions, "elements.range.value =") {
		t.Fatalf("expected syncRangeOptions() to refresh custom time inputs after changing the range")
	}
	if !strings.Contains(styles, "body.summary-mode") {
		t.Fatalf("expected embedded styles.css to include summary mode layout rules")
	}
}

func extractJSFunction(script, name string) string {
	start := strings.Index(script, "function "+name+"(")
	if start < 0 {
		return ""
	}
	next := strings.Index(script[start:], "\nfunction ")
	if next < 0 {
		return script[start:]
	}
	return script[start : start+next]
}

func TestEmbeddedTrendChartIncludesAxisAndTooltip(t *testing.T) {
	indexContent, err := fs.ReadFile(webAssets, "web/index.html")
	if err != nil {
		t.Fatalf("read embedded index.html: %v", err)
	}

	html := string(indexContent)
	for _, unwanted := range []string{
		`class="trend-legend"`,
		`class="trend-legend-item total"`,
		`class="trend-legend-item upload"`,
		`class="trend-legend-item download"`,
	} {
		if strings.Contains(html, unwanted) {
			t.Fatalf("expected embedded index.html to remove %q", unwanted)
		}
	}

	for _, want := range []string{
		`id="trendTooltip"`,
		`id="trendAxis"`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("expected embedded index.html to contain %q", want)
		}
	}
	if strings.Contains(html, `class="trend-axis-caption"`) {
		t.Fatalf("expected embedded index.html to remove the trend axis caption")
	}

	scriptContent, err := fs.ReadFile(webAssets, "web/app.js")
	if err != nil {
		t.Fatalf("read embedded app.js: %v", err)
	}

	script := string(scriptContent)
	for _, want := range []string{
		`trendTooltip: document.getElementById("trendTooltip")`,
		`trendAxis: document.getElementById("trendAxis")`,
		"function formatTrendAxisTick(",
		"function getTrendTickIndexes(",
		"function updateTrendAxisLabels(points) {",
		"function showTrendTooltip(event) {",
		"function hideTrendTooltip() {",
		"elements.trendAxis.innerHTML =",
		"updateTrendAxisLabels(points)",
		`elements.trendCanvas.addEventListener("mousemove", showTrendTooltip)`,
		`elements.trendCanvas.addEventListener("mouseleave", hideTrendTooltip)`,
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("expected embedded app.js to contain %q", want)
		}
	}

	styleContent, err := fs.ReadFile(webAssets, "web/styles.css")
	if err != nil {
		t.Fatalf("read embedded styles.css: %v", err)
	}

	styles := string(styleContent)
	for _, want := range []string{
		".trend-chart-shell",
		"grid-template-rows: minmax(0, 1fr) auto;",
		".trend-tooltip",
		"position: fixed;",
		".trend-tooltip-time",
		".trend-tooltip-metric",
		".trend-axis",
		".trend-axis span",
	} {
		if !strings.Contains(styles, want) {
			t.Fatalf("expected embedded styles.css to contain %q", want)
		}
	}
}

func TestEmbeddedAppScriptIncludesContextualDashboardLabels(t *testing.T) {
	content, err := fs.ReadFile(webAssets, "web/app.js")
	if err != nil {
		t.Fatalf("read embedded app.js: %v", err)
	}

	script := string(content)
	for _, want := range []string{
		"function syncContextSummary()",
		"const autoSwitchStatusLabels = {",
		`restored: "已恢复原节点"`,
		`restore_skipped: "恢复已取消"`,
		`restore_error: "恢复失败"`,
		`${primary} 访问的主机`,
		`${primary} 的访问设备`,
		`${primary} 命中的目标主机`,
		`selectionPath: document.getElementById("selectionPath")`,
		`secondaryTitle: document.getElementById("secondaryTitle")`,
		`detailTitle: document.getElementById("detailTitle")`,
		`elements.selectionPath.textContent =`,
		`elements.secondaryTitle.textContent =`,
		`elements.secondaryTitle.title =`,
		`elements.detailTitle.textContent =`,
		`elements.detailTitle.title =`,
		"function applyAutoSwitchDefaults()",
		"function applyAutoRestoreDefaults()",
		"currentThreshold === 500",
		`elements.autoSwitchThreshold.value = "100"`,
		`elements.autoSwitchCooldown.value = "10"`,
		`elements.autoRestoreQuietMinutes.value = "5"`,
		`elements.autoSwitchEnabled.addEventListener("change", () => {`,
		`elements.autoRestoreEnabled.addEventListener("change", () => {`,
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("expected embedded app.js to contain %q", want)
		}
	}
}

func TestEmbeddedStylesConstrainDashboardHeight(t *testing.T) {
	content, err := fs.ReadFile(webAssets, "web/styles.css")
	if err != nil {
		t.Fatalf("read embedded styles.css: %v", err)
	}

	styles := string(content)
	for _, want := range []string{
		"--overview-panel-height:",
		"clamp(228px, 29vh, 244px);",
		"height: var(--overview-panel-height);",
		"grid-template-areas:",
		`"count total"`,
		`"upload download"`,
		".card-upload",
		"grid-area: upload;",
		".card-download",
		"grid-area: download;",
		".dashboard .panel-title",
		".secondary-panel .panel-head",
		"grid-template-columns: minmax(0, 1fr) auto;",
		"overflow-wrap: anywhere;",
		"-webkit-line-clamp: 2;",
		".secondary-table {",
		"table-layout: fixed;",
		".ranking-title .mono",
		"flex: 1 1 auto;",
		".ranking-total",
		"flex: 0 0 auto;",
		".ranking-list",
		".detail-table-wrap",
		".detail-cards-shell",
		"overflow: auto",
	} {
		if !strings.Contains(styles, want) {
			t.Fatalf("expected embedded styles.css to contain %q", want)
		}
	}
}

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

func TestRoutesServeEmbeddedStaticAssets(t *testing.T) {
	svc := newTestService(t)

	tests := []struct {
		path        string
		contentType string
		bodyNeedle  string
	}{
		{path: "/styles.css", contentType: "text/css", bodyNeedle: ":root"},
		{path: "/app.js", contentType: "javascript", bodyNeedle: "loadSettings"},
	}

	for _, tc := range tests {
		t.Run(tc.path, func(t *testing.T) {
			req := localTestRequest(http.MethodGet, tc.path, nil)
			rec := httptest.NewRecorder()

			svc.routes().ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("unexpected status: %d body=%s", rec.Code, rec.Body.String())
			}
			if contentType := rec.Header().Get("Content-Type"); !strings.Contains(contentType, tc.contentType) {
				t.Fatalf("expected %s content type for %s, got %q", tc.contentType, tc.path, contentType)
			}
			if !strings.Contains(rec.Body.String(), tc.bodyNeedle) {
				t.Fatalf("expected %s response to contain %q", tc.path, tc.bodyNeedle)
			}
		})
	}
}
