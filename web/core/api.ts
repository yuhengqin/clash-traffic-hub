import type { Usage, Catalog, Detail, Group, GroupedTrend, Point, Ranking, Settings, SwitchEvent, SwitchReplay, SwitchSettings } from "./models.ts"

type Params = Record<string, number | string | undefined>
interface Options {
  params?: Params
  method?: "GET" | "PUT" | "POST" | "DELETE"
  payload?: unknown
  signal?: AbortSignal
}

export function isAbortError(err: unknown) {
  return err instanceof Error && err.name === "AbortError"
}

// 连接中断时服务器可能已经提交，尤其不能自动重试清除操作。
export class UnconfirmedWrite extends Error {}

export function createApiClient(getDeviceSource: () => string) {
  const pending = new Map<string, AbortController>()

  function abort(channel: string) {
    pending.get(channel)?.abort()
    pending.delete(channel)
  }

  // 同通道仅保留最新查询，写请求独立完成。
  async function latest<T>(channel: string, run: (signal: AbortSignal) => Promise<T>) {
    abort(channel)
    const controller = new AbortController()
    pending.set(channel, controller)
    const timer = setTimeout(() => controller.abort(new Error("读取超时，请检查连接后重试。")), 20000)
    try {
      const result = await run(controller.signal)
      controller.signal.throwIfAborted()
      return result
    } catch (err) {
      controller.signal.throwIfAborted()
      controller.abort()
      throw err
    } finally {
      clearTimeout(timer)
      if (pending.get(channel) === controller) pending.delete(channel)
    }
  }

  async function request<T>(path: string, { params, method = "GET", payload, signal }: Options = {}): Promise<T> {
    const url = new URL("/api/" + path, window.location.origin)
    for (const [name, value] of Object.entries(params ?? {})) {
      if (value != null) url.searchParams.set(name, String(value))
    }
    if (method === "GET" && path.startsWith("traffic/")) url.searchParams.set("device", getDeviceSource())
    const options: RequestInit = { method, signal }
    if (payload !== undefined) {
      options.headers = { "Content-Type": "application/json" }
      options.body = JSON.stringify(payload)
    }
    const response = await fetch(url, options)
    let data
    try {
      data = await response.json()
    } catch (err) {
      if (isAbortError(err)) throw err
      if (response.ok) throw new Error("服务返回的数据格式有误，请刷新重试", { cause: err })
    }
    if (!response.ok) {
      const message = typeof data?.error === "string" && data.error
      throw new Error(message || `请求失败（HTTP ${response.status}）`)
    }
    return data
  }

  async function write<T>(path: string, method: "PUT" | "DELETE", payload?: unknown) {
    const controller = new AbortController()
    const timer = setTimeout(() => controller.abort(), 30000)
    try {
      return await request<T>(path, { method, payload, signal: controller.signal })
    } catch (err) {
      if (controller.signal.aborted || err instanceof TypeError || (err instanceof Error && err.cause)) {
        throw new UnconfirmedWrite("未收到完整响应，请刷新看板核对结果。", { cause: err })
      }
      throw err
    } finally {
      clearTimeout(timer)
    }
  }

  const read = <T>(channel: string, path: string, params?: Params) =>
    latest(channel, signal => request<T>(path, { params, signal }))
  const switchPath = "auto-switch/settings"

  return {
    abort, read, write,
    refreshProviders: <T>() => latest("providers", signal => request<T>("subscriptions/providers", { method: "POST", signal })),
    fetchCatalog: (live = false) => read<Catalog>("catalog", "devices", { live: live ? 1 : undefined }),
    fetchUsage: (period: string) => read<Usage | null>("usage", "traffic/plan", { period }),
    fetchAggregate: (params: Params) => read<Ranking[]>("ranking", "traffic/aggregate", params),
    fetchTrend: (params: Params) => read<Point[] | GroupedTrend>("trend", "traffic/trend", params),
    fetchSecondary: (params: Params) => read<Ranking[]>("secondary", params.group === "device"
      ? "traffic/devices-by-host" : "traffic/substats", params),
    fetchDetails: (params: Params) => read<Detail[]>("details", "traffic/details", params),
    fetchSettings: () => read<Settings>("settings", "settings"),
    saveSettings: (payload: Settings & { preferencesOnly?: boolean }) => write<{ ok: boolean; url: string }>("settings", "PUT", payload),
    clearTraffic: () => write<{ ok: boolean }>("traffic/logs", "DELETE"),
    fetchBadge: () => read<SwitchSettings>("autoSwitch", switchPath),
    saveSwitch: (payload: SwitchSettings) => write<SwitchSettings>(switchPath, "PUT", payload),
    replaySwitch: (settings: SwitchSettings, days: number) => latest("replay", signal =>
      request<SwitchReplay>("auto-switch/replay", { method: "POST", payload: { settings, days }, signal })),
    fetchGroups: () => read<Group[]>("groups", "auto-switch/groups"),
    fetchEvents: () => read<SwitchEvent[]>("events", "auto-switch/events"),
  }
}
