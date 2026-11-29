# 测试

| 层级     | 位置                                   | 运行                                  | 跑什么                                                                                                                                             |
| -------- | -------------------------------------- | ------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------- |
| 视图单测 | `packages/*/{src,tests}/**`            | `pnpm test`                           | 视图与共享包（Vitest）；跑完各包再跑脚本测试                                                                                                       |
| 脚本测试 | `scripts/__tests__`                    | `pnpm test:root`                      | 仓库级规则：changelog / changeset、发布与签名、turbo 输入、品牌名与 appId、角色名扫描、语义事件名、体积预算                                        |
| Go 测试  | `apps/desktop-go/**/*_test.go`         | `cd apps/desktop-go && go test ./...` | Go 内核与 Wails 壳；macOS 加 `-tags private_mac_apis`，Linux 加 `-tags gtk3`                                                                       |
| 无头 E2E | `scripts/e2e/specs/*.e2e.ts`           | `pnpm test:e2e`                       | 真实 Go 程序 + 视图 + 假 CLI：对话、ACP 计划 / 工具 / diff、审批、权限模式、斜杠命令、会话列表与续接、打断、分屏                                   |
| 安装验证 | `apps/desktop-go/ci/verify-*.{sh,ps1}` | CI（`desktop-go-package.yml`）        | 三平台安装包：安装、启动、桌面角色窗口；Windows 另验应用内更新的静默覆盖安装；mac 打包后用真实 `-mac.zip` 跑一次原地替换（`TestVerifyMacAppReal`） |

2.2.0 起 Electron 版与 Node 内核已删除，跑在它们上面的无界面 E2E（`e2e/`）、真实应用 E2E（`e2e-headed/`）、
浏览器冒烟（`dev:web` / `smoke:web`）、真实 CLI 一致性测试（`e2e-cli/`）以及 Go 版与 TS 内核的 parity 比对一并去掉了。
2.5.5 起在 Go 版上重新提供无头 E2E（`scripts/e2e`，见下文），只用假 CLI，不再有真实 CLI 一致性测试。

## 无头 E2E（`pnpm test:e2e`）

```bash
pnpm test:e2e                         # 构建视图与 Go 程序，再跑全部用例
pnpm test:e2e -- --skip-build         # 复用上次构建（apps/desktop-go/build/e2e/nomi-e2e）
pnpm test:e2e -- --skip-build approval # 只跑文件名含 approval 的用例（其余参数原样交给 vitest）
pnpm test:e2e -- --repeat 3           # 连跑 3 次，验证稳定
```

- **跑的是什么**：`scripts/e2e/run.mjs` 用 `apps/desktop-go/frontend/build.mjs` 构建视图、`go build`（Linux 加 `-tags gtk3`）
  构建真实程序，再用 Vitest 跑 `scripts/e2e/specs/*.e2e.ts`。每个用例文件在一个隔离沙箱里启动一个程序进程：
  `NOMI_WEB_VIEWS` 让视图走回环 HTTP，由 Playwright（仓库已有的 `playwright` 依赖，无头 Chromium）打开对话窗口；
  `NOMI_POC_CTL` 取视图地址与退出；需要断言没有界面入口的过程（如 `harness.listAcpSessions`、篡改的审批选项）时，
  `lib/contract.ts` 用视图同一份地址与 token 直连内核的契约 WebSocket。
- **隔离**：临时 HOME / `NOMI_APP_DATA`、内存钥匙串（`NOMI_TEST_MEMORY_KEYRING=1`）、模型网关换空闲端口、不检查更新；
  传给程序的环境变量是白名单（本机的 API Key、token、CLI 配置目录一律不带）。agent 全部走 `scripts/mock-cli`
  （`NOMI_USE_MOCK_CLI=1`，拷进沙箱），Grok 的「已登录」是沙箱里写的假 `auth.json`，不花钱、不碰真实账号与 userData。
- **假 Grok 的 e2e 开关**（`scripts/mock-cli/mock-grok.mjs`）：提问里带 `[e2e:plan]`（计划 + 带 diff 的编辑工具调用）、
  `[e2e:perm]`（请求工具权限）、`[e2e:slow]`（一直等到被打断）、`[e2e:stream]`（分段慢速推送回复）；
  `NOMI_MOCK_GROK_COMMANDS=1` 推 ACP 斜杠命令，`NOMI_MOCK_GROK_LIST=<file>` 支持 `session/list`，
  `NOMI_MOCK_GROK_ACP_LOG=<file>` 记下 CLI 收到的每个请求与审批应答（用例据此断言后端行为）。
- **显示**：Wails 窗口需要显示；Linux 上没有 `DISPLAY` 时 `run.mjs` 自动套一层 `xvfb-run`（`apt install xvfb`）。
  Playwright 的浏览器第一次要装：`pnpm exec playwright install chromium`。
- **写用例**：选择器用无障碍名称或 `data-testid`（`lib/ui.ts` 封装了常用操作），按条件等待（Playwright 的 `expect`
  自动重试、`expect.poll`），不写固定 sleep。失败时截图、无障碍结构和内核日志尾部写到
  `apps/desktop-go/build/e2e/artifacts`（`NOMI_E2E_ARTIFACTS` 可改），`NOMI_E2E_KEEP=1` 保留沙箱目录。

## 覆盖率

各包的覆盖率在 CI 里统计（`CI` 环境变量存在时自动开启，本地单跑一个文件不用背这份开销），
下限写在每个包的 `vitest.config.*`（渲染进程用根目录 `vitest.base.ts` 的 `coverageConfig`）：

- 下限比当时的实测低 2~3 个点，只拦「覆盖率下滑」，不拦正常的代码挪动；调高随便，调低要在 PR 里写理由。
- 门槛只在整包跑时才有意义：单独跑某个测试文件时覆盖率一定很低，不要在本地用 `CI=1` 跑单文件。

## 视图单测里的异步：等「做完」，不等时间

视图（`packages/ai-chat/tests`）的用例不要用 `await waitFor(() => …)` / `findBy*` 等界面出结果：它们按时间轮询，
默认 1 秒就放弃，CI 机器一慢就翻车（2.1.2 的 `historySidebar` 在 Windows 上就是这样挂的）。改用
`tests/helpers/fakeApi.ts` 的 `await untilIdle()`：等假内核没有还没返回的调用、界面也更新完（按轮数判定，不设超时），
之后同步断言。界面里有延时发请求的（如本机历史挂载 120ms 后才读），用例开 `vi.useFakeTimers()`，`untilIdle`
每一轮直接执行已排上的定时器。存量用例还有很多 `waitFor`，改到哪个文件就顺手换掉。

视图不在 Nomi 窗口里时（测试、浏览器预览）`services/api.ts` 的 `hasTransport()` 为 false，契约调用以
`BRIDGE_MISSING` 失败；要假内核的用例用 `tests/helpers/fakeApi.ts`，或在 `@nomi-ai/ai-sdk-client` 的测试里用
`installSharedTransport(createFakeServer().connect())`。

## Go 测试

- 测试里通往仓库其它位置的路径用 `internal/repotest` 的 `RepoPath`（往上找 `pnpm-workspace.yaml`），不数 `..`；
  环境缺失（tzdata、node 等）用 `repotest.SkipOrFail`：本地跳过，CI（`CI=true`）里失败。
- 假模型在 `internal/mockllm`；agent 的假 CLI 在仓库根目录 `scripts/mock-cli`（`NOMI_USE_MOCK_CLI=1` 时
  `cli.MockCliBin` 从当前目录往上找到它们，用来代替真实 CLI）。
- 等子进程 / 异步落盘里发生的事要按条件等（带说明的超时），不要数固定次数的轮询或断言墙钟耗时。
- CI 用 `apps/desktop-go/ci/go-test.sh`：先 `go vet`，再 `go test -race`；失败的包重跑一次，第二次通过记为不稳定
  （`::warning::` + job summary），两次都失败才算失败。

改了 `packages/contract` 要同步 Go 侧生成的契约：

```bash
pnpm --filter @nomi-ai/contract build
node scripts/go-contract/gen.mjs          # 写入；--check 只检查（CI 在 Linux 上跑）
```

`packages/i18n` 的词典改了跑 `pnpm i18n:sync` 同步到 `apps/desktop-go/internal/core/i18n/locales`
（`dict_test.go` 比对两份，`pnpm check:i18n` 在 CI 里查漂移）。

## 角色名扫描

`pnpm check:character-leak`（`scripts/check-character-leak.mjs`，CI 的 quality 里跑）静态扫描源码、界面文案、
`packages/*/index.html` 与 `packages/*/public`、Go 版各平台打包模板、非官方角色包，指桌面角色的地方不得写死官方角色名
（规则在 `scripts/lib/characterLeak.mjs`），允许清单里每一项都要写理由且必须命中。

## 体积预算

```bash
pnpm build
node scripts/check-bundle-budget.mjs [--strict]   # 首屏 JS / CSS 体积预算（scripts/bundle-budgets.json）
```

体积预算按 `dist/index.html` 的入口 script + modulepreload + stylesheet 统计，并禁止语法高亮器出现在首屏 chunk。CI 里只报告（`::warning` 注解 + job summary，`continue-on-error`），不会变红；加 `--strict` 才失败。调高预算要在 PR 里写明原因。

## CI

什么事件跑哪些 job 见 [CI 触发规则](ci.md)。

- `ci.yml`：`quality`（普通 PR 只在 Ubuntu，带 `ci:full` 与 push `main` 时三平台）：许可、i18n、角色名扫描、角色包契约、
  前端规范、typecheck、lint、单元测试、构建、脚本测试；Ubuntu 上追加首屏体积预算报告（不阻塞）。PR 上另跑 `changeset status`。
- `desktop-go.yml`：三平台 `go vet` + `go test`，契约生成漂移检查，构建与体积、macOS 透明窗口验证、内存实测（只报告）；
  Ubuntu 上跑无头 E2E（`e2e` job，失败时上传 artifacts）。
- `desktop-go-package.yml`：安装包打包、安装验证、更新清单与 Release，见 [RELEASE.md](../RELEASE.md)。
