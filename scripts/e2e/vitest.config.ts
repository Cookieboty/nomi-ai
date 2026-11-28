import { createVitest } from '../../vitest.base.ts';

// 无头 e2e：真实 Go 内核 + 视图 + 假 CLI（入口 scripts/e2e/run.mjs，`pnpm test:e2e`）。
// 每个用例文件起一个应用进程，文件之间串行（共享一个显示，也避免抢端口 / CPU 带来的抖动）。
export default createVitest({
  environment: 'node',
  include: ['scripts/e2e/specs/**/*.e2e.ts'],
  overrides: {
    test: {
      name: 'e2e',
      passWithNoTests: false,
      testTimeout: 90_000,
      hookTimeout: 120_000,
      fileParallelism: false,
      pool: 'forks',
      retry: 0,
      coverage: { enabled: false },
    },
  },
});
