<script setup lang="ts">
import { computed, onUnmounted, ref, watchEffect } from "vue"
import {
  NConfigProvider, buttonDark, checkboxDark, commonDark, dropdownDark, inputDark, popoverDark, zhCN,
} from "naive-ui"
import { IconApps, IconDevices, IconFilter, IconRoute, IconWorld, IconX } from "@tabler/icons-vue"
import { canUseLocalControls, dimensions, isMultiDeviceMode, setDimension, state } from "./core/store.ts"
import { message, refresh, status, useDashboard } from "./core/dashboard.ts"
import type { Dimension } from "./core/models.ts"
import TopBar from "./components/TopBar.vue"
import Overview from "./components/Overview.vue"
import Explorer from "./components/Explorer.vue"
import Settings from "./features/Settings.vue"
import AutoSwitch from "./features/AutoSwitch.vue"

const { runtime, filters, analysis, settings, autoSwitch } = state
const icons = { device: IconDevices, process: IconApps, host: IconWorld, outbound: IconRoute, rule: IconFilter }
const visibleDimensions = computed(() => (Object.keys(dimensions) as Dimension[]).filter(
  key => key !== "device" || (isMultiDeviceMode() && filters.device === "all"),
))
const system = matchMedia("(prefers-color-scheme: dark)")
const dark = ref(system.matches)
const themeKey = "traffic-monitor:theme"
let customTheme = false
try {
  const saved = localStorage.getItem(themeKey)
  if (saved === "dark" || saved === "light") {
    customTheme = true
    dark.value = saved === "dark"
  }
} catch { /* 限制存储时仍跟随系统主题。 */ }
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
  Input: inputDark, Popover: popoverDark,
}
const themeOverrides = computed(() => ({
  common: {
    primaryColor: dark.value ? "#87b8ff" : "#1262cf", primaryColorHover: dark.value ? "#accfff" : "#0c56ba",
    primaryColorPressed: dark.value ? "#639eff" : "#0b489c", primaryColorSuppl: dark.value ? "#87b8ff" : "#1262cf",
    borderRadius: "8px", fontFamily: "var(--font)", fontSize: "14px",
    borderColor: dark.value ? "#394251" : "#dfe1e5",
  },
}))
useDashboard()
</script>

<template>
  <NConfigProvider :locale="zhCN" :theme="dark ? darkTheme : null" :theme-overrides="themeOverrides">
    <TopBar :dark @toggle-theme="toggleTheme" />
    <main class="container workspace">
      <nav aria-label="分析维度" class="dimensions" :inert="!runtime.ready">
        <h2>分析维度</h2>
        <button v-for="key in visibleDimensions" :key :data-dimension="key"
          :aria-pressed="analysis.dimension === key" @click="setDimension(key)">
          <component :is="icons[key]" aria-hidden="true" />{{ dimensions[key] }}
        </button>
      </nav>
      <div class="content">
        <div v-if="status" class="notice error" role="alert">
          <span>{{ status }}</span><button class="link" :disabled="runtime.loading" @click="refresh()">重试</button>
        </div>
        <div v-else-if="runtime.notice" class="notice" role="status">
          <span>{{ runtime.notice }}</span><button class="plain" aria-label="关闭提示" @click="runtime.notice = ''"><IconX /></button>
        </div>
        <template v-if="runtime.ready">
          <Overview :dark />
        </template>
        <div v-else-if="!status" class="empty" role="status">正在读取设备和流量…</div>
      </div>
      <Explorer v-if="runtime.ready" />
    </main>
    <Settings v-if="settings.open && canUseLocalControls()" />
    <AutoSwitch v-if="autoSwitch.open && canUseLocalControls() && settings.mihomo?.url" />
    <div class="toast" role="status" aria-live="polite">{{ message }}</div>
  </NConfigProvider>
</template>
