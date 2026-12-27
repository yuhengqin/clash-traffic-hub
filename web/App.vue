<script setup lang="ts">
import { computed, onUnmounted, ref, shallowRef, watch, watchEffect } from "vue"
import {
  NConfigProvider, buttonDark, checkboxDark, commonDark, popoverDark, zhCN,
} from "naive-ui"
import { IconActivity, IconArrowLeft, IconAdjustmentsHorizontal, IconApps, IconDevices, IconFilter, IconLayoutDashboard, IconRoute, IconWallet, IconWorld, IconX } from "@tabler/icons-vue"
import { analysisDevice, canUseLocalControls, canUseLocalSettings, deviceMissing, dimensions, setDimension, state, visibleDimensions } from "./core/store.ts"
import { createApiClient } from "./core/api.ts"
import { message, refresh, status, useDashboard } from "./core/dashboard.ts"
import { changeWithUndo, visit, returnPage } from "./core/navigation.ts"
import { vSelection } from "./core/selection.ts"
import DashboardTools from "./components/DashboardTools.vue"
import logo from "./favicon.svg"
import Filters from "./components/Filters.vue"
import Overview from "./components/Overview.vue"
import Explorer from "./components/Explorer.vue"
import { dashboard, page, pageTitle } from "./core/pages.ts"
import { useLazyView } from "./core/panel.ts"
import { kinds, type Report } from "./core/explore.ts"
import { deviceName } from "./core/labels.ts"
import { formatBytes, formatShortTime } from "./core/utils.ts"
import type { Dimension } from "./core/models.ts"
import Settings from "./features/Settings.vue"
import AutoSwitch from "./features/AutoSwitch.vue"

const Analysis = useLazyView(() => import("./features/Analysis.vue"))
const Subscriptions = useLazyView(() => import("./features/Subscriptions.vue"))
const { runtime, filters, analysis, settings, autoSwitch } = state
const active = computed(() => dashboard.value ? analysis.overview ? "overview" : analysis.dimension
  : page.value.name === "editor" ? "plans" : page.value.name === "calendar" ? page.value.calendarParent : page.value.name)
const plans = computed(() => active.value === "plans")
const visitedPlans = ref(false)
watch(plans, value => { if (value) visitedPlans.value = true })
watchEffect(() => { document.title = dashboard.value ? "Clash Traffic Hub" : pageTitle.value + " · Clash Traffic Hub" })
function showRanking(key: Dimension | "overview") {
  if (!dashboard.value) visit("dashboard", "dimension-" + key)
  else if (key !== active.value && matchMedia("(width > 990px)").matches) window.scrollTo(0, 0)
  changeWithUndo(() => setDimension(key))
}
function revealNavItem(event: FocusEvent) {
  // 返回时页面会恢复原滚动位置。短窗口内还要让获得焦点的入口在侧栏中可见。
  const nav = event.currentTarget as HTMLElement
  if (nav.scrollHeight > nav.clientHeight && event.target instanceof HTMLElement) {
    event.target.scrollIntoView({ block: "nearest" })
  }
}
const findings = shallowRef<Report["items"]>([])
const first = computed(() => findings.value[0])
const insightClient = createApiClient(analysisDevice)
// 只在包含当前时间的看板随成功刷新检查，每分钟每个设备一次。
watch([() => analysisDevice(), () => Math.floor(runtime.lastUpdated / 60000), () => filters.endExclusive > runtime.lastUpdated && filters.start <= runtime.lastUpdated],
  async ([device, minute, live], [previousDevice], cleanup) => {
    if (device !== previousDevice || (minute && !live)) findings.value = []
    if (!live || !minute || document.hidden) return
    let current = true
    cleanup(() => { current = false; insightClient.abort("insightCount") })
    try {
      const data = await insightClient.read<Report>("insightCount", "traffic/insights")
      if (current) findings.value = data.items
    } catch {
      if (current) findings.value = [] // 角标不阻塞排行，洞察页独立读取并提示失败。
    }
  })
const icons = { device: IconDevices, process: IconApps, host: IconWorld, outbound: IconRoute, rule: IconFilter }
const system = matchMedia("(prefers-color-scheme: dark)")
const dark = ref(document.documentElement.dataset.theme === "dark")
const themeKey = "traffic-monitor:theme"
let customTheme = !!document.documentElement.style.colorScheme
document.documentElement.style.removeProperty("color-scheme")
function toggleTheme() {
  dark.value = !dark.value
  customTheme = true
  try {
    localStorage.setItem(themeKey, dark.value ? "dark" : "light")
  } catch { /* 本次会话内生效。 */ }
}
function syncTheme() { if (!customTheme) dark.value = system.matches }
system.addEventListener("change", syncTheme)
onUnmounted(() => system.removeEventListener("change", syncTheme))
watchEffect(() => { document.documentElement.dataset.theme = dark.value ? "dark" : "light" })
const darkTheme = {
  name: "dark", common: commonDark, Button: buttonDark, Checkbox: checkboxDark,
  Popover: popoverDark,
}
const themeOverrides = computed(() => ({
  common: {
    primaryColor: dark.value ? "#87b8ff" : "#1262cf", primaryColorHover: dark.value ? "#accfff" : "#0c56ba",
    primaryColorPressed: dark.value ? "#639eff" : "#0b489c", primaryColorSuppl: dark.value ? "#87b8ff" : "#1262cf",
    borderRadius: "8px", fontFamily: "var(--font)", fontSize: "14px",
    cubicBezierEaseInOut: "var(--settle)", cubicBezierEaseOut: "var(--settle)", cubicBezierEaseIn: "var(--exit)",
    borderColor: dark.value ? "#394251" : "#dfe1e5",
  },
}))
useDashboard()
</script>

<template>
  <NConfigProvider :locale="zhCN" :theme="dark ? darkTheme : null" :theme-overrides="themeOverrides">
    <main class="container workspace" :class="{ breakdown: !analysis.overview }">
      <header class="navigation">
        <h1 class="row"><img :src="logo" alt="" width="30" height="30" />Clash Traffic Hub</h1>
        <nav aria-label="看板导航" class="dimensions" v-selection="String(active) + visibleDimensions.length + findings.length"
          :inert="!runtime.ready" @focusin="revealNavItem">
          <button id="dimension-overview" data-dimension="overview" :aria-pressed="active === 'overview'" @click="showRanking('overview')">
            <IconLayoutDashboard aria-hidden="true" />概览
          </button>
          <h2>流量维度</h2>
          <button v-for="key in visibleDimensions" :key :id="'dimension-' + key" :data-dimension="key"
            :aria-pressed="active === key" @click="showRanking(key)">
            <component :is="icons[key]" aria-hidden="true" />{{ dimensions[key] }}
          </button>
          <div class="workspace-tools">
            <h2>深入分析</h2>
            <button id="exploreBtn" :aria-pressed="active === 'explore'" @click="page.name !== 'explore' && visit('explore', 'exploreBtn')">
              <IconAdjustmentsHorizontal aria-hidden="true" />交叉分析
            </button>
            <button id="insightsBtn" :aria-pressed="active === 'report'" @click="page.name !== 'report' && visit('report', 'insightsBtn')">
              <IconActivity aria-hidden="true" />用量洞察<span v-if="findings.length" class="finding-count">{{ findings.length }}</span>
            </button>
            <button id="subscriptionsBtn" :aria-pressed="active === 'plans'" @click="page.name === 'editor' ? returnPage() : !plans && visit('plans', 'subscriptionsBtn')"><IconWallet aria-hidden="true" />套餐管理</button>
          </div>
        </nav>
        <DashboardTools :dark :dashboard @toggle-theme="toggleTheme" />
      </header>
      <section v-show="!dashboard" class="tool-page" aria-labelledby="pageTitle">
        <header class="page-heading row">
          <h2 id="pageTitle" tabindex="-1">{{ pageTitle }}</h2>
          <button v-if="page.name !== 'editor'" class="link" id="pageBack" @click="returnPage"><IconArrowLeft />返回{{ page.from }}</button>
        </header>
        <Analysis v-if="!dashboard && !plans" :key="page.name" />
        <Subscriptions v-if="visitedPlans" v-show="plans" />
      </section>
      <div class="content" v-show="dashboard">
        <Filters v-if="runtime.ready" />
        <Transition name="reveal" mode="out-in">
          <div v-if="status" class="notice error" role="status">
            <span>{{ status }}</span><button v-if="!deviceMissing" class="link" :disabled="runtime.loading || runtime.refreshing" @click="refresh()">重试</button>
          </div>
          <div v-else-if="runtime.notice" class="notice" role="status">
            <span>{{ runtime.notice }}</span>
            <button class="plain" aria-label="关闭提示" @click="runtime.notice = ''"><IconX /></button>
          </div>
        </Transition>
        <div v-if="analysis.overview && first && filters.start <= Date.now() && Date.now() < filters.endExclusive" class="finding-summary row">
          <button class="link" id="firstFinding" @click="visit('explore', 'firstFinding', first)">
            <IconActivity /><span>{{ kinds[first.kind] }} · {{ [deviceName(first.device), first.process, first.host, first.outbound].filter(Boolean).join(" → ") }}
              · {{ formatShortTime(first.start) }}–{{ formatShortTime(first.end) }} · {{ formatBytes(first.bytes) }}</span>
          </button>
          <button class="link" id="allFindings" @click="visit('report', 'allFindings')">查看全部 {{ findings.length }} 条洞察</button>
        </div>
        <div v-if="runtime.ready" class="traffic-summary">
          <Overview :dark />
        </div>
        <template v-else-if="!status">
          <div class="skeleton" aria-hidden="true"><i /><i /><i /><i /></div>
          <div class="empty" role="status">正在读取设备和流量…</div>
        </template>
      </div>
      <Explorer v-if="runtime.ready" v-show="dashboard" />
    </main>

    <Settings v-if="settings.open && canUseLocalSettings()" />
    <AutoSwitch v-if="autoSwitch.open && canUseLocalControls() && settings.mihomo?.url" />
    <div role="status" aria-live="polite">
      <Transition name="toast"><div v-if="message" class="toast">{{ message }}</div></Transition>
    </div>
  </NConfigProvider>
</template>
