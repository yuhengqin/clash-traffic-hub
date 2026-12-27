<script setup lang="ts">
import { computed, nextTick, onUnmounted, reactive, ref, shallowRef, watch } from "vue"
import { NButton, NCheckbox } from "naive-ui"
import { page, pageReady } from "../core/pages.ts"
import { returnPage, visit } from "../core/navigation.ts"
import ChargeCard from "../components/ChargeCard.vue"
import DeviceProxies from "../components/DeviceProxies.vue"
import { createApiClient, isAbortError, UnconfirmedWrite } from "../core/api.ts"
import { state, isLoopbackHost } from "../core/store.ts"
import { deviceName } from "../core/labels.ts"
import { formatBytes, formatDateTime, formatInputDateTime, localZone } from "../core/utils.ts"
import { preferredZone, parseRates, splitNames, type Book, type Charge, type Sources, type Source, type ObservedUsage } from "../core/subscriptions.ts"

const api = createApiClient(() => "all")
const gb = 1024 ** 3
const editable = computed(() => state.runtime.localControls && isLoopbackHost())
const book = shallowRef<Book>()
const usage = shallowRef<Charge[]>()
const sources = shallowRef<Sources>()
const observed = shallowRef<ObservedUsage>()
const observedError = ref("")
const current = computed({ get: () => !page.value.previous, set: value => { page.value.previous = !value } })
const editing = computed(() => page.value.name === "editor")
const editor = ref(0)
const baseline = ref("")
const draftRevision = ref(0)
const uncertain = ref(false)
const formError = ref("")
const loading = ref(false)
const saving = ref(false)
const refreshing = ref(false)
const error = ref(""), sourceError = ref(""), notice = ref("")
const nameInput = ref<HTMLInputElement>()
const draft = reactive({ id: 0, device: "", allProxies: false, flClash: false, manual: false, manualGB: "", readAt: "", name: "", gb: "", day: 1, zone: "", start: "", active: true, nodes: "", providers: "", rates: "" })
const dirty = computed(() => !!baseline.value && JSON.stringify(draft) !== baseline.value)
function warn(event: BeforeUnloadEvent) {
  event.preventDefault()
  event.returnValue = true
}
watch(dirty, changed => {
  if (changed) window.addEventListener("beforeunload", warn)
  else window.removeEventListener("beforeunload", warn)
})
const history = computed(() => book.value?.plans.find(p => p.id === draft.id)?.changes.slice().reverse() ?? [])
const sourceOptions = computed(() => sources.value?.sources.filter(s => !draft.device || draft.device === s.device) ?? [])
const profile = computed(() => sources.value?.profiles?.[draft.device])
const nodeOptions = computed(() => [...new Set(observed.value?.devices.find(d => d.device === draft.device)?.nodes.map(n => n.name))])
let revision = 0
async function load() {
  const ticket = ++revision
  error.value = ""
  loading.value = true
  observedError.value = ""
  if (!current.value) api.abort("observedProxies")
  const overview = current.value ? api.read<ObservedUsage>("observedProxies", "traffic/subscription-sources").catch(err => {
    if (ticket === revision && !isAbortError(err)) observedError.value = "设备代理用量读取失败，请刷新重试。"
  }) : undefined
  try {
    const [rows, data, summary] = await Promise.all([
      api.read<Charge[]>("subscriptions", "traffic/subscriptions", { period: current.value ? "current" : "previous" }),
      editable.value ? api.read<Book>("book", "subscriptions") : undefined,
      overview,
    ])
    if (ticket !== revision) return
    observed.value = summary || undefined
    usage.value = rows
    book.value = data
  } catch (err) {
    if (ticket === revision && !isAbortError(err)) error.value = "无法读取套餐，请重试。"
  } finally { if (ticket === revision) { loading.value = false; if (page.value.name === "plans") pageReady() } }
}
async function loadSources(refresh = false) {
  if (!editable.value) return
  refreshing.value = true
  sourceError.value = ""
  try {
    sources.value = refresh ? await api.refreshProviders<Sources>() : await api.read<Sources>("providers", "subscriptions/providers")
  } catch (err) {
    if (!isAbortError(err)) sourceError.value = "无法读取订阅，可手动填写名称。"
  } finally { refreshing.value = false }
}
function resume(control: string) {
  if (uncertain.value && book.value?.revision === draftRevision.value) uncertain.value = false
  visit("editor", control, undefined, editor.value, !!draft.id)
  nextTick(() => nameInput.value?.focus({ preventScroll: true }))
}
let zoneEdited = false
watch(() => draft.device, device => {
  if (!zoneEdited && !draft.id && book.value) draft.zone = preferredZone(book.value.plans, device, localZone)
})
function edit(id = 0, device = "") {
  if (!editable.value || !book.value || saving.value) return
  if ((dirty.value || uncertain.value) && !confirm("放弃未保存的套餐草稿，开始新的编辑？")) return
  const plan = book.value.plans.find(p => p.id === id)
  if (id && !plan) { error.value = "套餐已变化，请刷新。"; return }
  const rule = plan?.changes.at(-1)
  const cycle = usage.value?.find(v => v.id === id)
  const reading = rule?.reading && cycle && rule.reading.at >= cycle.start ? rule.reading : undefined
  zoneEdited = false
  Object.assign(draft, {
    id, device: plan?.device ?? device, allProxies: rule?.allProxies ?? !!device, flClash: rule?.flClash ?? false,
    manual: !!reading, manualGB: reading ? String(reading.usedBytes / gb) : "", readAt: formatInputDateTime(reading?.at ?? Date.now()),
    name: rule?.name ?? (device ? deviceName(device) + " 套餐" : ""), gb: rule?.quotaBytes ? String(rule.quotaBytes / gb) : "",
    day: plan?.resetDay ?? 1, zone: plan?.timeZone ?? preferredZone(book.value.plans, device, localZone),
    start: formatInputDateTime(plan?.since || Date.now()), active: rule?.active ?? true,
    nodes: rule?.include?.join("\n") ?? "", providers: rule?.providers?.join("\n") ?? "",
    rates: Object.entries(rule?.rates ?? {}).map(([key, value]) => key + " = " + value / 1000).join("\n"),
  })
  editor.value++
  draftRevision.value = book.value.revision
  baseline.value = JSON.stringify(draft)
  uncertain.value = false
  formError.value = error.value = notice.value = ""
  sources.value = undefined
  loadSources()
  resume(id ? "edit-" + id : device ? "add-" + device : "newSubscription")
}
function useSource(s: Source) {
  if (!draft.id && !draft.device && !draft.providers && !draft.nodes) draft.device = s.device
  if (!draft.name) draft.name = s.name
  if (!draft.gb && s.quotaBytes) draft.gb = String(s.quotaBytes / gb)
  draft.providers = splitNames(draft.providers + "\n" + s.name).join("\n")
}
function linkProfile(checked: boolean) {
  draft.flClash = checked
  if (checked) draft.manual = false
  if (checked && !draft.gb && profile.value) draft.gb = String(profile.value.quotaBytes / gb)
}
function back() {
  if (!saving.value) returnPage()
}
async function save() {
  if (!book.value || !editable.value || saving.value || uncertain.value || book.value.revision !== draftRevision.value) return
  const allProxies = !!draft.device && draft.allProxies
  const quotaBytes = draft.gb === "" && allProxies ? undefined : Math.round(Number(draft.gb) * gb)
  const reading = allProxies && draft.day > 0 && !draft.flClash && draft.manual
    ? { usedBytes: Math.round(Number(draft.manualGB) * gb), at: new Date(draft.readAt).getTime() } : undefined
  if (reading && (draft.manualGB === "" || !Number.isSafeInteger(reading.usedBytes) || reading.usedBytes < 0 ||
      !quotaBytes || !Number.isFinite(reading.at) || reading.at > Date.now())) {
    formError.value = "请核对总额度、本期已用量和校准时间。时间不能晚于现在。"
    return
  }
  const since = draft.day === 0 ? new Date(draft.start).getTime() : 0
  const include = allProxies ? [] : splitNames(draft.nodes), providers = allProxies ? [] : splitNames(draft.providers)
  if (!draft.name.trim() || (quotaBytes != null && (!Number.isSafeInteger(quotaBytes) || quotaBytes <= 0)) || !Number.isInteger(draft.day) ||
      !Number.isFinite(since) || since > Date.now() || !draft.zone.trim()) {
    formError.value = "请检查名称、额度、重置日和起算时间。"
    return
  }
  if (!allProxies && !include.length && !providers.length) { formError.value = "至少填写一个订阅来源、节点或策略组。"; return }
  saving.value = true
  formError.value = ""
  try {
    const result = await api.write<{revision: number}>("subscriptions", "PUT", {
      revision: draftRevision.value, id: draft.id, name: draft.name.trim(), quotaBytes, providers, include,
      device: draft.device, allProxies, reading, flClash: allProxies && draft.flClash,
      resetDay: draft.day, timeZone: draft.zone.trim(), since, active: draft.active, rates: parseRates(draft.rates),
    })
    if (result?.revision !== draftRevision.value + 1) throw new UnconfirmedWrite()
    notice.value = draft.id ? "已保存，新规则从下一分钟生效。" : "套餐已添加，保留期内的用量已按首版规则估算。"
    baseline.value = ""
    if (editing.value) returnPage()
    else if (page.value.name === "plans") load()
  } catch (err) {
    uncertain.value = err instanceof UnconfirmedWrite
    formError.value = uncertain.value ? "保存结果未知，请返回套餐列表核对后再操作。"
      : err instanceof Error ? err.message : "未能保存套餐，请重试。"
  } finally { saving.value = false }
}
watch([page, current, editable], (_, [previous]) => {
  if (editing.value) {
    if (!editable.value || page.value.editor !== editor.value || !baseline.value) {
      page.value.name = "plans"
      page.value.from = "上一页"
    } else {
      pageReady()
      return
    }
  }
  if (page.value.name !== "plans") return
  // 上周期也能继续编辑草稿。保存后回本周期展示结果，取消时仍回原列表。
  if (!current.value && previous?.name === "editor" && notice.value) {
    current.value = true
    return
  }
  if (!current.value) notice.value = ""
  usage.value = undefined
  load()
}, { immediate: true })
onUnmounted(() => {
  window.removeEventListener("beforeunload", warn)
  revision++
  for (const key of ["book", "providers", "subscriptions", "observedProxies"]) api.abort(key)
})
</script>

<template>
  <div class="subscriptions-page">
    <template v-if="page.name === 'plans'">
      <div class="row spread plans-bar">
        <div class="row">
          <button class="plain" :aria-pressed="current" @click="current = true">本周期</button>
          <button class="plain" :aria-pressed="!current" @click="current = false">上周期</button>
        </div>
        <div class="row">
          <button class="link" :disabled="loading" @click="load">刷新</button>
          <NButton v-if="editable && current" id="newSubscription" type="primary" :disabled="loading || !book" @click="edit()">添加套餐</NButton>
        </div>
      </div>
      <div v-if="editable && (dirty || uncertain || saving)" class="notice" role="status">
        <span>{{ saving ? "正在保存套餐…" : uncertain ? "保存结果未知，请核对列表后再操作。" : "有未保存的套餐草稿" }} {{ draft.name }}</span>
        <button v-if="!saving" id="resumeDraft" class="link" :disabled="loading || !!error" @click="resume('resumeDraft')">{{ uncertain ? "已核对，查看草稿" : "继续编辑" }}</button>
      </div>
      <p v-if="usage?.length" class="muted">每份套餐按各自的设备和规则统计，重叠的用量不宜相加。</p>
      <p v-if="notice" class="notice" role="status">{{ notice }}</p>
      <p v-if="error" role="alert">{{ error }}</p>
      <p v-else-if="loading" class="empty" role="status">正在核算用量…</p>
      <template v-else>
        <div v-if="usage?.length" class="plans-list">
          <ChargeCard v-for="v in usage" :key="v.id" :value="v" :editable :previous="!current" @edit="edit(v.id)" />
        </div>
        <p v-else-if="current" class="muted">还未设置独立套餐。添加套餐并填写重置日后，可按账期查看用量与预测。</p>
        <p v-else class="empty">没有可查看的上周期套餐。</p>
        <p v-if="observedError" role="alert">{{ observedError }}</p>
        <DeviceProxies v-else-if="current && observed" :data="observed" :editable @add="edit(0, $event)" />
        <p v-if="!editable" class="muted view-only">当前为只读视图。请在 {{ deviceName(state.runtime.localDeviceId) }} 上通过本机地址管理这里的套餐。</p>
      </template>
    </template>
    <form v-else-if="editing && editable" class="form tariff-form" id="subscriptionForm" @submit.prevent="save" :inert="saving">
      <div class="fields">
        <label>套餐名称<input ref="nameInput" v-model="draft.name" required maxlength="120" /></label>
        <label>总额度（GB）<input v-model="draft.gb" type="number" step="any" min="0" :required="!draft.allProxies || (draft.manual && draft.day > 0)" :placeholder="draft.allProxies && !draft.manual ? '不清楚可留空' : ''" inputmode="decimal" /></label>
        <label>每月重置日（0 为不重置）<input v-model.number="draft.day" type="number" min="0" max="31" :disabled="!!draft.id" required /></label>
        <label>账期时区<input v-model="draft.zone" @input="zoneEdited = true" placeholder="Asia/Shanghai" :disabled="!!draft.id" required /></label>
      </div>
      <p class="muted" v-if="draft.id">计入设备、重置日、账期时区和起算时间在创建后固定。若要调整，请新建套餐，按需暂停旧套餐。</p>
      <p class="muted" v-else>创建后设备范围和账期固定。请核对服务商的重置时区。浏览器本地时区为 {{ localZone }}。</p>
      <label v-if="draft.day === 0">起算时间（浏览器本地时间）<input v-model="draft.start" type="datetime-local" :disabled="!!draft.id" required /></label>
      <label>计入设备
        <select v-model="draft.device" :disabled="!!draft.id" @change="draft.flClash = false; draft.allProxies = false; draft.manual = false">
          <option value="">全部设备</option>
          <option v-for="d in state.data.devices" :key="d.deviceId" :value="d.deviceId">{{ deviceName(d.deviceId) }} · {{ d.deviceId }}</option>
        </select>
      </label>
      <NCheckbox v-if="draft.device" v-model:checked="draft.allProxies">计入这台设备的全部代理流量</NCheckbox>
      <p v-if="draft.allProxies" class="muted">包括这台设备的所有代理节点，不含直连和未知出口。不同套餐共用设备时请按订阅或节点筛选。</p>
      <div class="row spread plans-bar">
        <h3>{{ draft.allProxies ? "订阅报告" : "订阅来源" }}</h3>
        <button class="link" type="button" :disabled="refreshing || !state.settings.mihomo?.url" @click="loadSources(true)">刷新本机订阅</button>
      </div>
      <p v-if="sourceError || sources?.unavailable" class="muted" role="status">{{ sourceError || '上次读取本机订阅失败，已有报告可能过期。' }}</p>
      <template v-if="draft.allProxies">
        <NCheckbox v-if="profile || draft.flClash" :checked="draft.flClash" @update:checked="linkProfile">使用这台设备的 FlClash 订阅报告单独预测</NCheckbox>
        <p v-if="profile" class="muted">已用 {{ formatBytes(profile.usedBytes) }} / {{ formatBytes(profile.quotaBytes) }}，更新于 {{ formatDateTime(profile.updated) }}。只在该订阅与套餐账期一致时勾选。</p>
        <template v-if="!draft.flClash && draft.day > 0">
          <NCheckbox v-model:checked="draft.manual">用账单已用量校准本期</NCheckbox>
          <template v-if="draft.manual">
            <div class="fields">
              <label>本期已用量（GB）<input v-model="draft.manualGB" type="number" step="any" min="0" required inputmode="decimal" /></label>
              <label>校准时间（浏览器本地时间）<input v-model="draft.readAt" type="datetime-local" required /></label>
            </div>
            <p class="muted">请填入套餐总额度和账单上的累计用量。仅从校准时间的下一分钟起累加代理流量，新账期自动取消校准。</p>
          </template>
        </template>
      </template>
      <template v-else>
        <div v-if="sourceOptions.length" class="sources row">
          <button v-for="s in sourceOptions" :key="s.device + '/' + s.name" type="button" class="plain" @click="useSource(s)">
            {{ s.name }} · {{ deviceName(s.device) }}{{ s.quotaBytes ? ' · ' + formatBytes(s.quotaBytes) : '' }}
          </button>
        </div>
        <div v-if="nodeOptions.length" class="sources row">
          <span class="muted">最近使用的节点</span>
          <button v-for="node in nodeOptions" :key="node" type="button" class="plain" @click="draft.nodes = splitNames(draft.nodes + '\n' + node).join('\n')">{{ node }}</button>
        </div>
        <div class="fields">
          <label>订阅名称（每行一个）<textarea v-model="draft.providers" rows="3" placeholder="可选上方订阅或手动输入"></textarea></label>
          <label>节点或策略组（每行一个）<textarea v-model="draft.nodes" rows="3" placeholder="按出口或代理链中的完整名称匹配"></textarea></label>
        </div>
        <p class="muted">至少填写一栏。同时填写时两栏都要命中，每栏中任一名称匹配即可。缺少来源的历史不会猜测归属。</p>
      </template>
      <label>节点倍率（可选）<textarea v-model="draft.rates" rows="2" placeholder="东京 01 = 1.5"></textarea></label>
      <p class="muted">默认 1 倍。优先使用出口倍率，其次取代理链中首个匹配项。{{ draft.id ? '修改从下一分钟生效。' : '首次添加按所填规则估算已有历史。' }}</p>
      <NCheckbox v-if="draft.id" v-model:checked="draft.active">继续累计新用量</NCheckbox>
      <details v-if="history?.length">
        <summary>规则历史（{{ history.length }} 版）</summary>
        <div v-for="rule in history" :key="rule.from" class="history">
          <b>{{ rule.from ? formatDateTime(rule.from) + " 起" : "首版" }}</b> · {{ rule.name }} · {{ rule.quotaBytes ? formatBytes(rule.quotaBytes) : "额度未知" }} · {{ rule.active ? "启用" : "暂停" }}
          <p v-if="rule.reading">{{ formatDateTime(rule.reading.at) }} 校准为 {{ formatBytes(rule.reading.usedBytes) }}</p>
          <p v-if="rule.allProxies">本设备全部代理流量{{ rule.flClash ? " · 对照 FlClash 报告" : "" }}</p>
          <p v-else>{{ [...(rule.providers ?? []), ...(rule.include ?? [])].join("、") }}</p>
          <p v-for="(price,key) in rule.rates" :key>{{ key }} × {{ price / 1000 }}</p>
        </div>
      </details>
      <p v-if="draftRevision !== book?.revision" role="alert">套餐列表已发生变化。请返回列表核对后重新编辑。</p>
      <p v-else-if="formError" role="alert">{{ formError }}</p>
      <div class="form-actions">
        <NButton attr-type="button" @click="back">返回套餐列表</NButton>
        <NButton type="primary" attr-type="submit" :loading="saving" :disabled="uncertain || draftRevision !== book?.revision">保存套餐</NButton>
      </div>
    </form>
  </div>
</template>

<style scoped>
.plans-bar, .sources { flex-wrap: wrap; }
.plans-bar { margin-bottom: 8px; }
.view-only { padding-top: 12px; }
.sources button { max-width: 100%; overflow-wrap: anywhere; }
.plans-list > * { min-width: 0; }
.plans-bar [aria-pressed="true"], .sources button { color: var(--accent); background: var(--tint); }
.plans-list { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(340px, 100%), 1fr)); gap: 0 26px; }
.tariff-form .fields { align-items: start; }
.form-actions { position: sticky; bottom: 0; padding-block: 10px; background: var(--surface); z-index: 1; }
.tariff-form :is(input, textarea, select) { scroll-margin-bottom: 76px; }
.tariff-form textarea { resize: vertical; background: var(--surface); color: var(--text); padding: 8px 10px; font: inherit; font-weight: 400; border: 1px solid var(--border); border-radius: var(--radius); width: 100%; }
.tariff-form summary { cursor: pointer; min-height: var(--target); color: var(--accent); }
.history { border-top: 1px solid var(--line); padding-block: 10px; }
@media (max-width: 600px) {
  .tariff-form .fields { grid-template-columns: minmax(0, 1fr); }
  .tariff-form textarea { font-size: 16px; }
  .plans-bar { gap: 4px; }
  .plans-bar .row { gap: 2px; }
}
</style>
