import { appendFileSync, readFileSync } from "node:fs"
import vue from "@vitejs/plugin-vue"
import { defineConfig } from "vite"

export default defineConfig({
  root: "web",
  server: {
    host: "127.0.0.1",
    port: 5173,
    strictPort: true,
    cors: false,
    // 工作区可能同时存放正式数据库和备份。
    fs: { allow: [".", "../node_modules"] },
    proxy: {
      "^/(api/|health$|LICENSE$|third-party\\.txt$)": {
        target: "http://127.0.0.1:18080",
        // 保留浏览器的 Host 和 Origin，由 Hub 照常校验同源请求。
        bypass(req, res) {
          if (req.socket.remoteAddress !== "127.0.0.1") return false
          if (req.method === "GET" || req.method === "HEAD") return
          res.writeHead(405, { Allow: "GET, HEAD", "Content-Type": "application/json; charset=utf-8" })
          res.end(JSON.stringify({ error: "开发预览只读，请在正式看板操作。" }))
          return req.url
        },
      },
    },
  },
  preview: { proxy: {} },
  plugins: [
    vue(),
    {
      name: "third-party-notices",
      apply: "build",
      writeBundle() {
        // ECharts 的 NOTICE 和内嵌 d3 代码的授权独立于包的 LICENSE。
        for (const file of ["NOTICE", "licenses/LICENSE-d3"]) {
          const notice = readFileSync("node_modules/echarts/" + file, "utf8")
          appendFileSync("web/dist/third-party.txt", "\n" + notice)
        }
        // 这些 MIT 包的 npm 发行物仅声明许可类型，补齐作者及条款。
        appendFileSync("web/dist/third-party.txt", "\n" + readFileSync("web/notices.txt", "utf8"))
      },
    },
  ],
  build: {
    rolldownOptions: {
      output: {
        // Go 嵌入目录会跳过下划线开头的文件，Vue 的共享辅助模块也必须随程序发布。
        chunkFileNames: ({ name }) => /^[_.]/.test(name) ? "assets/shared-[name]-[hash].js" : "assets/[name]-[hash].js",
        codeSplitting: {
          groups: [
            { name: "echarts", priority: 2, test: /node_modules[\\/]echarts[\\/]/ },
            { name: "zrender", priority: 3, test: /node_modules[\\/]zrender[\\/]/ },
            { name: "ui", test: /node_modules/ },
          ],
        },
      },
    },
    license: { fileName: "third-party.txt" },
  },
})
