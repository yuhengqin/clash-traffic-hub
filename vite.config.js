import { appendFileSync, readFileSync } from "node:fs"
import vue from "@vitejs/plugin-vue"
import { defineConfig } from "vite"

export default defineConfig({
  root: "web",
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
