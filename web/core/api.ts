import type { Catalog, Detail, Group, Point, Ranking, Settings, SwitchEvent, SwitchSettings } from "./models.ts"

type Params = Record<string, number | string | undefined>
interface Options {
  params?: Params
  method?: "GET" | "PUT" | "DELETE"
  payload?: unknown
  signal?: AbortSignal
}

export function isAbortError(err: unknown) {
  return err instanceof Error && err.name === "AbortError"
}

export function isPartialArchiveError(err: unknown) {
  return err instanceof Error && /早期记录|完整的 UTC 日期/.test(err.message)
}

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
    try {
      const result = await run(controller.signal)
      controller.signal.throwIfAborted()
      return result
    } catch (err) {
      controller.signal.throwIfAborted()
      controller.abort()
      throw err
    } finally {
      if (pending.get(channel) === controller) pending.delete(channel)
    }
  }

  async function request<T>(path: string, { params, method = "GET", payload, signal }: Options = {}): Promise<T> {
    const url = new URL("/api/" + path, window.location.origin)
    for (const [name, value] of Object.entries(params ?? {})) {
      if (value != null) url.searchParams.set(name, String(value))
    }
    if (path.startsWith("traffic/")) url.searchParams.set("device", getDeviceSource())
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

  const read = <T>(channel: string, path: string, params?: Params) =>
    latest(channel, signal => request<T>(path, { params, signal }))
  const switchPath = "auto-switch/settings"

  return {
    abort,
    fetchCatalog: (live = false) => read<Catalog>("catalog", "devices", { live: live ? 1 : undefined }),
    fetchAggregate: (params: Params) => read<Ranking[]>("ranking", "traffic/aggregate", params),
    fetchTrend: (params: Params) => read<Point[]>("trend", "traffic/trend", params),
    fetchSecondary: (params: Params) => read<Ranking[]>("secondary", params.group === "device"
      ? "traffic/devices-by-host" : "traffic/substats", params),
    fetchDetails: (params: Params) => read<Detail[]>("details", "traffic/details", params),
    fetchSettings: () => read<Settings>("settings", "settings"),
    saveSettings: (payload: Settings) => request<{ ok: boolean; url: string }>("settings", { method: "PUT", payload }),
    clearTraffic: () => request<{ ok: boolean }>("traffic/logs", { method: "DELETE" }),
    fetchBadge: () => read<SwitchSettings>("autoSwitch", switchPath),
    saveSwitch: (payload: SwitchSettings) => request<SwitchSettings>(switchPath, { method: "PUT", payload }),
    // 三个端点属于同一次弹窗刷新，共用信号，避免互相取消。
    fetchAutoSwitch: () => latest("autoSwitch", signal => Promise.all([
      request<SwitchSettings>(switchPath, { signal }),
      request<Group[]>("auto-switch/groups", { signal }),
      request<SwitchEvent[]>("auto-switch/events", { signal }),
    ])),
  }
}
