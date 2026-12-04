# 安全边界

用户能看到的说明见 [features/privacy-security.md](../features/privacy-security.md)；本页列实现位置，改这些代码前先看这里。

## 视图 ⇄ 内核

- 视图只经契约访问内核（[contract.md](contract.md)）：每个窗口一个一次性 token，内核按 token 认出调用方界面；过程的 `surfaces` /
  `dangerous` 由 `internal/contract/frames.go` 的守卫判定。WebSocket 只监听 `127.0.0.1`。
- 拖入文件的本机路径由宿主从原生拖放事件里拿（`wailsshell` 的 WindowFilesDropped），视图交不出任意路径。
- 视图只带项目 id（Nomi 对话 `extra.projectId`、新标签 `projectId`），不带目录：项目的文件夹由内核从 `core/projects` 实时取，每次用前按工作区根规则再校验，不认就按没有处理；视图带来的 `extra.cwd` 一律丢掉。

## 桌面能力（Nomi 的文件 / 命令工具）

`apps/desktop-go/internal/core/workspace/desktop`：

| 文件                                 | 作用                                                                                                                                                                                                                                                                            |
| ------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `path_guard.go`                      | 授权作用域 + 黑名单 + 路径规范化 + realpath 防符号链接逃逸                                                                                                                                                                                                                      |
| `workspace.go`                       | 项目的文件夹（`Workspace`：主文件夹 + 其余文件夹）作为隐式读写作用域；拒绝过宽的根（家目录、盘符根等）                                                                                                                                                                          |
| `protected_paths.go`                 | 用户的受保护文件夹（存 realpath）与放行给 agent 的环境变量；`CheckCliWorkspace` 给 agent 标签的工作目录用同一套规则                                                                                                                                                             |
| `permission_broker.go`、`consent.go` | 授权作用域、工具策略、确认请求、云端外发同意；何时需要用户确认                                                                                                                                                                                                                  |
| `command_class.go`                   | 命令的确定性分类（读凭据、不可逆操作、对外副作用）                                                                                                                                                                                                                              |
| `command_review.go`                  | `workspace_run` 的命令先交辅助模型判风险：低风险放行，拿不准 / 高风险交给人确认（卡片带等级与理由）；不替用户拒绝。发给审核模型前会打码密钥 / 令牌和本机主目录；审核卡片与设置里写明会发送命令全文。                                                                            |
| `command_rules.go`                   | 命令白名单：白名单式，只收 `ruleSubcommands` 列出的「程序 + 子命令」与 `ruleProgramsAlone` 里的检查工具，危险参数（`unsafeRuleArgs`）与 `command_class.go` 的分类永不进；读过外部内容的一轮、污染后写过文件（暂停到用户亲手确认一次命令）、`manual` 模式、显式 `ask` 策略都不认 |
| `outbound_guard.go`                  | 发给云端模型前，按设置挡下或替换附件正文与 agent 输出                                                                                                                                                                                                                           |
| `audit_log.go`                       | 桌面工具调用审计（`desktop-YYYY-MM.jsonl`，参数脱敏）                                                                                                                                                                                                                           |
| `undo_journal.go`                    | 可撤销操作的逆操作日志                                                                                                                                                                                                                                                          |

## Agents（CLI 子进程）

Agents 以用户身份运行。Nomi 在 `internal/core/coding/cli/harness` 加下面几条，与权限档位无关：

- **工作目录**：`Deps.CwdCheck`（接 `desktop.PermissionBroker.CheckCliWorkspace`，与 Nomi 对话工作区同一套：不能过宽、不能在内置或用户的受保护文件夹里）。
  新建标签、换目录、每次起 CLI 前都查（`spawn.go` 的 `cwdErr`）。
- **项目的其余文件夹**：标签只记 projectId，其余文件夹每次启动时从 `core/projects` 实时取（建 / 改项目时已逐个过工作区根规则，取的时候再查），
  交给 CLI（`--add-dir` / `writableRoots` / `additionalDirectories`），系统沙箱里与工作目录一样可写（「计划」只读）。见 [coding-agents.md「项目」](coding-agents.md#项目)。
- **环境变量**：`CliChildEnv` 先用 `cli.ScrubSecretEnv`（`internal/core/coding/cli/envscrub.go`）去掉继承来的凭据类变量（令牌、密码、云账号密钥、
  连接串），模型服务的凭据与用户放行的变量（`Deps.EnvAllow`）除外；Nomi 自己注入的变量（标签令牌、官方账号目录）不受影响。
  Nomi 的 `workspace_run` 用同一套环境（`igtools_wiring.go` 的 `desktopShellEnv`）。
- **Codex 联网**：`codexNetwork` 默认关，落盘键 `codexNetworkAllowed`（只在用户打开过时为真）；「自动改文件」的审批策略是 `on-request`，
  越出沙箱由 Codex 发审批，进权限队列。（Nomi 的沙箱开着时 Codex 自己不套沙箱，这一项不起作用，见下。）

### 系统级沙箱（macOS）

**威胁模型**：沙箱防的是 agent**误操作**与**被提示注入后顺手外泄 / 改坏东西**（读凭据、改用户的配置、写到项目外），不防一个铁了心的恶意进程：
它是「默认放行 + 按位置拒绝」的黑名单，网络不限，进程能做的其余事情（起子进程、连非本机的服务）都照常。能把风险降下来的是拒读敏感内容、
清理环境变量、只放行少数可写位置，以及下面这些不让借道的口子；更严格的隔离（容器、虚拟机）不在这里。

`internal/core/coding/cli/sandbox` + `harness/sandbox.go`。每个会话进程（Claude 常驻进程、Codex app-server / exec、ACP、每轮一个进程的 CLI）都用
`/usr/bin/sandbox-exec -p <配置>` 包起来（`spawnCLI` → `spawnHarness`），配置按标签、按启动生成（`sandbox.Profile`）：

- 默认放行，按类别**拒读内容**（`file-read-data`，列目录、stat 不拦）：SSH 与 Git 凭据（含 GitHub CLI 令牌）、云账号凭据（含主目录下的
  `.pypirc` / `.gem/credentials` 发布令牌）、密钥与密码库（含 1Password CLI 的 `.config/op`）、浏览器数据（Chrome、Firefox、
  Edge、Brave、Arc、Chromium、Vivaldi、Opera、Safari）、个人数据（邮件 / 信息 / 日历 / 通讯录 / 备忘录 / 照片，以及 shell 与 REPL 的历史）、密钥文件（主目录与项目里的 `.env*`（`.env.example` 等除外）、`*.key`、私钥 `.pem` …），
  外加用户的受保护文件夹与 Nomi 自己的数据目录（`prompt-images` 与 CLI 的官方账号目录除外）。钥匙串不拦：拒读钥匙串文件会让 CLI 的官方登录失效，
  条目由系统自己的访问控制保护。主目录下的 `~/.pypirc` 照样拒读，但只当包管理器的例行读取，不弹授权请求（`RoutineRead`）。
  `~/.npmrc` 能读不能写：里面常配镜像源，拒读会让沙箱里的 npm 走默认源、nvm 每开一个 shell 都报错；写入仍拒（`write:config`，
  `script-shell`、`node-options` 等配置会让沙箱外的 npm 执行命令）。
- **写**放行：项目目录（计划模式除外）、临时目录、`/dev`、CLI 自己的目录（清单 `host.homeDirs`：`~/.claude`、`~/.codex`、`~/.kimi-code`、`~/.minimax`、`~/.gemini/antigravity-cli` …，加 `~/.claude.json*`）
  与 `host.homeEnv` 指向的账号目录 / 第三方私有目录、包管理器与构建缓存（`~/Library/Caches`、`~/.npm`、`go/pkg` …）、
  **工具状态**（主目录下的隐藏条目 `~/.*`、`~/.config`、`~/Library/Application Support`，`toolStateHome`：工具写日志、缓存、状态，
  如钩子脚本写 `~/.ai-usage`，不再弹授权请求）、用户授权过的文件夹 / 文件。主目录下的普通文件夹（文稿、桌面、下载、项目以外的代码目录）写之前要授权。
  放行之后再拒：没授权的凭据类别的文件夹与主目录这一层的凭据文件（`~/.ssh`、`~/.aws`、`~/.netrc` …，规则 `write`，照样弹授权请求）；
  「改了会在沙箱外执行命令」的东西（规则 `write:config`，不出授权请求）：CLI 的钩子与配置（`execConfigHome` 与清单 `host.execConfig`：
  `~/.claude/settings.json`、`~/.claude/hooks`、`~/.codex/config.toml`、`~/.gemini/settings.json`、`~/.kimi-code/config.toml`、`~/.minimax/config.yaml`、`~/.gemini/antigravity-cli/settings.json`）、
  别的工具启动时执行的配置（`homeExecConfig`：`~/.config/git`、Vim / Neovim、tmux、Hammerspoon、yarn / bun / curl 配置、direnv、
  Cursor / Windsurf / Claude 桌面版的 MCP 配置、VS Code / Cursor 的用户设置 …）、开机自启、PATH 里的可执行目录、shell 启动脚本与 `~/.gitconfig`；
  受保护文件夹与 Nomi 数据目录最后再拒一次。
- **本机的口子**：Unix socket 不受读写规则管，所以单独拒连（`network-outbound` 的 `remote unix-socket`）：ssh-agent
  （`/private/var/run/com.apple.launchd.*/Listeners`、`agent.sock`、`S.gpg-agent`）没授权 SSH 类别时拒连，同时从环境里去掉 `SSH_AUTH_SOCK`；
  Docker 的 `docker.sock`（Docker Desktop、Colima、OrbStack）没授权云账号类别时拒连。Apple Events（`appleevent-send`）一律拒：`osascript`
  能让终端、Finder 在沙箱外替它执行。这几条的拒绝只记日志。
- Seatbelt 不能嵌套（外层有拒绝规则时内层 `sandbox_apply` 失败），所以包起来时关掉 CLI 自己的沙箱：Claude `--settings {"sandbox":{"enabled":false}}`、
  Codex `dangerFullAccess` / `sandbox_mode="danger-full-access"`（审批策略照常）、Gemini `GEMINI_SANDBOX=false`、dsh `DSH_PERMISSION_MODE=danger-full-access`。
  网络不限（Seatbelt 只能按 IP 过滤，CLI 要连模型服务），靠拒读敏感内容与环境变量清理防外泄。
- 每条拒绝带 `(with message "nomi-sbx:<token>:<rule>")`。`sandbox.Monitor` 用 `log stream --predicate 'sender == "Sandbox" AND eventMessage CONTAINS "nomi-sbx:"'`
  读违规（普通用户可读，带进程、操作与真实路径），token 找回标签，`sandbox.Classify` 归成一项授权：类别、写某个文件夹（最小的范围：
  文件所在的文件夹，在 git 仓库里时到仓库根为止，不会放开 `~/Projects` 这类大文件夹）、写某个文件（所在文件夹太宽时，如主目录下的文件）、
  读某个密钥文件（`.env` 等按文件授权，不放开整类）、受保护文件夹（不能在对话里授权）。永不授权写入（`sandbox.NeverGrantable`，
  不出授权请求）：开机自启（`~/Library/LaunchAgents`、`/Library/LaunchAgents`、`/Library/LaunchDaemons`）、PATH 里的可执行目录
  （`~/.local/bin`、`~/bin`、`/usr/local/bin`、`/opt/homebrew/bin`、`~/go/bin`、`~/.cargo/bin`、`~/.bun/bin`、`~/.deno/bin`）、
  shell 配置（`~/.oh-my-zsh`、`~/.zsh`、fish / zsh 配置目录、`~/.zshrc` 等启动脚本、`~/.gitconfig`）。
  解析违规时整条消息只能是「拒绝一行 + 标签一行」、路径不能带控制字符，沙箱里的进程拿文件名伪造的标签对不上就丢弃。
  Nomi 数据目录的拒绝只记日志。新的请求同时发 `permission-needed`（`background` 时走桌面角色气泡与系统通知）。
- 授权请求挂在标签状态的 `sandboxPending` 上（不落盘，同一项只挂一次），agent 标签、委派卡片与任务详情都显示。`harness.sandboxReply` 回答：
  本会话允许（标签内存里）、始终允许（桌面设置 `cliSandboxAllow`：每一条都带 `project` = 工作目录所在 git 根的真实路径，只在这个项目里生效，
  按真实路径比对，符号链接的工作目录借不到别的项目的授权；加载与新增时都校验：类别存在、绝对路径、文件夹不太宽、不在永不授权的位置）、
  不允许（本会话不再问）。允许后 `recycleTab` 淘汰这个标签的旧 CLI（在跑就等这一轮结束），下次由用户发送消息时按新权限启动并续接会话。授权只改变权限，不代替用户发送「请继续」或自动开启下一轮；用户停止后也不会因授权而续跑。
- 任务预授权：任务授权的 `grant.sandbox`（类别 id），有 GitHub 对外能力时自动加 `ssh`（`tasks.SandboxGrants`）；建标签时写进
  `delegation.sandboxGrants`，`grantedFor` 当作已授权。只有内核自己的委派 / 任务路径能写 `delegation`：契约 `harness.tabCreate`
  只收视图能给的字段（backend、cwd、title、messages、permissionMode），视图带来的 `delegation` 等内部字段一律丢掉。
- 告诉 agent 它在沙箱里（`prompts/text/cli-sandbox.md`）：Claude 用 `--append-system-prompt`，别的 CLI 在 CLI 会话的第一条消息前带上（`withSandboxNote`）；
  被拒时停下说明、结束这一轮，不要绕路。说明里也写明 CLI 自己的配置目录（技能、提示词、插件）与 `~/.agents` 可读可执行；
  运行脚本报 "Permission denied" / 退出码 126 是脚本没有执行位，不是沙箱（沙箱拒绝是 "Operation not permitted"），
  改用解释器运行接着做，别当成沙箱拦截停下（`internal/core/coding/cli/sandbox/skills_test.go` 守住各内置 CLI 的技能目录）。
- 开关（`cliSandboxOff`，缺省开）、受保护文件夹、「始终允许」变了：`watchSandboxPolicy` → `SandboxPolicyChanged` 让常驻 CLI 按新配置重开。
- 其他平台 / 未启用系统级 FS 沙箱时 `sandbox.Supported()` 为假，CLI 照旧运行（状态 `unsupported`，界面提示）；工作目录检查与环境变量清理照常。
  **Windows `sandbox.Supported()` 必须始终返回 `false`**（Windows 下 `internal/procbox` 提供 Job Object 与 Restricted Token 进程边界加固，但不构成任意路径级文件系统沙箱）。
  **没有系统 FS 沙箱时，普通（非委派）L3 后台任务不会切到 auto**：agent 权限档停在 `acceptEdits`（可自动改文件，命令仍要确认），「按风险自动判断」和前台「全部自动」也不会自动放行命令，保持逐条确认（不要在 Windows 或未安装 `bwrap` 的 Linux 上静默沿用 macOS 的自动执行）。对于 **Nomi 对话委派的子 agent**，同步与后台均按 `DelegatePermissionMode(cli)` 取该 CLI 支持的最高档（通常为 `bypass`），且必须在批准确认卡上直接展示实际权限档与当前适用的宿主保护（系统沙箱开启/关闭/不支持、工作目录校验与环境变量清理）。

### 系统级沙箱（Linux `bwrap`）

Linux 下当系统 `PATH` 存在 `bwrap`（bubblewrap）时，`internal/core/coding/cli/sandbox` 通过 `bwrap_linux.go` / `bwrap.go`（`WrapSpec` → `BuildBwrapArgs`）提供文件系统挂载命名空间隔离。未检测到 `bwrap`，或探测发现它起不来（启动时用基础参数跑一次 `bwrap --ro-bind / / --dev /dev --proc /proc --die-with-parent true`，限时 5 秒并缓存结果；例如 Ubuntu 24.04 默认 `kernel.apparmor_restrict_unprivileged_userns=1` 限制非特权用户命名空间，bwrap 报 `setting up uid map: Permission denied`）时 `Supported()` 为假，并打一行告警说明退回上述非沙箱确认策略：

- **基础只读根与生命周期绑定**：`bwrap --ro-bind / / --dev /dev --proc /proc --die-with-parent`，父进程退出时自动销毁容器内进程。
- **按需读写 `--bind`**：仅对非 `plan` 模式的 `Cwd`、真实存在的临时目录与可写家目录（CLI 自有目录、包管理器缓存、`.config` 等）及 `Writable` 开放 `--bind`；在可写家目录之后再用 `--ro-bind` 将高危配置（`execConfigHome`、`homeExecConfig`、`neverGrantHome`、`neverGrantFiles`）重锁为只读，防止篡改 hooks / 启动脚本导致沙箱外代码执行。
- **敏感目录 `--tmpfs` 遮盖**：在 `--bind` 之后对真实存在的未授权类别目录（`Categories.Dirs`）、`NomiData` 及用户受保护目录 `Protected` 施加 `--tmpfs` 遮盖（受保护的单个文件以 `--ro-bind /dev/null` 遮盖；`NomiData` 下明确放行的 `ReadAllow` / `Writable` 子路径随后单独重绑恢复，受保护目录最后再次遮盖）。可授权的位置（类别目录、受保护目录）在 bwrap 支持 `--perms`（0.5+）时挂权限 `0000` 的空 tmpfs，沙箱里读写得到 `EACCES`（Permission denied）而不是「不存在」；`NomiData` 不可授权、且要在里面重绑子目录，仍是普通 tmpfs。类别 `Dirs` 里本身是文件的条目（`.pypirc`、各类 shell 历史）与受保护的单个文件同样按下文的占位文件遮盖。
- **按文件名的拒读规则（`Categories.Files`）**：macOS 按路径正则直接拒读；bwrap 只能挂载，所以 `bwrap_files.go` 在起进程前用同一套正则、同样的根（主目录，工作目录在主目录外时再加上工作目录，任意深度）找出命中的文件（`.netrc`、`.git-credentials`、`.env*`（`Except` 里的 `.env.example` 等除外）、`*.key` / `*.p12` / `*-private*.pem`、`*.kdbx` 等），逐个把一个放在 `NomiData/sandbox/deny-mask`、权限 `0000` 的空占位文件 `--ro-bind` 上去：沙箱里读得到 `EACCES`（能被 `DetectBwrapDenials` 认出、弹授权请求），写 / 改权限得到 `EROFS`、删除 / 改名得到 `EBUSY`，真实内容不会露出；不用 `/dev/null`，否则 CLI 读到的是空文件，认不出被挡，授权请求不会出现（没有数据目录时才退回 `/dev/null`）。授权沿用现有规则：类别授权放开该类别的文件，密钥文件按文件授权（`ReadFiles`）只放开那一个。扫描有界：不跟随符号链接目录；命中的是符号链接文件时挂到解析后的真实文件上（挂载跟着 inode，别的链接指过去同样被挡）；跳过 `.git` / `node_modules` 等与主目录下的缓存目录（`.cache`、`.npm`、`go/pkg`、`.rustup`、`Library` 等）以及已经整个遮盖的目录；上限 20 万个条目、深度 16、2000 个挂载，结果缓存 20 秒。上限之外、跳过目录里、以及进程启动后才在沙箱外出现的文件不遮盖；与 macOS 只拒读不同，被遮盖的已有文件在 Linux 上也不能写（`EROFS`，不弹授权请求；授权读取后照常可写，新建文件不受影响）。工作目录里有 `.env` 不会让 `CwdBlocked` 拦下启动（只看目录遮盖）。
- **违规 → 授权请求**：Linux 没有 macOS `log stream` 那样带 Nomi 标记的违规日志。`harness.emitEvent` 在 Linux 沙箱开着时把每条工具输出交给 `sandbox.DetectBwrapDenials`：同一行既有拒绝报错（Permission denied / Operation not permitted / EACCES / EPERM / PermissionError）、又有落在当前遮盖处的路径，才归成一条 `Denial`，之后与 macOS 共用 `Classify` → 标签上的授权请求 → 授权后下一轮按新配置重开。来源是 CLI 的输出而不是内核日志：伪造只会多弹一条仍需用户点允许的请求，`NomiData` 永不可授权。
- **工作目录在遮盖处**：工作目录落在 `NomiData`（重绑回来的子目录除外）、受保护目录或未授权的类别目录里时，bwrap 会先挂工作目录、再被遮盖盖掉，`--chdir` 失败。`spawnCLI` 起进程前用 `sandbox.CwdBlocked` 判断并报 `electron.common.sandbox-cwd-blocked`（遮盖不放松）；工作目录是数据目录的上级（如主目录）不受影响。

### Windows 进程边界加固（`internal/procbox`）

`apps/desktop-go/internal/procbox` 为 Windows 子进程提供 Job Object 与 Restricted Token 原生边界，与上层工作区/路径守卫协同（**非**文件系统路径白名单沙箱）：

- **Job Object 策略**（纯函数 `BuildWindowsPolicy` 校验）：强制开启 `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE` 与 `JOB_OBJECT_LIMIT_DIE_ON_UNHANDLED_EXCEPTION`（绝不设置 `BREAKAWAY_OK` / `SILENT_BREAKAWAY_OK`），按档位施加活跃进程数与作业内存上限，支持 `TerminateJobObject` 瞬间原子强杀整棵进程树（防孤儿孙进程残留）。
  - `ProfileStrict`（代码执行 `CodeSandbox`、文档解析 `parse` worker）：全 8 项 UI 隔离（含句柄与剪贴板读写拦截 `UILimitHandles | UILimitReadClipboard | UILimitWriteClipboard | ...`），默认活跃进程上限 `16`（`parse` 收紧为 `4`）、内存上限（Python `512 MiB`、Node V8 `1024 MiB`、`parse` `memMb + 128 MiB`）。
  - `ProfileCLI`（`nodeproc`、`igtools/deskshell`）：保留剪贴板与句柄交互，开启 5 项系统级 UI 隔离（`SystemParameters | DisplaySettings | GlobalAtoms | Desktop | ExitWindows`），默认活跃进程上限 `256`。
- **Restricted Token 与零竞态挂起入组**：通过 `advapi32!CreateRestrictedToken`（`DISABLE_MAX_PRIVILEGE | LUA_TOKEN`，绝不加 `SANDBOX_INERT`）派生降权主令牌，剥离高危特权并将管理员 SID 转为 `deny-only`；子进程以 `CREATE_SUSPENDED` 创建并在主线程恢复前完成 `AssignProcessToJobObject`（入组失败立即 fail-closed 强杀），父进程启动后立即关闭持有的令牌句柄。极少数宿主拒绝 `CreateProcessAsUser`（`ERROR_PRIVILEGE_NOT_HELD` / `ERROR_ACCESS_DENIED`）时记录日志并清空 `Token` 优雅降级为纯 Job Object 隔离。
- **安全红线**：Job Object + Restricted Token 不提供任意路径级 FS / 网络隔离，因此 `internal/core/coding/cli/sandbox.Supported()` 在 Windows 恒返回 `false`（L3 后台任务继续逐条确认），`internal/core/sandbox.PythonPlatformSandboxAvailable("win32").Available` 恒保持 `false`。

## 代码执行沙箱

`apps/desktop-go/internal/core/workspace/codesandbox`：

| 语言 / 平台      | 隔离                                                                                                                         | 回落                             |
| ---------------- | ---------------------------------------------------------------------------------------------------------------------------- | -------------------------------- |
| JavaScript       | 本机 `node --permission`，只能读写临时目录，禁止由字符串生成代码，限内存；Windows 另加 `procbox` (`ProfileStrict`, 1024 MiB) | —                                |
| Python · macOS   | `sandbox-exec` + 内置 Seatbelt 配置（只写临时目录，默认禁网）                                                                | 找不到二进制 → 裸 `python -I`    |
| Python · Linux   | `bwrap`（只读系统目录、可写临时目录、`--unshare-net`）                                                                       | 没装 bubblewrap → 裸 `python -I` |
| Python · Windows | 无文件系统隔离（`Available == false`），由 `procbox` (`ProfileStrict`, 512 MiB) 限制特权/UI/进程树/内存                      | —                                |

结果里的 `sandbox` 字段说明实际用了哪种隔离，界面据此提示；没有隔离时确认更严格。

## 委派的工作目录

Nomi 用 `delegate_to_cli`（或持续任务的 agent 执行）把任务交给 agent 时（`internal/core/coding/cli/delegate/`）：

1. 默认直接在工作目录里改（`in-place`），不开 worktree。同一个 git 仓库里并行的任务按文件登记谁在改
   （`claims.go`，来自 agent 改文件类工具事件的入参）；两个任务改到同一个文件时按优先级裁决
   （urgent > high > medium > low，同级先来的优先），让路的一方收到插话，别再动这个文件；收尾时这个文件算赢的一方的，
   同期别的任务改的文件也不算进自己的改动。跑命令改的文件认不出来，按 git 列出且没人登记的仍算自己的。
2. 只有明确指定了别的分支做基线（`base_branch`），且那个分支不在当前分支的历史里时，才在 `<cwd>/.nomi-delegate/<id>`
   从它建 detached 的 worktree（`.nomi-delegate/` 写进仓库的 `info/exclude`）。
3. worktree 做完落地（`LandWorktree`）：改动少（≤ 10 个文件且 ≤ 400 行）拷回当前工作区，目标文件已有改动或在授权外的不覆盖；
   改动多、以及拷不回去的文件提交到新分支 `nomi/<基线>-<id>`（不跑钩子、不签名），由用户决定是否合并。agent 自己提交了、
   没有任何分支 / 标签指着的提交（`git status` 干净不等于没有成果）也先建这样一个分支留住。落地后拆掉 worktree；
   留不住（检查或建分支失败）时保留 worktree 并报错。
   同步委派做完就落地；持续任务在验收卡片上「落地改动」，或验收通过时自动落地。
4. 取消、失败放弃、过期、删除任务时拆掉 worktree（用户接手的标签除外）；应用启动时清理没人认领的委派 worktree，
   有改动的先提交到新分支、有独有提交的先建分支再拆，做不到就留着。
5. 非 git 目录在原目录运行，并在结果里提示并行任务会互相改文件。
6. 同时运行的委派与后台任务合计有上限，由 Agent 看板的调度策略决定（省资源 5 / 均衡 10 / 全速按资源放行；看板没装好时委派默认 3 个，`MaxParallelDelegates`）。

Agents 自带的沙箱（如 Codex 的 Seatbelt）照常生效；这一层只解决并行写同一工作树。

委派出去的 agent 标签只在 Nomi 里看（对话里的子任务卡片、对话旁的子任务侧栏、任务页）：不进侧栏，委派用过的会话不出现在 agent 的历史里
（`harness/orchestrator_delegated.go`）。同一个对话里同一种委派（agents、目录、任务类型、模型、思考深度都相同）
接着用上一次空闲的会话（一小时内用过的，`reuse.go`），省 token 也更快；在 worktree 里做的不复用。
委派标签闲置超过一周、对应任务已结束的，应用启动时关掉（用户在侧栏关不到它们）。

## 网络

- 出站 URL 只允许公网 http(s)，拒绝内嵌凭据与保留地址（`internal/core/foundation/security/netguard.go`）；网关出站另有地址分类与 DNS 钉 IP
  （`internal/gateway/net`），防解析后被重绑定到内网。
- 网关、契约服务都只监听回环地址，并校验 `Host` 头。

### 手机控制面

`apps/desktop-go/internal/core/app/mobilecp`（用户说明见 [隐私与安全「手机连接」](../features/privacy-security.md#手机连接可选默认关)，设计见
[mobile-control-plane.md](../design/mobile-control-plane.md)）。它是**另一个**端口，和上面的 UI 契约 WebSocket 无关；`internal/contract/websocket.go`
的「回环 + 每窗口一次性 token」不因手机放宽。

- **绑定**：只由 `userData/settings.json` 的 `mobileCp.allowPhone` 决定（缺省或不是布尔值 = 关，`SettingsStore`）。关：听 `127.0.0.1`（本机仍可用已有设备 token；`pair` 回 `FORBIDDEN`）；开：听 `0.0.0.0`（tcp4，不额外覆盖 IPv6），改开关不用重启，`SetAllowPhone` 立即重新绑定。
  不存在「不听回环只听局域网又不认证」或「URL 当密码」的形态。两种监听都**只说 TLS**（WSS，`tls.go`）：监听上就包了 TLS 1.2 起，
  明文 HTTP / `ws://` 在握手前就被拒，TLS 起不来就不监听、**不回退到明文**，也没有公网隧道 / 中转（ngrok 等）。
- **认证**：升级前挡掉没有子协议 `mobilecp.v1`、带了 `Origin`（`403`）或 token 不对的连接；`Host` 头也要校验（必须是 IP 字面量或 `localhost`，挡 DNS 重绑定）。唯一允许认证前调用的是 `pair`，
  它只认一次性配对密钥（`pairing.go`：16 字节随机、`PairingTTL` 5 分钟、内存里只存 SHA-256、用掉即作废，重新生成让旧的失效）；
  之后每次连接都带设备 token（`devices.authenticate`）。
- **不提供网页，任何 `Origin` 都拒绝**（`service.go` 的 `serve` / `serveWS`）：手机端只有原生 App（`apps/mobile`），它不带 `Origin`；
  带了 `Origin` 的握手只可能来自浏览器里的网页，一律 `403`，哪怕 token 有效、哪怕写的是控制服务自己的地址。普通 HTTP 请求一律 `404`：
  没有页面、静态文件、`/cert.pem`，也没有只为页面服务的 CSP / ETag。以前的 PWA 与它的同源放行规则都已删除。
- **落盘**：设备元信息（id、名称、创建 / 最后出现时间）加 token 与配对密钥的 SHA-256 指纹，在 `userData/mobile-control/devices.json`（0600，没有明文）；
  token 明文只在 go-keyring 的 `hostports.GoProductName` 服务下，按设备 id 一条（`mobile-control-device:<id>`），认证时两处都比对。钥匙串写不进去就不发凭据，
  不降级成明文；撤销设备删钥匙串条目与元信息。
- **权限**：电脑仍是会话的真相源（`SessionSource`）：手机只经受限的 RPC 看 / 发 / 停下会话、审批确认，拿不到供应商 API Key、CLI 令牌或任意文件系统访问。
- **撤销范围**：设备 token 只能撤销它自己——`devices.revoke` 的 `id` 必须等于这条连接认证到的设备（`dispatch` 先比 id 再看是否存在），
  撤销别的设备（存在的或不存在的）一律 `FORBIDDEN`，一台手机不能把另一台踢下线。撤销任意设备只有电脑上的 `Service.RevokeDevice`
  （契约 `mobileCp.revokeDevice`）一个入口；`devices.list` 给手机的仍只有名字与时间，没有 token 或指纹。
- **TLS 与证书固定**（`tls.go`）：私钥长期（ECDSA P-256，`userData/mobile-control/tls/key.pem`，0600，不进日志 / 诊断）；自签证书的 SAN 覆盖 `127.0.0.1`、
  `localhost` 与当前局域网 IPv4，地址变了就用**同一把密钥**重签，所以固定值不变。配对载荷的 `tls.spkiSha256`、`hello.tls.spkiSha256`、`mobileCp.state.tlsPin` 都是
  SHA-256(SPKI) 的小写 hex。证书不经网络提供：手机 App 只按配对链接里的固定值校验（`SecurityContext(withTrustedRoots: false)` + 比 SPKI，
  Go 侧同一做法是 `PinnedTLSConfig`），不信任系统根证书，也不需要用户把证书装进手机；没有固定值的配对链接 App 不接受。
- 第一阶段仅局域网：没有中转、推送或公网隧道（ngrok 等）。

## 密钥与隐私

- API Key 等机密：系统钥匙串里存一把主密钥，磁盘上存加密后的 `enc:` 值（`internal/core/foundation/security/secretbox.go`）；钥匙串不可用时失败关闭，不落明文。
- 隐私模式：网关发给上游前把密钥、令牌等敏感串换成占位符，响应回来再换回（`internal/gateway/privacy`）。
- 诊断日志与审计记录写入前脱敏（`internal/core/services/redact.go`、`audit_log.go`）。
