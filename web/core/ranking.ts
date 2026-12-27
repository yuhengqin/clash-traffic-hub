import type { Ranking } from "./models.ts"

export interface RankedRow extends Ranking { processes?: Ranking[] }

// 只合并常见的进程名变体，保留原名用于查询、复制和对比。
function software(label: string) {
  const name = label.replace(/\.exe$/i, "").replace(/ Helper(?: \([^)]+\))?$/i, "")
  switch (name.toLowerCase()) {
    case "chrome": case "google chrome": return "Google Chrome"
    case "msedge": case "microsoft edge": return "Microsoft Edge"
    case "code": case "visual studio code": return "Visual Studio Code"
    default: return name || label
  }
}

export function groupSoftware(rows: Ranking[]): RankedRow[] {
  const families = new Map<string, Ranking[]>()
  for (const row of rows) {
    const key = software(row.label).toLowerCase()
    if (!families.has(key)) families.set(key, [])
    families.get(key)!.push(row)
  }
  return Array.from(families.values(), processes => {
    if (processes.length === 1) return processes[0]
    const group = { label: software(processes[0].label), upload: 0, download: 0, total: 0, processes }
    for (const row of processes) {
      group.upload += row.upload
      group.download += row.download
      group.total += row.total
    }
    return group
  })
}
