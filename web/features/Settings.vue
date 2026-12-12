<script setup lang="ts">
import { reactive, ref } from "vue"
import { NButton, NCheckbox } from "naive-ui"
import { state, canUseLocalControls } from "../core/store.ts"
import { afterSettings, api, toast } from "../core/dashboard.ts"
import Modal from "../components/Modal.vue"

const { settings, runtime } = state
const draft = reactive({
  mihomo: { url: settings.mihomo?.url ?? "", secret: settings.mihomo?.secret ?? "" },
  domainGroupingEnabled: settings.domainGroupingEnabled,
  filterDirectTraffic: settings.filterDirectTraffic === true,
  retentionDays: settings.retentionDays,
})
const clearLabel = runtime.hubMode ? "清除中心数据库中所有设备的流量记录" : "清除本机全部流量记录"
const error = ref(""), clearError = ref("")
const busy = ref(false), confirming = ref(false)

async function save() {
  if (busy.value || !canUseLocalControls()) return
  error.value = ""
  busy.value = true
  try {
    const payload = { ...draft, mihomo: { url: draft.mihomo.url.trim(), secret: draft.mihomo.secret.trim() } }
    const result = await api.saveSettings(payload)
    if (!result?.ok || typeof result.url !== "string" || (!runtime.hubMode && !result.url)) {
      throw new Error("未能确认保存结果，请检查控制器地址后重试。")
    }
    const changed = settings.domainGroupingEnabled !== draft.domainGroupingEnabled
    payload.mihomo.url = result.url
    Object.assign(settings, payload, { required: false, open: false })
    toast("设置已保存")
    afterSettings("saved", changed)
  } catch (err) {
    error.value = err instanceof Error ? err.message : "保存失败，请重试。"
  } finally {
    busy.value = false
  }
}
async function clear() {
  if (busy.value || !confirming.value || settings.required || !canUseLocalControls()) return
  clearError.value = ""
  busy.value = true
  try {
    const result = await api.clearTraffic()
    if (!result?.ok) throw new Error("未能确认清除结果，请刷新后核对。")
    confirming.value = settings.open = false
    toast("已清除全部流量记录")
    afterSettings("cleared")
  } catch (err) {
    clearError.value = err instanceof Error ? err.message : "清除失败，请重试。"
  } finally {
    busy.value = false
  }
}
</script>
<template>
  <Modal :title="settings.required ? '连接 Mihomo' : '本机设置'" :locked="busy || settings.required" @close="settings.open = false">
    <p class="muted" v-if="settings.required">填写本机的控制器地址。保存后开始采集，首次有效采样用于建立基线。</p>
    <p class="muted" v-else-if="runtime.hubMode">仅接收其他设备的流量时，控制器地址和密钥均可留空。</p>
    <form id="settingsForm" @submit.prevent="save">
      <fieldset class="form" :disabled="busy">
        <label>Mihomo URL<input id="settingsUrl" v-model="draft.mihomo.url" type="url" inputmode="url"
          autofocus autocomplete="off" placeholder="http://127.0.0.1:9090" :required="!runtime.hubMode" /></label>
        <label>Secret<input id="settingsSecret" v-model="draft.mihomo.secret" type="password" autocomplete="off"
          placeholder="未设置密钥时留空" /></label>
        <p class="muted">保存后立即生效。重启时会优先使用启动配置中的控制器地址或密钥。</p>
        <NCheckbox v-model:checked="draft.domainGroupingEnabled" :disabled="busy">域名分组</NCheckbox>
        <NCheckbox v-model:checked="draft.filterDirectTraffic" :disabled="busy">过滤 DIRECT 直连流量</NCheckbox>
        <p class="muted">仅影响开启后本机新采集的流量和相关自动切换判断，已有记录保持不变。</p>
        <label>流量明细保留天数（1 至 365 天）
          <input id="retentionDays" type="number" min="1" max="365" step="1" required v-model.number="draft.retentionDays" />
        </label>
        <p class="muted">日汇总保留时间为明细的 4 倍。缩短期限后，超期记录将在清理时删除。</p>
        <p v-if="error" role="alert">{{ error }}</p>
        <div class="form-actions">
          <NButton v-if="!settings.required" :disabled="busy" @click="settings.open = false">取消</NButton>
          <NButton type="primary" attr-type="submit" :loading="busy && !confirming" :disabled="busy">{{ settings.required ? "保存并连接" : "保存修改" }}</NButton>
        </div>
      </fieldset>
    </form>
    <section v-if="!settings.required" class="danger-zone">
      <h3>清除流量</h3>
      <p class="muted">清除范围不受当前设备和时间筛选条件限制。</p>
      <NButton id="clearTrafficBtn" type="error" secondary :disabled="busy" @click="clearError = ''; confirming = true">{{ clearLabel }}</NButton>
    </section>
  </Modal>
  <Modal v-if="confirming" :title="clearLabel" :locked="busy" @close="confirming = false">
    <div class="form">
      <template v-if="runtime.hubMode">
        <p>这会删除中心数据库中所有设备的流量明细和历史汇总，不受当前设备及时间筛选限制。</p>
        <p>各设备的本地数据库不会被删除。尚未确认的上报和仍在更新的流量记录可能重新出现。</p>
      </template>
      <p v-else>这会清除本机全部流量记录，包括尚未上报的数据。已上报到 Hub 的历史记录仍会保留，清除后不会自动从 Hub 恢复。</p>
      <strong class="danger">此操作无法撤销。</strong>
      <p v-if="clearError" role="alert">{{ clearError }}</p>
      <div class="form-actions">
        <NButton autofocus :disabled="busy" @click="confirming = false">取消</NButton>
        <NButton id="clearConfirmBtn" type="error" :loading="busy" @click="clear">确认清除全部记录</NButton>
      </div>
    </div>
  </Modal>
</template>
