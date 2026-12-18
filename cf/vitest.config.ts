// Worker 测试配置（前端测试已迁至仓库根 vitest.config.ts）。
//
// 双项目：
// - unit：worker 下的纯 Node 逻辑测试；
// - integration：wrangler.jsonc 驱动的 workerd 集成测试（KV / Rate Limiting / assets / SELF.fetch）。
//
// 归属写在同一处：`npm test` 一条命令跑全部，漏跑任何一个项目都没有信号。
import { cloudflareTest } from "@cloudflare/vitest-plugin";
import { configDefaults, defineConfig } from "vitest/config";

export default defineConfig({
  test: {
    projects: [
      {
        test: {
          name: "worker-unit",
          include: ["worker/**/*.test.ts"],
          exclude: [...configDefaults.exclude, "worker/index.test.ts"]
        }
      },
      {
        // 入口与绑定全部从 wrangler.jsonc 读，测试 env 与真实部署同源。
        // ADMIN_TOKEN 走 miniflare 覆盖：它是要部署的配置文件，
        // 明文管理端凭据不进仓库；测试注入固定值即可全链路可跑。
        plugins: [
          cloudflareTest({
            wrangler: { configPath: "./wrangler.jsonc" },
            miniflare: {
              bindings: {
                ADMIN_TOKEN: "test-admin-token"
              }
            }
          })
        ],
        test: {
          name: "worker-integration",
          include: ["worker/index.test.ts"]
        }
      }
    ]
  }
});
