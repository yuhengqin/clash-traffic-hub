<script setup lang="ts">
import { computed, reactive, ref } from "vue"
import { NButton, NCheckbox } from "naive-ui"
import { deviceName } from "../core/labels.ts"
import { state, canUseLocalControls, canUseLocalSettings, closeSettings } from "../core/store.ts"
import { afterSettings, api, refresh, toast } from "../core/dashboard.ts"
import { UnconfirmedWrite } from "../core/api.ts"
import { controllerAddress } from "../core/utils.ts"
import Modal from "../components/Modal.vue"

const { settings, runtime } = state
const firstRun = settings.firstRun
const enabled = ref(!!settings.plan)
const quota = ref(settings.plan ? settings.plan.quotaBytes / 1024 ** 3 : undefined)
const resetDay = ref(settings.plan?.resetDay ?? 1)
const zone = ref(settings.plan?.timeZone ?? Intl.DateTimeFormat().resolvedOptions().timeZone)
const names = ref(settings.plan?.include.join("\n") ?? "")
const retention = { retentionDays: "分钟明细", hourlyDays: "小时汇总", dailyDays: "日汇总" }
const allowEmpty = runtime.hubMode || (!firstRun && !settings.mihomo?.url && !settings.mihomo?.secret)
const draft = reactive({
  mihomo: { url: settings.mihomo?.url ?? "", secret: settings.mihomo?.secret ?? "" },
  domainGroupingEnabled: settings.domainGroupingEnabled,
  filterDirectTraffic: settings.filterDirectTraffic === true,
  retentionDays: settings.retentionDays, hourlyDays: settings.hourlyDays, dailyDays: settings.dailyDays,
})
const clearLabel = runtime.hubMode ? "清除中心数据库中所有设备的流量记录" : "清除本机全部流量记录"
const modal = ref<InstanceType<typeof Modal>>(), confirmation = ref<InstanceType<typeof Modal>>()
const error = ref(""), addressError = ref(""), confirmError = ref("")
const urlField = ref<HTMLInputElement>()
const busy = ref(false), uncertain = ref(false)
const cleared = ref(false), clearUnknown = ref(false)
const confirming = ref<"clear" | "shorten">()
const reductions = computed(() => (Object.keys(retention) as (keyof typeof retention)[]).filter(k => draft[k] < settings[k]))
const shorter = computed(() => reductions.value.length > 0)

function validateAddress() {
  addressError.value = ""
  try {
    draft.mihomo.url = controllerAddress(draft.mihomo.url, draft.mihomo.secret, allowEmpty)
    return true
  } catch (err) {
    if (!(err instanceof RangeError)) throw err
    addressError.value = err.message
    urlField.value?.focus()
    return false
  }
}
function confirm(action: "clear" | "shorten") {
  confirmError.value = ""
  confirming.value = action
}
function submit() {
  if (busy.value || confirming.value || uncertain.value || !validateAddress()) return
  if (draft.retentionDays > draft.hourlyDays || draft.hourlyDays > draft.dailyDays) {
    error.value = "分钟明细不能超过小时汇总，小时汇总不能超过日汇总。"
    return
  }
  if (shorter.value) confirm("shorten")
  else save()
}
async function save() {
  if (busy.value || !canUseLocalSettings()) return
  error.value = confirmError.value = ""
  busy.value = true
  try {
    const plan = enabled.value ? { quotaBytes: Math.round(Number(quota.value) * 1024 ** 3), resetDay: resetDay.value,
      timeZone: zone.value.trim(), include: [...new Set(names.value.split("\n").map(name => name.trim()).filter(Boolean))] } : null
    const payload = { ...draft, plan, confirmShortening: confirming.value === "shorten", mihomo: { url: draft.mihomo.url, secret: draft.mihomo.secret.trim() } }
    if (!uncertain.value) {
      try {
        const result = await api.saveSettings(!runtime.hubMode && !payload.mihomo.url
          ? { ...payload, preferencesOnly: true } : payload)
        if (result?.ok !== true || typeof result.url !== "string" || (!allowEmpty && !result.url)) {
          throw new UnconfirmedWrite()
        }
        payload.mihomo.url = result.url
      } catch (err) {
        if (!(err instanceof UnconfirmedWrite)) throw err
        uncertain.value = true
      }
    }
    if (uncertain.value) {
      const current = await api.fetchSettings()
      if (current?.mihomo?.url !== payload.mihomo.url || current.mihomo.secret !== payload.mihomo.secret ||
          current.retentionDays !== payload.retentionDays || current.hourlyDays !== payload.hourlyDays ||
          current.dailyDays !== payload.dailyDays || JSON.stringify(current.plan) !== JSON.stringify(payload.plan) || current.filterDirectTraffic !== payload.filterDirectTraffic ||
          current.domainGroupingEnabled !== payload.domainGroupingEnabled) {
        uncertain.value = false
        error.value = confirmError.value = "本机设置与当前输入不同。请核对后再决定是否保存。"
        return
      }
    }
    const changed = settings.domainGroupingEnabled !== draft.domainGroupingEnabled
    if (payload.mihomo.url !== settings.mihomo?.url || payload.mihomo.secret !== settings.mihomo?.secret) {
      runtime.samplingStatus = payload.mihomo.url ? "waiting" : "unconfigured"
    }
    Object.assign(settings, payload, { firstRun: false })
    confirmation.value?.dismiss()
    modal.value?.dismiss()
    toast("设置已保存")
    afterSettings("saved", changed)
  } catch (err) {
    error.value = confirmError.value = uncertain.value ? "未能确认保存结果。可重新读取本机设置核对，不会重复保存。"
      : err instanceof Error ? err.message : "保存失败，请重试。"
  } finally {
    busy.value = false
  }
}
async function clear() {
  if (busy.value || uncertain.value || cleared.value || clearUnknown.value || confirming.value !== "clear" ||
      firstRun || !canUseLocalControls()) return
  confirmError.value = ""
  busy.value = true
  try {
    const result = await api.clearTraffic()
    if (result?.ok !== true) throw new UnconfirmedWrite()
    confirmation.value?.dismiss()
    error.value = ""
    cleared.value = true
    afterSettings("cleared")
  } catch (err) {
    if (err instanceof UnconfirmedWrite) {
      clearUnknown.value = true
      confirmError.value = "未能确认是否已清除。请返回看板核对记录，避免重复清除。"
    } else confirmError.value = "清除失败，请检查服务后重试。"
  } finally {
    busy.value = false
  }
}
function finish() {
  closeSettings()
  if (clearUnknown.value) refresh()
}
function reviewTraffic() {
  confirmation.value?.dismiss()
  modal.value?.dismiss()
}
</script>
<template>
  <Modal ref="modal" :title="firstRun ? '连接 Mihomo' : '本机设置'" :locked="busy" @close="finish" v-slot="{ close }">
    <p class="muted" v-if="firstRun">填写 Clash 或 Mihomo 的外部控制器地址。首次采样后，从下一次开始统计新增流量。</p>
    <p class="muted" v-else-if="runtime.hubMode">正在设置中心 {{ deviceName(runtime.localDeviceId) }}。控制器和直连过滤只影响本机采集，保留期限和月套餐覆盖中心所有设备。只接收上报时，地址和密钥可留空。</p>
    <p class="muted" v-else-if="allowEmpty">可以先保存看板偏好，填写控制器地址后再开始采集。</p>
    <form id="settingsForm" :class="{ setup: firstRun }" @submit.prevent="submit">
      <fieldset class="form" :disabled="busy">
        <label>控制器地址<input id="settingsUrl" ref="urlField" v-model="draft.mihomo.url" type="text" inputmode="url"
          :autofocus="firstRun" autocomplete="off" spellcheck="false" placeholder="http://127.0.0.1:9090"
          :aria-invalid="!!addressError" :aria-describedby="addressError ? 'urlError' : 'urlHint'"
          @input="addressError = ''" /></label>
        <p v-if="addressError" id="urlError" role="alert">{{ addressError }}</p>
        <p v-else id="urlHint" class="muted">本机可只填控制器端口，如 9090。请勿填代理端口。</p>
        <label>控制器密钥（Secret）<input id="settingsSecret" v-model="draft.mihomo.secret" type="password" autocomplete="off"
          placeholder="未设置密钥时留空" @input="addressError = ''" /></label>
        <template v-if="!firstRun">
          <p class="muted">重启后优先使用启动配置中的地址和密钥。</p>
          <NCheckbox v-model:checked="draft.domainGroupingEnabled" :disabled="busy">按主域名合并子域名</NCheckbox>
          <template v-if="draft.mihomo.url.trim()">
            <NCheckbox v-model:checked="draft.filterDirectTraffic" :disabled="busy">过滤 DIRECT 直连流量</NCheckbox>
            <p class="muted">仅影响本机后续的流量统计和自动切换，已有记录不变。</p>
          </template>
          <NCheckbox id="enablePlan" v-model:checked="enabled" :disabled="busy">按月统计代理套餐</NCheckbox>
          <template v-if="enabled">
            <div class="fields">
              <label>额度（GB）<input id="quota" v-model.number="quota" type="number" inputmode="decimal" min="0.000001" step="any" required /></label>
              <label>每月重置日<input id="resetDay" v-model.number="resetDay" type="number" min="1" max="31" required /></label>
            </div>
            <label>账期时区<input id="planZone" v-model="zone" required placeholder="Asia/Shanghai" spellcheck="false" /></label>
            <p class="muted">按当地零点重置。遇到短月，使用当月最后一天。</p>
            <label>计入的代理节点或策略组<textarea id="planNames" v-model="names" rows="3" required placeholder="每行一个完整名称" /></label>
            <p class="muted">按名称精确匹配所有设备的代理链。同一条流量命中多项只计一次。</p>
          </template>
          <h3>保留天数</h3>
          <div class="fields retention">
            <label v-for="(label, key) in retention" :key>{{ label }}
              <input :id="key" type="number" inputmode="numeric" min="1" max="365" step="1" required v-model.number="draft[key]" />
            </label>
          </div>
          <p :class="shorter ? 'danger' : 'muted'">各层可保留 1 至 365 天，按从短到长填写。{{ shorter ? '下次清理会删除超期记录。' : '延长期限无法恢复已清理的记录。' }}</p>
        </template>
        <p v-if="error" role="alert">{{ error }}</p>
        <div class="form-actions">
          <NButton :disabled="busy" @click="close">{{ firstRun ? "稍后设置" : "取消" }}</NButton>
          <NButton v-if="uncertain" type="primary" :disabled="busy" @click="save">核对保存结果</NButton>
          <NButton v-else type="primary" attr-type="submit" :loading="busy && !confirming" :disabled="busy">{{ firstRun ? "保存并开始采集" : shorter ? "核对保留期限" : "保存修改" }}</NButton>
        </div>
      </fieldset>
    </form>
    <section v-if="!firstRun && canUseLocalControls()" class="danger-zone">
      <p v-if="cleared" class="good" role="status">已清除流量记录。其他设置仍需单独保存。</p>
      <template v-else>
        <h3>清除流量</h3>
        <p class="muted">不受当前设备和时间筛选限制。清除后无法撤销。</p>
        <NButton id="clearTrafficBtn" type="error" secondary :disabled="busy || uncertain || clearUnknown" @click="confirm('clear')">{{ clearLabel }}</NButton>
        <p v-if="clearUnknown" role="status">清除结果未知，关闭设置后将刷新看板。</p>
      </template>
    </section>
  </Modal>
  <Modal v-if="confirming" ref="confirmation" :title="confirming === 'clear' ? clearLabel : '缩短流量保留期限？'"
    :locked="busy" @close="confirming = undefined" v-slot="{ close }">
    <div class="form">
      <template v-if="confirming === 'shorten'">
        <p v-for="key in reductions" :key>{{ retention[key] }}从 {{ settings[key] }} 天缩短到 {{ draft[key] }} 天。</p>
        <strong class="danger">下次清理会删除超期记录，删除后无法恢复。</strong>
      </template>
      <template v-else>
        <template v-if="runtime.hubMode">
          <p>这会删除中心数据库中所有设备的流量明细和历史汇总，不受当前设备及时间筛选限制。</p>
          <p>各设备的本地记录保留。尚未确认的上报和仍在更新的流量记录可能重新出现。</p>
        </template>
        <p v-else>这会清除本机全部流量记录，包括尚未上报的数据。已上报到 Hub 的记录仍会保留，无法自动恢复到本机。</p>
        <strong class="danger">此操作无法撤销。</strong>
      </template>
      <p v-if="confirmError" role="alert">{{ confirmError }}</p>
      <div class="form-actions">
        <NButton autofocus :disabled="busy" @click="close">取消</NButton>
        <NButton v-if="clearUnknown && confirming === 'clear'" @click="reviewTraffic">返回看板核对</NButton>
        <NButton v-else-if="confirming === 'clear'" id="clearConfirmBtn" type="error" :loading="busy" :disabled="busy" @click="clear">确认清除全部记录</NButton>
        <NButton v-else-if="uncertain" :disabled="busy" @click="save">核对保存结果</NButton>
        <NButton v-else type="error" :loading="busy" :disabled="busy" @click="save">缩短期限并保存</NButton>
      </div>
    </div>
  </Modal>
</template>
