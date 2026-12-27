import { test } from "node:test"
import assert from "node:assert/strict"
import { groupSoftware } from "../web/core/ranking.ts"
import { flow, known, parseValues, termsFor } from "../web/core/explore.ts"

test("相邻列流带守恒，路径中同名的不同维度互不合并", () => {
  const paths = [
    { device: "A", process: "A", host: "a", outbound: "d", upload: 1, download: 4 },
    { device: "A", process: "b", host: "a", outbound: "d", upload: 3, download: 2 },
    { device: "B", process: "b", host: "b", outbound: "x", upload: 7, download: 3 },
  ]
  const graph = flow(paths)
  assert.equal(graph.sum, 20)
  assert.equal(graph.nodes.length, 8)
  for (const node of graph.nodes) {
    const into = graph.links.filter(e => e.to === node), out = graph.links.filter(e => e.from === node)
    if (node.field !== "device") assert.equal(into.reduce((sum, e) => sum + e.total, 0), node.total)
    if (node.field !== "outbound") assert.equal(out.reduce((sum, e) => sum + e.width, 0), node.size)
    assert.ok(node.y >= 0 && node.y + node.size <= graph.height)
  }
  for (const layout of [graph, flow(paths.slice(0, 1))]) {
    for (const edge of layout.links) {
      const [a, b] = edge.curve.split(" C")
      for (const [y, n] of [[Number(a.split(",")[1]), edge.from], [Number(b.split(",").at(-1)), edge.to]]) {
        assert.ok(y - edge.width / 2 >= n.y - 1e-9)
        assert.ok(y + edge.width / 2 <= n.y + n.size + 1e-9)
      }
    }
  }
  assert.deepEqual(flow([]).nodes, [])
})
test("日历区分缺采和已观测的零流量，洞察下钻精确匹配主机", () => {
  for (const coverage of ["partial", "unobserved", "expired"]) {
    assert.equal(known({ coverage, upload: 0, download: 0 }), false)
  }
  assert.equal(known({ coverage: "observed", upload: 0, download: 0 }), true)
  assert.equal(known({ coverage: "observed", upload: 0, download: 0, inexact: true }), false)
  assert.equal(known({ coverage: "observed", upload: 0, download: 0, archived: true }), false)
  assert.equal(known({ coverage: "observed", upload: 0, download: 0, missingSourceBytes: 15 }), false)
  assert.deepEqual(termsFor({ process: "A", host: "foo.test", outbound: "proxy" }).map(c => c.field), ["process", "hostExact", "outbound"])
  assert.deepEqual(parseValues("  A，B, A  "), ["A", "B"])
})

test("软件归组仅合并常见名称，保留原始进程与字节", () => {
  const rows = ["chrome.exe", "Google Chrome Helper (Renderer)", "chromedriver", "Code", "Code Helper"].map(
    (label, i) => ({ label, upload: i, download: 5, total: i + 5 }))
  const groups = groupSoftware(rows)
  assert.equal(groups.length, 3)
  assert.deepEqual(groups[0].processes, rows.slice(0, 2))
  assert.equal(groups[0].total, 11)
  assert.equal(groups[1].label, "chromedriver")
  assert.equal(groups[2].label, "Visual Studio Code")
  assert.equal(groups.reduce((sum, row) => sum + row.total, 0), 35)
})
