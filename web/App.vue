<script setup lang="ts">
import { computed, onUnmounted, ref, watch, watchEffect } from "vue"
import {
  NConfigProvider, buttonDark, checkboxDark, commonDark, dropdownDark, popoverDark, zhCN,
} from "naive-ui"
import { IconActivity, IconAdjustmentsHorizontal, IconApps, IconDevices, IconFilter, IconLayoutDashboard, IconRoute, IconWallet, IconWorld, IconX } from "@tabler/icons-vue"
import { analysisDevice, canUseLocalControls, deviceMissing, dimensions, setDimension, state, visibleDimensions } from "./core/store.ts"
import { createApiClient } from "./core/api.ts"
import { message, refresh, status, useDashboard } from "./core/dashboard.ts"
import { changeWithUndo, undoChange, undoView } from "./core/navigation.ts"
import { vSelection } from "./core/selection.ts"
import TopBar from "./components/TopBar.vue"
import Filters from "./components/Filters.vue"
import Overview from "./components/Overview.vue"
import Explorer from "./components/Explorer.vue"
import { usePanel } from "./core/panel.ts"
import Settings from "./features/Settings.vue"
import AutoSwitch from "./features/AutoSwitch.vue"

const { panel, attrs, open, close } = usePanel()
const openAnalysis = (initial: string) => open(() => import("./features/Analysis.vue"), { initial })
const openPlans = () => open(() => import("./features/Subscriptions.vue"))
const { runtime, filters, analysis, settings, autoSwitch } = state
const findingCount = ref(0)
const insightClient = createApiClient(analysisDevice)
// 只在包含当前时间的看板随成功刷新检查，每分钟每个设备一次。
watch([() => analysisDevice(), () => Math.floor(runtime.lastUpdated / 60000), () => filters.endExclusive > Date.now()],
  async ([, minute, live], _, cleanup) => {
    findingCount.value = 0
    if (!live || !minute || document.hidden) return
    let current = true
    cleanup(() => { current = false; insightClient.abort("insightCount") })
    try {
      const data = await insightClient.read<{ items: unknown[] }>("insightCount", "traffic/insights")
      if (current) findingCount.value = data.items.length
    } catch { /* 角标不阻塞排行，窗口内独立读取并提示失败。 */ }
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
  name: "dark", common: commonDark, Button: buttonDark, Checkbox: checkboxDark, Dropdown: dropdownDark,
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
    <TopBar :dark @toggle-theme="toggleTheme" />
    <main class="container workspace" :class="{ breakdown: !analysis.overview }">
      <nav aria-label="分析维度" class="dimensions" v-selection="(analysis.overview ? 'overview' : analysis.dimension) + visibleDimensions.length" :inert="!runtime.ready">
        <button data-dimension="overview" :aria-pressed="analysis.overview" @click="changeWithUndo(() => setDimension('overview'))">
          <IconLayoutDashboard aria-hidden="true" />概览
        </button>
        <h2>分析维度</h2>
        <button v-for="key in visibleDimensions" :key :data-dimension="key"
          :aria-pressed="!analysis.overview && analysis.dimension === key" @click="changeWithUndo(() => setDimension(key))">
          <component :is="icons[key]" aria-hidden="true" />{{ dimensions[key] }}
        </button>
        <div class="workspace-tools">
          <button id="exploreBtn" aria-haspopup="dialog" @click="openAnalysis('explore')">
            <IconAdjustmentsHorizontal aria-hidden="true" />交叉分析
          </button>
          <button id="insightsBtn" aria-haspopup="dialog" @click="openAnalysis('report')">
            <IconActivity aria-hidden="true" />用量洞察<span v-if="findingCount" class="finding-count">{{ findingCount }}</span>
          </button>
          <button id="subscriptionsBtn" aria-haspopup="dialog" @click="openPlans"><IconWallet aria-hidden="true" />套餐管理</button>
        </div>
      </nav>
      <div class="content">
        <Filters v-if="runtime.ready" />
        <Transition name="reveal" mode="out-in">
          <div v-if="status" class="notice error" role="status">
            <span>{{ status }}</span><button v-if="!deviceMissing" class="link" :disabled="runtime.loading || runtime.refreshing" @click="refresh()">重试</button>
          </div>
          <div v-else-if="runtime.notice" class="notice" role="status">
            <span>{{ runtime.notice }}</span>
            <button v-if="undoView" id="undoBtn" class="link" @click="undoChange">撤销</button>
            <button class="plain" aria-label="关闭提示" @click="runtime.notice = ''"><IconX /></button>
          </div>
        </Transition>
        <Overview v-if="runtime.ready" :dark />
        <template v-else-if="!status">
          <div class="skeleton" aria-hidden="true"><i /><i /><i /><i /></div>
          <div class="empty" role="status">正在读取设备和流量…</div>
        </template>
      </div>
      <Explorer v-if="runtime.ready" />
    </main>
    <component :is="panel" v-if="panel" v-bind="attrs" @close="close" />
    <Settings v-if="settings.open && canUseLocalControls()" />
    <AutoSwitch v-if="autoSwitch.open && canUseLocalControls() && settings.mihomo?.url" />
    <div role="status" aria-live="polite">
      <Transition name="toast"><div v-if="message" class="toast">{{ message }}</div></Transition>
    </div>
  </NConfigProvider>
</template>
