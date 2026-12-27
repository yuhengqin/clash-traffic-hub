<script setup lang="ts">
import { computed, onUnmounted, ref } from "vue"
import { IconCheck, IconChevronRight, IconMoon, IconRefresh, IconSettings, IconSun, IconSwitchHorizontal } from "@tabler/icons-vue"
import { canUseLocalControls, canUseLocalSettings, dimensions, openSettings, state } from "../core/store.ts"
import { refresh } from "../core/dashboard.ts"
import { page, pageTitle } from "../core/pages.ts"
import { formatDateTime } from "../core/utils.ts"
import logo from "../favicon.svg"

const props = defineProps<{ dark: boolean; dashboard: boolean }>()
defineEmits<{ toggleTheme: [] }>()
const { runtime, settings, autoSwitch, analysis } = state
const currentSection = computed(() => {
  if (props.dashboard) return analysis.overview
    ? { parent: "", title: pageTitle.value }
    : { parent: "流量维度", title: dimensions[analysis.dimension] }
  const nested = page.value.name === "calendar" || page.value.name === "editor"
  return { parent: nested ? page.value.from : "深入分析", title: pageTitle.value }
})
const refreshed = ref(false)
let timer: number
async function manualRefresh() {
  refreshed.value = false
  clearTimeout(timer)
  const revision = runtime.revision
  await refresh()
  if (revision !== runtime.revision || runtime.catalogError || Object.keys(runtime.errors).length || !runtime.lastUpdated) return
  refreshed.value = true
  timer = window.setTimeout(() => { refreshed.value = false }, 1250)
}
onUnmounted(() => clearTimeout(timer))
const updated = computed(() => runtime.refreshing ? "正在刷新…" : runtime.lastUpdated
  ? "更新于 " + new Date(runtime.lastUpdated).toTimeString().slice(0, 8)
  : runtime.loading ? "正在更新…" : "尚未完整更新")
const switchLabel = computed(() => autoSwitch.enabled == null ? "状态未知" : autoSwitch.enabled ? autoSwitch.observeOnly ? "仅观察" : "已启用" : "未启用")
</script>
<template>
  <header class="topbar">
    <div class="container row">
      <h1 class="row"><img :src="logo" alt="" width="30" height="30" />Clash Traffic Hub</h1>
      <div class="topbar-tools row">
        <div class="topbar-location row muted">
          <template v-if="currentSection.parent">
            <span>{{ currentSection.parent }}</span><IconChevronRight aria-hidden="true" />
          </template>
          <strong aria-current="page">{{ currentSection.title }}</strong>
        </div>
        <div class="actions row" v-if="dashboard && canUseLocalSettings()" :class="{ desktop: !canUseLocalControls() }">
          <button v-if="canUseLocalControls() && settings.mihomo?.url" id="autoSwitchBtn" class="plain" @click="autoSwitch.open = true">
            <IconSwitchHorizontal />自动切换<span :class="{ good: autoSwitch.enabled }">{{ switchLabel }}</span>
          </button>
          <button id="settingsBtn" class="plain" @click="openSettings()"><IconSettings />{{ canUseLocalControls() ? "设置" : "本机设置" }}</button>
        </div>
        <span v-if="dashboard" id="lastRefresh" class="muted" :title="runtime.lastUpdated ? formatDateTime(runtime.lastUpdated) : ''">{{ updated }}</span>
        <button v-if="dashboard" id="refreshBtn" class="plain" :disabled="runtime.loading || runtime.refreshing" :aria-busy="runtime.refreshing" title="刷新" aria-label="刷新" @click="manualRefresh">
          <IconCheck v-if="refreshed" class="good swap" />
          <IconRefresh v-else :class="{ spin: runtime.refreshing }" />
          <span role="status" class="sr-only">{{ runtime.refreshing ? '正在刷新' : refreshed ? '刷新完成' : '' }}</span>
        </button>
        <button class="plain theme" :aria-label="dark ? '切换浅色主题' : '切换深色主题'" :title="dark ? '切换浅色主题' : '切换深色主题'" @click="$emit('toggleTheme')">
          <IconSun v-if="dark" class="swap" /><IconMoon v-else class="swap" />
        </button>
      </div>
    </div>
  </header>
</template>
