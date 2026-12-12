const channels = {
  "/api/devices": "catalog",
  "/api/traffic/aggregate": "aggregate",
  "/api/traffic/trend": "trend",
  "/api/traffic/substats": "secondary",
  "/api/traffic/devices-by-host": "secondary",
  "/api/traffic/details": "details",
  "/api/settings": "settings",
  "/api/auto-switch/settings": "autoSwitch",
  "/api/auto-switch/groups": "autoSwitch",
  "/api/auto-switch/events": "autoSwitch",
}

/** 主动取消与被更新请求取代均不应显示为加载失败。 */
export function isAbortError(err) {
  return err?.name === "AbortError"
}

/** 日汇总无法精确拆分时，可以提示扩大到完整 UTC 日期。 */
export function isPartialArchiveError(err) {
  return /早期记录|完整的 UTC 日期/.test(err?.message ?? err)
}

/**
 * 创建独立的看板客户端。GET 使用 fetchJSON(path, params, channel)，
 * 写入使用 sendJSON(path, method, payload) 或 deleteJSON(path)。
 * 同通道仅保留最新查询，写操作独立完成。abort(channel) 可提前取消整个通道。
 * @param {{getDeviceSource: () => string}} options 每次请求读取当前设备。
 */
export function createApiClient({ getDeviceSource }) {
  const pending = new Map()

  function abort(channel) {
    pending.get(channel)?.abort()
    pending.delete(channel)
  }

  async function latest(channel, run) {
    abort(channel)
    const controller = new AbortController()
    pending.set(channel, controller)
    try {
      const result = await run(controller.signal)
      // 即使底层没有及时响应取消，也不能交付已被取代的结果。
      controller.signal.throwIfAborted()
      return result
    } catch (err) {
      controller.signal.throwIfAborted()
      // 同批读取中有一路失败，停止仍在进行的其余读取。
      controller.abort()
      throw err
    } finally {
      if (pending.get(channel) === controller) pending.delete(channel)
    }
  }

  async function request(path, { params, method = "GET", payload, signal } = {}) {
    const url = new URL(path, window.location.origin)
    for (const [name, value] of Object.entries(params ?? {})) {
      if (value != null) url.searchParams.set(name, value)
    }
    if (url.pathname.startsWith("/api/traffic/")) url.searchParams.set("device", getDeviceSource())
    const options = { method, signal }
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
      throw Object.assign(new Error(message || `请求失败（HTTP ${response.status}）`), { status: response.status })
    }
    return data
  }

  function fetchJSON(path, params, channel = channels[path]) {
    const run = signal => request(path, { params, signal })
    return channel ? latest(channel, run) : run()
  }

  // 三个端点属于同一次弹窗刷新，使用同一信号并行拉取，避免相互取消。
  function fetchAutoSwitch() {
    return latest("autoSwitch", async signal => {
      const [settings, groups, events] = await Promise.all(
        ["settings", "groups", "events"].map(name => request(`/api/auto-switch/${name}`, { signal })),
      )
      return { settings, groups, events }
    })
  }

  return {
    abort, fetchJSON, fetchAutoSwitch,
    fetchCatalog: (live = false) => fetchJSON("/api/devices", { live: live ? 1 : undefined }),
    fetchAggregate: params => fetchJSON("/api/traffic/aggregate", params),
    fetchTrend: params => fetchJSON("/api/traffic/trend", params),
    fetchSecondary: params => fetchJSON(params.group === "device"
      ? "/api/traffic/devices-by-host" : "/api/traffic/substats", params),
    fetchDetails: params => fetchJSON("/api/traffic/details", params),
    fetchSettings: () => fetchJSON("/api/settings"),
    sendJSON: (path, method, payload) => request(path, { method, payload }),
    deleteJSON: path => request(path, { method: "DELETE" }),
  }
}
