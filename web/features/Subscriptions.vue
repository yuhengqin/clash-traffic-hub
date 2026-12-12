<script setup lang="ts">
import { computed, nextTick, onUnmounted, reactive, ref, shallowRef, watch } from "vue"
import { NButton, NCheckbox } from "naive-ui"
import Modal from "../components/Modal.vue"
import ChargeCard from "../components/ChargeCard.vue"
import { api } from "../core/dashboard.ts"
import { isAbortError, UnconfirmedWrite } from "../core/api.ts"
import { state, isLoopbackHost } from "../core/store.ts"
import { deviceName } from "../core/labels.ts"
import { formatBytes, formatDateTime, formatInputDateTime } from "../core/utils.ts"
import { parseRates, splitNames, type Book, type Charge, type Sources, type Source } from "../core/subscriptions.ts"

defineEmits<{ close: [] }>()
const gb = 1024 ** 3
const editable = computed(() => state.runtime.localControls && isLoopbackHost())
const book = shallowRef<Book>()
const usage = shallowRef<Charge[]>()
const sources = shallowRef<Sources>()
const current = ref(true)
const editing = ref(false)
const loading = ref(false)
const saving = ref(false)
const refreshing = ref(false)
const error = ref(""), sourceError = ref(""), notice = ref("")
const nameInput = ref<HTMLInputElement>()
const draft = reactive({ id: 0, name: "", gb: "", day: 1, zone: "", start: "", active: true, nodes: "", providers: "", rates: "" })
const history = computed(() => book.value?.plans.find(p => p.id === draft.id)?.changes.slice().reverse() ?? [])
let revision = 0
async function load() {
  const ticket = ++revision
  error.value = ""
  loading.value = true
  try {
    const [rows, data] = await Promise.all([
      api.read<Charge[]>("subscriptions", "traffic/subscriptions", { period: current.value ? "current" : "previous" }),
      editable.value ? api.read<Book>("book", "subscriptions") : undefined,
    ])
    if (ticket !== revision) return
    usage.value = rows
    book.value = data
  } catch (err) {
    if (ticket === revision && !isAbortError(err)) error.value = "无法读取套餐，请重试。"
  } finally { if (ticket === revision) loading.value = false }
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
async function edit(id = 0) {
  if (!editable.value || !book.value) return
  const plan = book.value.plans.find(p => p.id === id)
  if (id && !plan) { error.value = "套餐已变化，请刷新。"; return }
  const rule = plan?.changes.at(-1)
  Object.assign(draft, {
    id, name: rule?.name ?? "", gb: rule ? String(rule.quotaBytes / gb) : "",
    day: plan?.resetDay ?? 1, zone: plan?.timeZone ?? Intl.DateTimeFormat().resolvedOptions().timeZone,
    start: formatInputDateTime(plan?.since || Date.now()), active: rule?.active ?? true,
    nodes: rule?.include?.join("\n") ?? "", providers: rule?.providers?.join("\n") ?? "",
    rates: Object.entries(rule?.rates ?? {}).map(([key, value]) => key + " = " + value / 1000).join("\n"),
  })
  editing.value = true
  error.value = notice.value = ""
  loadSources()
  await nextTick()
  nameInput.value?.focus()
}
function useSource(s: Source) {
  if (!draft.name) draft.name = s.name
  if (!draft.gb && s.quotaBytes) draft.gb = String(s.quotaBytes / gb)
  draft.providers = splitNames(draft.providers + "\n" + s.name).join("\n")
}
function back() {
  if (saving.value) return
  editing.value = false
  error.value = ""
  load()
}
async function save() {
  if (!book.value || !editable.value || saving.value) return
  const quotaBytes = Math.round(Number(draft.gb) * gb)
  const since = draft.day === 0 ? new Date(draft.start).getTime() : 0
  const include = splitNames(draft.nodes), providers = splitNames(draft.providers)
  if (!draft.name.trim() || !Number.isSafeInteger(quotaBytes) || quotaBytes <= 0 || !Number.isInteger(draft.day) ||
      !Number.isFinite(since) || since > Date.now() || !draft.zone.trim()) {
    error.value = "请检查名称、额度、重置日和起算时间。"
    return
  }
  if (!include.length && !providers.length) { error.value = "至少填写一个订阅来源、节点或策略组。"; return }
  saving.value = true
  error.value = ""
  try {
    const result = await api.write<{revision: number}>("subscriptions", "PUT", {
      revision: book.value.revision, id: draft.id, name: draft.name.trim(), quotaBytes, providers, include,
      resetDay: draft.day, timeZone: draft.zone.trim(), since, active: draft.active, rates: parseRates(draft.rates),
    })
    if (result.revision !== book.value.revision + 1) throw new UnconfirmedWrite()
    notice.value = draft.id ? "已保存，新规则从下一分钟生效。" : "套餐已添加，保留期内的用量已按首版规则估算。"
    editing.value = false
    if (current.value) await load()
    else current.value = true
  } catch (err) {
    error.value = err instanceof UnconfirmedWrite ? "保存结果未知，请返回套餐列表核对后再操作。"
      : err instanceof Error ? err.message : "未能保存套餐，请重试。"
  } finally { saving.value = false }
}
watch(current, () => { usage.value = undefined; load() }, { immediate: true })
onUnmounted(() => { revision++; for (const key of ["book","providers","subscriptions"]) api.abort(key) })
</script>

<template>
  <Modal wide :title="editing ? draft.id ? '编辑套餐' : '添加套餐' : '套餐管理'" :locked="saving" @close="$emit('close')">
    <template v-if="!editing">
      <div class="row spread plans-bar">
        <div class="row">
          <button class="plain" :aria-pressed="current" @click="current = true">本周期</button>
          <button class="plain" :aria-pressed="!current" @click="current = false">上周期</button>
        </div>
        <div class="row">
          <button class="link" :disabled="loading" @click="load">刷新</button>
          <NButton v-if="editable" id="newSubscription" type="primary" :disabled="loading || !book" @click="edit()">添加套餐</NButton>
        </div>
      </div>
      <p class="muted">全部设备 · 各套餐独立估算。重叠的规则可能计入多个套餐。{{ !editable ? '请在本机地址管理套餐。' : '' }}</p>
      <p v-if="notice" class="notice" role="status">{{ notice }}</p>
      <p v-if="error" role="alert">{{ error }}</p>
      <p v-else-if="loading" class="empty" role="status">正在核算用量…</p>
      <p v-else-if="!usage?.length" class="empty">{{ current ? '尚未添加独立套餐。原有每月套餐仍在总览显示。' : '没有可查看的上周期套餐。' }}</p>
      <div v-else class="plans-list">
        <ChargeCard v-for="v in usage" :key="v.id" :value="v" :editable :previous="!current" @edit="edit(v.id)" />
      </div>
    </template>
    <form v-else class="form tariff-form" id="subscriptionForm" @submit.prevent="save" :inert="saving">
      <div class="fields">
        <label>套餐名称<input ref="nameInput" v-model="draft.name" required maxlength="120" /></label>
        <label>总额度（GB）<input v-model="draft.gb" type="number" step="any" min="0" required inputmode="decimal" /></label>
        <label>每月重置日（0 为不重置）<input v-model.number="draft.day" type="number" min="0" max="31" :disabled="!!draft.id" required /></label>
        <label>账期时区<input v-model="draft.zone" placeholder="Asia/Shanghai" :disabled="!!draft.id" required /></label>
      </div>
      <label v-if="draft.day === 0">起算时间（浏览器本地时间）<input v-model="draft.start" type="datetime-local" :disabled="!!draft.id" required /></label>
      <div class="row spread plans-bar">
        <h3>订阅来源</h3>
        <button class="link" type="button" :disabled="refreshing || !state.settings.mihomo?.url" @click="loadSources(true)">刷新本机订阅</button>
      </div>
      <p v-if="sourceError || sources?.unavailable" class="muted" role="status">{{ sourceError || '上次读取本机订阅失败，已有报告可能过期。' }}</p>
      <div v-if="sources?.sources.length" class="sources row">
        <button v-for="s in sources.sources" :key="s.device + '/' + s.name" type="button" class="plain" @click="useSource(s)">
          {{ s.name }} · {{ deviceName(s.device) }}{{ s.quotaBytes ? ' · ' + formatBytes(s.quotaBytes) : '' }}
        </button>
      </div>
      <div class="fields">
        <label>订阅名称（每行一个）<textarea v-model="draft.providers" rows="3" placeholder="可选上方订阅或手动输入"></textarea></label>
        <label>节点或策略组（每行一个）<textarea v-model="draft.nodes" rows="3" placeholder="按出口或代理链中的完整名称匹配"></textarea></label>
      </div>
      <p class="muted">至少填写一栏。同时填写时两栏都要命中，每栏中任一名称匹配即可。缺少来源的历史不会猜测归属。</p>
      <label>节点倍率（可选）<textarea v-model="draft.rates" rows="2" placeholder="东京 01 = 1.5"></textarea></label>
      <p class="muted">默认 1 倍。优先使用出口倍率，其次取代理链中首个匹配项。{{ draft.id ? '修改从下一分钟生效。' : '首次添加按所填规则估算已有历史。' }}</p>
      <NCheckbox v-if="draft.id" v-model:checked="draft.active">继续累计新用量</NCheckbox>
      <details v-if="history?.length">
        <summary>规则历史（{{ history.length }} 版）</summary>
        <div v-for="rule in history" :key="rule.from" class="history">
          <b>{{ rule.from ? formatDateTime(rule.from) + " 起" : "首版" }}</b> · {{ rule.name }} · {{ formatBytes(rule.quotaBytes) }} · {{ rule.active ? "启用" : "暂停" }}
          <p>{{ [...(rule.providers ?? []), ...(rule.include ?? [])].join("、") }}</p>
          <p v-for="(price,key) in rule.rates" :key>{{ key }} × {{ price / 1000 }}</p>
        </div>
      </details>
      <p v-if="error" role="alert">{{ error }}</p>
      <div class="form-actions">
        <NButton @click="back">返回套餐列表</NButton>
        <NButton type="primary" attr-type="submit" :loading="saving">保存套餐</NButton>
      </div>
    </form>
  </Modal>
</template>

<style scoped>
.plans-bar, .sources { flex-wrap: wrap; }
.plans-bar { margin-bottom: 8px; }
.plans-bar [aria-pressed="true"], .sources button { color: var(--accent); background: var(--tint); }
.plans-list { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(340px, 100%), 1fr)); gap: 0 26px; }
.tariff-form .fields { align-items: start; }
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
