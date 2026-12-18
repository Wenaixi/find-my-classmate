// 前端测试配置（Worker 测试在 cf/vitest.config.ts）。
// 前端与纯逻辑测试跑在 Node 里，需要 DOM 的文件用 @vitest-environment jsdom 单文件声明。
import { defineConfig } from "vitest/config";

export default defineConfig({
  // vitest 读本文件、不读 vite.config.ts，因此测试锚点开关必须在这里再声明一次。
  define: { __OD_ID__: JSON.stringify(true) },
  test: {
    include: ["src/**/*.test.{ts,tsx}"]
  }
});
