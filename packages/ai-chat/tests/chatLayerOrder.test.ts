// 层级契约：输入区（含向上弹出的斜杠面板 / 下拉菜单）必须高于聊天内容。
// 回归：聊天背景功能给 `.chat-container > *` 加了 z-index:1，而 `.input-container`
// 没有 z-index（backdrop-filter 使其成为 z=0 的层叠上下文），导致输入区里 z-index:50 的
// 斜杠面板整体被消息文字压住（mac 上看起来像"面板半透明、文字叠在一起"）。
// happy-dom 不做层叠计算，这里只能对 CSS 源码做契约断言；真实绘制顺序见 PR 说明里的 headless Chromium 验证。
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';

import { repoPath } from '@nomi-ai/repo-paths';
import { describe, expect, it } from 'vitest';

const read = (rel: string) => readFileSync(resolve(__dirname, '..', rel), 'utf8');
/**
 * 把 CSS 源文的空白归一化成长度为 1 的单个空格。
 * prettier 会按行宽折行（长选择器、长 box-shadow 都会被拆行），
 * 原来直接对源文写 `[^\n]*` 的断言会因为一次提交时的自动格式化集体失效——排版变化不该让测试变红。
 */
const squash = (css: string) => css.replace(/\s+/g, ' ');
const app = read('src/App.css');
const tokens = readFileSync(repoPath('packages/ui/src/tokens.css'), 'utf8');

/** 取某个选择器（精确匹配整段选择器）的最后一个规则体 */
function ruleBody(css: string, selector: string): string {
  const esc = selector.replace(/[.*+?^${}()|[\]\\>]/g, '\\$&');
  const re = new RegExp(`(?:^|[}/])\\s*${esc}\\s*\\{([^}]*)\\}`, 'g');
  const all = [...css.matchAll(re)].map((m) => m[1] ?? '');
  expect(all.length, `找不到规则 ${selector}`).toBeGreaterThan(0);
  return all.join('\n');
}
const token = (name: string) => Number(new RegExp(`${name}:\\s*(\\d+)`).exec(tokens)?.[1]);

describe('聊天区层级：输入区高于聊天内容', () => {
  it('z-index token 存在且输入区 > 聊天内容', () => {
    expect(token('--cd-z-chat-content')).toBeGreaterThan(0);
    expect(token('--cd-z-chat-input')).toBeGreaterThan(token('--cd-z-chat-content'));
  });

  it('.chat-container > 内容用 content token，.input-container 定位 + 用 input token', () => {
    const content = ruleBody(app, '.chat-container > *');
    expect(content).toMatch(/position:\s*relative/);
    expect(content).toMatch(/z-index:\s*var\(--cd-z-chat-content/);
    const input = ruleBody(app, '.input-container');
    expect(input).toMatch(/position:\s*relative/);
    expect(input).toMatch(/z-index:\s*var\(--cd-z-chat-input/);
  });

  it('.chat-container 自成层叠上下文，不与输入区抢层级', () => {
    expect(ruleBody(app, '.chat-container')).toMatch(/isolation:\s*isolate/);
  });

  it('斜杠面板用不透明的弹层背景（surface-raised），不是 transparent / 半透明字面量', () => {
    const palette = readFileSync(
      resolve(__dirname, '../src/components/SlashPalette/index.module.css'),
      'utf8',
    );
    const menu = ruleBody(palette, '.menu');
    expect(menu).toMatch(/background:\s*var\(--cd-color-surface-raised/);
    expect(menu).not.toMatch(/background:\s*(transparent|rgba)/);
    expect(menu).toMatch(/position:\s*absolute/);
  });
});

describe('全局背景层', () => {
  it('任务页、委派卡片与素材库使用图片主题透明令牌，不新增局部模糊', () => {
    const delegate = read('src/components/Conversation/DelegateCard.module.css');
    expect(ruleBody(delegate, '.card')).toContain('--cd-panel-surface-raised');
    expect(ruleBody(delegate, '.card')).toContain('--cd-panel-border');
    const tasks = read('src/components/Tasks/index.module.css');
    expect(ruleBody(tasks, ':global(html[data-chat-bg]) .page')).toContain('--cd-panel-bg');
    expect(ruleBody(tasks, '.detail')).toContain('--cd-panel-surface-raised');
    const board = read('src/components/Tasks/Board.module.css');
    // 列是中性泳道：有任务的列用 surface，空列下沉一档用 sunken；卡片浮在列上用 raised
    expect(ruleBody(board, '.column')).toContain('background: var(--cd-panel-surface)');
    expect(ruleBody(board, '.column')).toContain('--cd-panel-border');
    expect(ruleBody(board, '.column[data-empty]')).toContain(
      'background: var(--cd-panel-surface-sunken)',
    );
    expect(ruleBody(board, '.card')).toContain('background: var(--cd-panel-surface-raised)');
    const assets = read('src/components/AssetLibrary/index.module.css');
    expect(ruleBody(assets, ':global(html[data-chat-bg]) .page')).toContain('--cd-panel-bg');
    expect(ruleBody(assets, '.frame')).toContain('--cd-panel-surface-sunken');
    expect(ruleBody(assets, '.frame')).toContain('--cd-panel-border');
    for (const css of [delegate, tasks, board, assets]) {
      expect(css).not.toContain('backdrop-filter');
      expect(css).not.toMatch(
        /background(?:-color)?:\s*var\(--cd-color-(?:surface(?:-raised|-sunken)?|bg(?:-subtle)?)\)/,
      );
    }
  });

  it('图片主题顶部与侧栏同色深，顶部底边、右栏和拖动分隔使用同一透明边框令牌', () => {
    const defaults = ruleBody(tokens, ':root');
    expect(defaults).toContain('--cd-panel-border: var(--cd-color-border)');
    expect(defaults).toContain('--cd-chat-header-bg: transparent');
    const image = ruleBody(tokens, 'html[data-chat-bg]');
    expect(image).toContain('--cd-chat-header-bg: var(--cd-panel-bg-subtle)');
    // 边框固定 45%：不写死百分比以外的绑定，只断言「半透明边框、不甩色」
    expect(image).toMatch(
      /--cd-panel-border:\s*color-mix\(in srgb, var\(--cd-color-border\) \d+%, transparent\)/,
    );
    const header = read('src/components/ChatHeader/index.module.css');
    expect(ruleBody(header, '.header')).toContain('--cd-chat-header-bg');
    // 内容区取消外边框；各栏共用内容背景，拖动分隔线单独绘制。
    expect(ruleBody(app, '.workspace-card')).toContain('border: none');
    expect(ruleBody(app, '.workspace-card')).toContain('--cd-workspace-bg');
    expect(ruleBody(app, '.files-rail')).toContain('border-left: none');
    expect(ruleBody(app, 'html[data-chat-bg] .files-rail')).toContain('border-left: none');
    expect(ruleBody(app, 'html[data-chat-bg] .center-changes-splitter')).toContain(
      '--cd-panel-border',
    );
    const splitter = ruleBody(app, 'html[data-chat-bg] .files-rail-splitter::after');
    expect(splitter).toContain('inset: 0 2px');
    expect(splitter).toContain('--cd-panel-border');
    expect(splitter).toContain('opacity: 1');
    const workspace = read('src/components/SessionWorkspace/SessionWorkspace.module.css');
    expect(ruleBody(workspace, '.panelHead')).toContain('--cd-panel-border');
    expect(ruleBody(workspace, '.railTreePane')).toContain('--cd-panel-border');
  });

  it('body 隔离层叠，背景固定在窗口最底层且不拦截点击', () => {
    expect(ruleBody(app, 'body')).toMatch(/isolation:\s*isolate/);
    const layer = ruleBody(app, '.chat-bg-layer');
    expect(layer).toMatch(/position:\s*fixed/);
    expect(layer).toMatch(/inset:\s*0/);
    expect(layer).toMatch(/z-index:\s*-1/);
    expect(layer).toMatch(/pointer-events:\s*none/);
    expect(layer).toMatch(/overflow:\s*hidden/);
    expect(layer).not.toMatch(/(?:backdrop-)?filter:/);
    expect(layer).not.toMatch(/opacity:/);
  });

  it('底图尺寸固定，只有全局蒙版调节背景采样模糊与不透明度', () => {
    const image = ruleBody(app, '.chat-bg-image');
    expect(image).toMatch(/inset:\s*0/);
    expect(image).toMatch(/background-size:\s*cover/);
    expect(image).toMatch(/background-position:\s*center/);
    expect(image).not.toMatch(/filter:|opacity:|transform:|--cd-chat-bg-blur/);
    const mask = ruleBody(app, '.chat-bg-mask');
    expect(mask).toMatch(/inset:\s*0/);
    expect(mask).toMatch(/z-index:\s*1/);
    expect(mask).toContain('background: rgb(0 0 0 / var(--cd-chat-bg-opacity, 0.5))');
    expect(mask).toContain('backdrop-filter: blur(var(--cd-chat-bg-blur, 0px))');
    expect(mask).toContain('-webkit-backdrop-filter: blur(var(--cd-chat-bg-blur, 0px))');
    expect(mask).not.toMatch(/(?:^|[;\n])\s*(?:filter|opacity|transform):/);
  });

  it('图片主题预览复用底图和蒙版，不模糊卡片内容或遮挡选中标记', () => {
    const choices = read('src/components/ThemeChoice/index.module.css');
    expect(ruleBody(choices, '.imageLayers')).toMatch(/inset:\s*0/);
    expect(ruleBody(choices, '.imageLayers')).toMatch(/overflow:\s*hidden/);
    expect(ruleBody(choices, '.imageLayers')).not.toMatch(/filter:|opacity:/);
    expect(ruleBody(choices, '.sidebar,\n.pane,\n.splitLight,\n.splitDark')).toMatch(
      /z-index:\s*2/,
    );
    expect(ruleBody(choices, '.choice > *')).toMatch(/z-index:\s*2/);
  });

  it('整列容器不加毛玻璃，只有正文里的内嵌实体加', () => {
    // 对话列 / 并排面板：面积大，加模糊会整体发虚又耗性能——绝对不能加
    expect(app).not.toMatch(
      /data-chat-bg\]\s*\.(chat-column|session-pane-column)[\s\S]{0,200}backdrop-filter/,
    );
    expect(tokens).not.toContain('--cd-chat-surface-blur');

    // 正文里的内嵌实体都要有：45% 底 + 毛玻璃（+ 1px 描边 + 浮层同款投影）
    const custom = ruleBody(tokens, 'html[data-chat-bg]');
    const conv = read('src/components/Conversation/index.module.css');
    // 内嵌实体共用一条基规则（:is 分组）：本体只留定位，四件套全部挂在 ::after 上。
    // 【为什么要全挂 ::after】本体 border 在 ::after 外面，那 1px 里没有玻璃底色，
    // 描边会浮在玻璃外、边缘露细缝（参考物「文件变更浮窗」是同一个盒子）。
    const embedStart = conv.indexOf(':is(\n    .userBubble');
    expect(embedStart).toBeGreaterThan(-1);
    const embedRule = conv.slice(embedStart, conv.indexOf('}', embedStart));
    for (const sel of [
      '.minimalHeader',
      ".minimalSteps[data-open='true']",
      '.editBox',
      '.permSource',
      '.noticeBar',
    ]) {
      expect(embedRule).toContain(sel);
    }
    expect(embedRule).toContain('background: transparent');
    expect(embedRule).toContain('border-color: transparent');
    expect(embedRule).toContain('box-shadow: none');
    expect(embedRule).toContain('backdrop-filter: none');
    // 玻璃走 ::after 层（与顶栏 / 会话列表 / 变更卡统一）：
    // 直接写在元素自身上的 backdrop-filter 在 .chat-container（滚动容器）里不重新采样，看不见模糊。
    // 注：选择器会被 prettier 按行宽折行，所以不能假定 `:is(.userBubble` 在同一行，
    // 这里按「:is( … 下一个 {」截取整段选择器。
    // 找出「包含 .editBox 的那条 :is(...)::after 玻璃规则」，不依赖折行与位置
    const glassSel = [...conv.matchAll(/:is\(([\s\S]*?)\)::after \{/g)]
      .map((m) => m[1] ?? '')
      .find((sel) => sel.includes('.editBox'));
    expect(glassSel).toBeDefined();
    expect(glassSel).toContain(".minimalSteps[data-open='true']");
    expect(glassSel).toContain('.userBubble');
    expect(conv).toMatch(/backdrop-filter: var\(--cd-embed-blur/);
    // 底色各自覆盖，气泡用 --cd-chat-user-bg
    expect(conv).toMatch(/data-chat-bg\]\) \.userBubble::after \{[^}]*--cd-chat-user-bg/);
    // 与模型列表浮层同一套：描边（inset 1px）+ 投影都要在 ::after 上，缺投影会「平」。
    // 注：prettier 会把长 box-shadow 拆成多行，正则必须允许换行。
    expect(conv).toMatch(
      /backdrop-filter: var\(--cd-embed-blur[\s\S]{0,300}box-shadow:\s*inset 0 0 0 1px var\(--cd-panel-border\),\s*var\(--cd-embed-shadow/,
    );
    // 内嵌块与浮层同档 3px（保留独立令牌便于将来单独调）
    expect(custom).toMatch(/--cd-embed-blur:\s*blur\(\d+px\)/);
    expect(custom).toMatch(/--cd-overlay-blur:\s*blur\(\d+px\)/);
    // 阴影必须比 --cd-shadow-popover 重：那一档在浅色主题下只有 4~8%，压在底图上看不见阴影边
    expect(custom).toMatch(/--cd-embed-shadow:/);
    expect(custom).not.toMatch(/--cd-embed-shadow:\s*var\(--cd-shadow-popover\)/);
    expect(custom).toMatch(/--cd-embed-shadow:[^;]*color-mix\(in srgb, #000/);
    // 折叠态的折叠条玻璃也在上面那条 :is(...)::after 里（与气泡同一份规则）
    expect(squash(conv)).toMatch(
      /data-chat-bg\]\) :is\(\s*\.minimalHeader, \.minimalHeader:has\(.*?\)\)::after \{[^}]*background: var\(--cd-panel-surface-sunken\)/,
    );
    // 展开后**整体**（header + body）也要是一张卡片；底色与玻璃都在 ::after 层，本体只留定位。
    expect(squash(conv)).toMatch(
      /data-chat-bg\]\) \.minimalSteps\[data-open='true'\] \{[^}]*position: relative/,
    );
    expect(squash(conv)).toMatch(
      /data-chat-bg\]\) :is\(\s*\.minimalSteps\[data-open='true'\][^)]*\)::after \{[^}]*background: var\(--cd-panel-surface-sunken\)/,
    );
    // 展开时折叠头不能自铺一层底（会与父级叠成 ~70% 实色）
    expect(squash(conv)).toMatch(
      /data-chat-bg\]\) \.minimalSteps\[data-open='true'\] \.minimalHeader \{[^}]*background: transparent/,
    );

    // 【回归·毛玻璃真凶】`.scroll` 的 mask 会建立 backdrop root，导致 backdrop-filter
    // 采样不到 portal 到 body 的背景图层（CSS 全对、画面零模糊）。图片主题必须把它关掉。
    expect(squash(conv)).toMatch(/data-chat-bg\]\) \.scroll \{[^}]*mask-image: none/);

    const tool = read('src/components/Conversation/Tool.module.css');
    // 非滚动工具卡（.diff / .planCard）走 ::after 玻璃；.pre（overflow:auto）直接写本体防滚动脱底
    expect(squash(tool)).toMatch(
      /data-chat-bg\]\) \.diff::after \{[^}]*backdrop-filter: var\(--cd-embed-blur/,
    );
    expect(squash(tool)).toMatch(
      /data-chat-bg\]\) \.planCard::after \{[^}]*backdrop-filter: var\(--cd-embed-blur/,
    );
    expect(squash(tool)).toMatch(
      /data-chat-bg\]\) \.pre \{[^}]*backdrop-filter: var\(--cd-embed-blur/,
    );

    const input = read('src/components/MessageInput/index.module.css');
    // 输入框玻璃也走 ::after：本体自己写 backdrop-filter 时底色会把对比度吃掉一半，3px 不可见
    const inputRule = ruleBody(input, ':global(html[data-chat-bg]) .inputWrapper:not(.floating)');
    expect(inputRule).toContain('background: transparent');
    expect(inputRule).toContain('backdrop-filter: none');
    expect(
      ruleBody(input, ':global(html[data-chat-bg]) .inputWrapper:not(.floating)::after'),
    ).toContain('backdrop-filter: var(--cd-embed-blur');

    // 预览内查找条浮在文档上，同样要模糊
    const find = read('src/components/ResourcePreview/PreviewFind.module.css');
    expect(ruleBody(find, ':global(html[data-chat-bg]) .bar')).toContain(
      'backdrop-filter: var(--cd-overlay-blur',
    );
  });

  it('欢迎区、输入区与一级面板不做局部模糊，只有二级浮层走毛玻璃', () => {
    // 一级（直压底图、面积大）：不加 backdrop-filter，否则内容发虚又费性能
    expect(
      ruleBody(read('src/components/ConversationWelcome/index.module.css'), '.content'),
    ).not.toContain('backdrop-filter');
    expect(ruleBody(app, '.input-container')).not.toContain('backdrop-filter');
    expect(app).not.toMatch(/--cd-chat-bg-blur-(left|center|right)/);

    const sidebar = read('src/components/Sidebar/index.module.css');
    expect(ruleBody(sidebar, '.panel')).not.toContain('backdrop-filter');
    const workspace = read('src/components/SessionWorkspace/SessionWorkspace.module.css');
    expect(ruleBody(workspace, '.turnCard')).not.toContain('backdrop-filter');
    const input = read('src/components/MessageInput/index.module.css');
    expect(ruleBody(input, '.inputWrapper')).not.toContain('backdrop-filter');

    // 二级（盖在文字/卡片上）：必须带毛玻璃，否则 78% 也会透字
    expect(sidebar).toContain('var(--cd-overlay-blur');
    expect(workspace).toContain('var(--cd-overlay-blur');
    expect(input).toContain('var(--cd-overlay-blur');
  });

  it('设置、标题栏、引导和共享弹层使用全局面板背景，保留基础主题色板', () => {
    expect(ruleBody(app, 'html[data-chat-bg] .settings-workspace')).toMatch(
      /background:\s*transparent/,
    );
    expect(ruleBody(app, 'html[data-platform] .app-titlebar')).toContain('background: transparent');
    const settings = read('src/components/SettingsView/index.module.css');
    expect(ruleBody(settings, '.nav')).toContain('background: transparent');
    expect(ruleBody(settings, '.block')).toContain('--cd-settings-card-bg');
    const onboarding = read('src/components/Onboarding/index.module.css');
    expect(ruleBody(onboarding, '.card')).toContain('--cd-panel-surface-raised');
    const workspace = read('src/components/SessionWorkspace/SessionWorkspace.module.css');
    expect(ruleBody(workspace, '.wbFrame')).toContain('--cd-panel-surface');
    const pane = read('src/components/SessionWorkspace/WorkspacePane.module.css');
    expect(ruleBody(pane, '.wbTreePane')).toContain('--cd-chat-files-bg');
    const shared = readFileSync(repoPath('packages/ui/src/styles/base.css'), 'utf8');
    expect(ruleBody(shared, '.cd-modal')).toContain('--cd-panel-surface-raised');
    expect(ruleBody(shared, '.cd-sgroup')).toContain('--cd-settings-card-bg');
    const customTokens = ruleBody(tokens, 'html[data-chat-bg]');
    expect(customTokens).toMatch(/--cd-panel-blur:\s*none/);
    // 图片主题允许改写「底色」色板（--cd-color-surface / -raised / -sunken 收口成同一个半透明值），
    // 否则任何直接写 var(--cd-color-surface) 的组件（API 密钥卡 / 终端页 / TraceDrawer / ProjectDialog 等）
    // 在图片主题下就还是实心灰板，而且以后新加组件会不断漏。色相不变（都是 bg-subtle 系），只改 alpha。
    // 文字 / 强调 / 语义状态色、以及画布底色（--cd-color-bg）仍然禁止改写。
    expect(customTokens).not.toMatch(/--cd-color-(?:bg|text|accent|success|danger)\s*:/);
    // 不写死具体百分比：调不透明度是设计要求，断言只保证「底色色板被收口成半透明」
    // 防「偏黑」与防「发灰」两条都锁：
    //   玻璃基色必须是**纯黑/纯白**（深色用黑、浅色用白），不能是中性灰——
    //   中性灰叠在彩色底图上会去饱和，那就是用户反复反馈的「偏灰」。
    //   不透明度要**够低**（≤ α）才透得出来；靠 saturate 与 brightness 补回质感。
    // 玻璃基色只能两种来源：① 引用主题令牌（当前用 var(--cd-color-bg-subtle)，中性灰那套）；
    // ② 纯黑/纯白。#fff/#000 与主题灰都合法；**禁止写死的中间灰**（如 #313131）——
    // 那种既不跟主题走、又容易被看成一块突兀的灰卡。
    expect(customTokens).toMatch(/--cd-glass-base:\s*(?:var\(--cd-color-[a-z-]+\)|#(?:000|fff))/);
    expect(customTokens).toMatch(
      /--cd-color-surface:\s*color-mix\(in srgb, var\(--cd-glass-base\) \d+%, transparent\)/,
    );
    // 玻璃只做「模糊 + 明度」，不碰色彩：必须带 blur；
    // brightness **不强制**：黑色底需要它补亮度，白色底本身就是提亮，再叠就是双重提亮洗白。
    // saturate 同样不强制（增饱和会推艳文字背后的颜色、压低对比度）。
    expect(customTokens).toMatch(/--cd-overlay-blur:\s*blur\([23]px\)/);
  });

  it('图片主题的消息、工具详情、Tab 和输入框与侧栏使用同色深，其他主题保留原色', () => {
    const defaults = ruleBody(tokens, ':root');
    const custom = ruleBody(tokens, 'html[data-chat-bg]');
    const backgrounds = [
      ['--cd-chat-user-bg', '--cd-color-user-msg'],
      ['--cd-chat-tool-detail-bg', '--cd-color-surface-sunken'],
      ['--cd-chat-markdown-bg', '--cd-color-surface-sunken'],
      ['--cd-chat-tab-bg', '--cd-color-surface'],
      ['--cd-chat-input-bg', '--cd-panel-surface-raised'],
      ['--cd-chat-files-bg', '--cd-panel-surface-raised'],
    ];
    for (const [name, fallback] of backgrounds) {
      expect(defaults).toContain(`${name}: var(${fallback})`);
      expect(custom).toContain(`${name}: var(--cd-panel-bg-subtle)`);
    }
    const sidebar = read('src/components/Sidebar/index.module.css');
    // 52px 图标栏：完全 follow 全局——连“图片主题覆盖”都不应该有
    expect(sidebar).not.toContain(':global(html[data-chat-bg]) .rail {');
    // 会话列表：图片主题下压一层玻璃（45% 底 + 3px），但玻璃写在 ::after 伪元素上——
    // 直接给面板本体加 backdrop-filter 会把搜索遮罩等 fixed 元素变成相对面板定位。
    expect(
      ruleBody(sidebar, ':global(html[data-chat-bg]) .panel:not(.panelFloating)'),
    ).not.toContain('backdrop-filter');
    expect(
      ruleBody(sidebar, ':global(html[data-chat-bg]) .panel:not(.panelFloating)::after'),
    ).toContain('backdrop-filter: var(--cd-overlay-blur');
    // 也不该再有“玻璃面”这种中间档令牌（侧栏直接跟全局）
    expect(custom).not.toContain('--cd-glass-blur');
    const conversation = read('src/components/Conversation/index.module.css');
    expect(ruleBody(conversation, '.userBubble')).toContain('--cd-chat-user-bg');
    const tools = read('src/components/Conversation/Tool.module.css');
    expect(ruleBody(tools, '.pre')).toContain('--cd-chat-tool-detail-bg');
    expect(ruleBody(tools, '.diff')).toContain('--cd-chat-tool-detail-bg');
    const input = read('src/components/MessageInput/index.module.css');
    expect(ruleBody(input, '.inputWrapper')).toContain('--cd-chat-input-bg');
    expect(ruleBody(app, 'html[data-chat-bg] .files-rail')).toContain('--cd-workspace-bg');
    const workspace = read('src/components/SessionWorkspace/SessionWorkspace.module.css');
    expect(ruleBody(workspace, '.panel[data-rail]')).toContain('background: transparent');
    expect(
      ruleBody(workspace, ':global(html[data-chat-bg]) .panel[data-rail] .railTreePane'),
    ).toContain('background: transparent');
  });

  it('图片主题 hover 保持背景透明，颜色平滑过渡并尊重减少动态效果', () => {
    const defaults = ruleBody(tokens, ':root');
    const custom = ruleBody(tokens, 'html[data-chat-bg]');
    for (const name of ['--cd-chat-hover-bg', '--cd-chat-hover-overlay']) {
      expect(defaults).toContain(`${name}: var(--cd-color-hover)`);
    }
    expect(custom).toContain(
      '--cd-chat-hover-bg: color-mix(in srgb, var(--cd-color-bg-subtle) 70%, transparent)',
    );
    expect(custom).toContain(
      '--cd-chat-hover-overlay: color-mix(in srgb, var(--cd-color-bg-subtle) 18%, transparent)',
    );
    const tools = read('src/components/Conversation/Tool.module.css');
    for (const selector of ['.diffLayoutBtn:hover', '.earlier:hover']) {
      expect(ruleBody(tools, selector)).toContain('--cd-chat-hover-overlay');
    }
    expect(ruleBody(tools, ':global(html[data-chat-bg]) .diffFold:hover')).toContain(
      '--cd-chat-hover-overlay',
    );
    const sidebar = read('src/components/Sidebar/index.module.css');
    expect(ruleBody(sidebar, '.brandWrap:hover')).toContain('--cd-color-nav-bg');
    for (const css of [tools, sidebar]) {
      expect(css).toContain('background-color var(--cd-duration-fast) var(--cd-ease)');
      expect(css).toContain('color var(--cd-duration-fast) var(--cd-ease)');
      expect(css).toMatch(/@media \(prefers-reduced-motion: reduce\)\s*\{[^}]*transition: none/s);
    }
  });

  it('工具调用无背景无边框，hover 只过渡文字颜色，保留状态色和键盘焦点', () => {
    const tools = read('src/components/Conversation/Tool.module.css');
    const group = ruleBody(tools, '.group,\n.block');
    expect(group).toContain('border: none');
    expect(group).toContain('background: transparent');
    expect(ruleBody(tools, '.head')).toContain('background: transparent');
    const hover = ruleBody(tools, '.head:hover');
    expect(hover).toContain('color: var(--cd-color-text)');
    expect(hover).not.toMatch(/background|border|box-shadow/);
    expect(ruleBody(tools, '.head,\n.verb,\n.target,\n.duration,\n.subCount')).toContain(
      'transition: color var(--cd-duration-fast) var(--cd-ease)',
    );
    expect(
      ruleBody(
        tools,
        '.head:hover .verb,\n.head:hover .target,\n.head:hover .duration,\n.head:hover .subCount',
      ),
    ).toContain('color: var(--cd-color-text)');
    expect(ruleBody(tools, '.statusDone')).toContain('--cd-color-success');
    expect(ruleBody(tools, '.statusError')).toContain('--cd-color-danger');
    expect(ruleBody(tools, '.head:focus-visible')).toContain('outline: 2px solid');
    expect(tokens).not.toContain('--cd-chat-tool-bg');
  });

  it('Markdown 代码和表头统一半透明底色，代码块内层不重复叠加，保留文字与高亮色', () => {
    const markdown = read('src/components/Conversation/Markdown.module.css');
    for (const selector of ['.inlineCode', '.codeBlock', '.md th']) {
      expect(ruleBody(markdown, selector)).toContain('background: var(--cd-chat-markdown-bg)');
    }
    expect(ruleBody(markdown, '.codeHead')).not.toMatch(/background:/);
    expect(ruleBody(markdown, '.codePre')).toContain('background: transparent');
    expect(ruleBody(markdown, '.codePre code.hljs')).toContain('background: transparent');
    expect(ruleBody(markdown, '.md')).toContain('color: var(--cd-color-text)');
    expect(markdown).toContain('color: var(--cd-color-accent-strong)');
    expect(markdown).toContain('color: var(--cd-color-success)');
    expect(markdown).toContain('color: var(--cd-color-warning)');
    const image = read('src/components/Conversation/MarkdownImage.module.css');
    for (const selector of ['.imgBtn', '.unsafe,\n.failed']) {
      expect(ruleBody(image, selector)).toContain('background: var(--cd-chat-markdown-bg)');
    }
  });

  it('Markdown 复制按钮悬停不出现不透明灰底，颜色渐变支持减少动态效果', () => {
    const markdown = read('src/components/Conversation/Markdown.module.css');
    expect(ruleBody(markdown, '.copyBtn:hover')).toContain('--cd-chat-hover-overlay');
    expect(ruleBody(markdown, '.copyBtn')).toContain(
      'background-color var(--cd-duration-fast) var(--cd-ease)',
    );
    expect(ruleBody(markdown, '.copyBtn')).toContain(
      'color var(--cd-duration-fast) var(--cd-ease)',
    );
    expect(ruleBody(markdown, '.copyBtn:focus-visible')).toContain('outline: 2px solid');
    expect(markdown).toMatch(
      /@media \(prefers-reduced-motion: reduce\)\s*\{[^}]*transition: none/s,
    );
  });

  it('本地功能卡片和 MCP 卡片、预设接入半透明面板背景，其他主题保持原底色', () => {
    const defaults = ruleBody(tokens, ':root');
    expect(defaults).toContain('--cd-panel-surface: var(--cd-color-surface)');
    expect(defaults).toContain('--cd-panel-surface-raised: var(--cd-color-surface-raised)');
    const local = read('src/components/LocalPanel/index.module.css');
    expect(ruleBody(local, '.card')).toContain('background: var(--cd-panel-surface)');
    const extensions = read('src/components/ExtensionsPanel/index.module.css');
    for (const selector of ['.card', '.preset']) {
      expect(ruleBody(extensions, selector)).toContain(
        'background: var(--cd-panel-surface-raised)',
      );
    }
    expect(ruleBody(extensions, '.preset:hover')).toContain('--cd-chat-hover-bg');
    expect(ruleBody(extensions, '.preset')).toContain(
      'background-color var(--cd-duration-fast) var(--cd-ease)',
    );
    expect(extensions).toMatch(
      /@media \(prefers-reduced-motion: reduce\)\s*\{[^}]*transition: none/s,
    );
  });

  it('设置和文件栏控件的 hover 使用透明蒙版、平滑过渡，减少动态效果时取消动画', () => {
    const settings = read('src/components/SettingsView/index.module.css');
    for (const selector of ['.navItem:hover', '.iconOpt:hover', '.helpToggle:hover']) {
      expect(ruleBody(settings, selector)).toContain(
        selector === '.navItem:hover' ? '--cd-color-nav-bg' : '--cd-chat-hover-overlay',
      );
    }
    expect(ruleBody(settings, '.navItem,\n.iconOpt,\n.helpToggle')).toContain(
      'background-color var(--cd-duration-fast) var(--cd-ease)',
    );
    const pane = read('src/components/SessionWorkspace/WorkspacePane.module.css');
    for (const selector of ['.segBtn:hover', '.iconBtn:hover', '.chip:hover']) {
      expect(ruleBody(pane, selector)).toContain('--cd-chat-hover-overlay');
    }
    expect(ruleBody(pane, '.seg')).toContain('--cd-panel-surface-sunken');
    expect(ruleBody(pane, '.segBtn[data-active]')).toContain('--cd-panel-surface-raised');
    expect(ruleBody(pane, ':global(html[data-chat-bg]) .seg')).toContain('background: transparent');
    expect(ruleBody(pane, '.segBtn,\n.iconBtn,\n.chip')).toContain(
      'background-color var(--cd-duration-fast) var(--cd-ease)',
    );
    const workspace = read('src/components/SessionWorkspace/SessionWorkspace.module.css');
    expect(
      ruleBody(workspace, '.panel[data-rail] .panelHead .iconBtn:hover:not(:disabled)'),
    ).toContain('--cd-chat-hover-overlay');
    expect(ruleBody(workspace, '.panel[data-rail] .panelHead .iconBtn')).toContain(
      'background-color var(--cd-duration-fast) var(--cd-ease)',
    );
    for (const css of [settings, pane, workspace]) {
      expect(css).toMatch(/@media \(prefers-reduced-motion: reduce\)\s*\{[^}]*transition: none/s);
    }
  });

  it('设置页中性背景接入透明令牌，共享菜单使用深透明浮层', () => {
    for (const file of [
      'SettingsView/index.module.css',
      'SettingsView/GeneralHero.module.css',
      'SettingsView/SectionPage.module.css',
      'ModelsPage/index.module.css',
      'ModelsPage/TerminalCommandsCard.module.css',
      'ProvidersPage/index.module.css',
      'KnowledgePanel/index.module.css',
      'MemoryPanel/index.module.css',
      'SchedulePanel/index.module.css',
      'UsagePanel/index.module.css',
      'QualityPanel/index.module.css',
    ]) {
      expect(read(`src/components/${file}`)).not.toMatch(
        /background(?:-color)?:\s*var\(--cd-color-(?:surface(?:-raised|-sunken)?|bg(?:-subtle)?|hover)\)/,
      );
    }
    const custom = ruleBody(tokens, 'html[data-chat-bg]');
    expect(custom).toMatch(/--cd-settings-card-bg:\s*var\(--cd-panel-bg-subtle\)/);
    expect(custom).toMatch(/--cd-color-input-bg:\s*var\(--cd-panel-bg-subtle\)/);
    expect(custom).toMatch(/--cd-color-btn-secondary-bg:\s*var\(--cd-panel-bg-subtle\)/);
    const select = readFileSync(repoPath('packages/ui/src/styles/select.css'), 'utf8');
    expect(ruleBody(select, '.cd-dropdown__menu')).toContain('--cd-chat-popover-bg');
    expect(select).toContain('@media (prefers-reduced-motion: reduce)');
    const voice = readFileSync(repoPath('packages/voice/src/voice.css'), 'utf8');
    expect(ruleBody(voice, '.cd-voice-asset')).toContain('--cd-panel-surface-sunken');
  });

  it('上下文提示使用主题浮层颜色及同色箭头，保留用量状态色', () => {
    const defaults = ruleBody(tokens, ':root');
    const custom = ruleBody(tokens, 'html[data-chat-bg]');
    expect(defaults).toContain('--cd-chat-popover-bg: var(--cd-color-surface-raised)');
    // 图片主题下浮层颜色指回二级出口；二级底色与一级同档，靠深毛玻璃挡字
    expect(custom).toContain('--cd-chat-popover-bg: var(--cd-overlay-surface)');
    expect(custom).toMatch(/--cd-overlay-surface:\s*var\(--cd-color-surface\)/);
    // 二级浮层用淡毛玻璃（2-3px）
    expect(custom).toMatch(/--cd-overlay-blur:\s*blur\([23]px\)/);
    // 允许轻微提亮（brightness > 1，避免深色底图在玻璃后面成黑洞），
    // 但**绝不允许压暗**（brightness < 1）：那会把整块变成接近深色的实心块。
    expect(custom).not.toMatch(/--cd-overlay-blur:[^;]*brightness\(0\./);
    // saturate：**不要求、也不推荐**。纯黑不引入色相（不灰），而增饱和会把文字背后的颜色也推艳，
    // 压低文字对比度（读起来发糊）。这里只限制「万一有人加了」时的上限。
    const glassAlpha =
      /--cd-color-surface:\s*color-mix\(in srgb, var\(--cd-glass-base\) (\d+)%/.exec(custom)?.[1];
    expect(glassAlpha, '玻璃底色不透明度未找到').toBeTruthy();
    const sat = /--cd-overlay-blur:[^;]*saturate\((\d+)%\)/.exec(custom)?.[1];
    // 不写 saturate = 完全不干预（按 100% 算）；写了也不能把净饱和推高
    const satFactor = sat ? Number(sat) / 100 : 1;
    const netSat = satFactor * (1 - Number(glassAlpha) / 100);
    expect(
      netSat,
      `净饱和度 ${netSat.toFixed(2)} 偏高（增饱和会推艳文字背后的颜色，压低对比度）`,
    ).toBeLessThanOrEqual(0.75);
    expect(custom).toContain('--cd-component-surface: var(--cd-color-surface)');
    const workspace = read('src/components/SessionWorkspace/SessionWorkspace.module.css');
    const tip = ruleBody(workspace, '.contextRingTip');
    expect(tip).toContain('background: var(--cd-chat-popover-bg)');
    expect(tip).toContain('color: var(--cd-color-text)');
    expect(tip).toContain('box-shadow: var(--cd-shadow-popover)');
    expect(tip).not.toMatch(/#2a241c|#fff/);
    expect(ruleBody(workspace, '.contextRingTip::after')).toContain(
      'border-top-color: var(--cd-chat-popover-bg)',
    );
    expect(ruleBody(workspace, '.contextRingOfferBtn')).toContain('--cd-color-text-on-accent');
    expect(ruleBody(workspace, '.contextRingProg')).toContain('stroke: var(--cd-color-warning)');
    expect(ruleBody(workspace, ".contextRingProg[data-level='high']")).toContain(
      'stroke: var(--cd-color-danger)',
    );
  });

  it('中央弹窗与其它组件共用同一个透明底色（图片主题统一出口）', () => {
    const defaults = ruleBody(tokens, ':root');
    const custom = ruleBody(tokens, 'html[data-chat-bg]');
    expect(defaults).toContain('--cd-modal-bg: var(--cd-panel-surface-raised)');
    // 图片主题下对话框不再用单独的 94% 实度：与卡片 / 菜单 / 浮层一样指回统一出口
    // 二级（浮层）档：对话框走 --cd-overlay-surface，与菜单 / 弹出层 / hover 卡同一个值
    expect(custom).toContain('--cd-modal-bg: var(--cd-overlay-surface)');
    expect(custom).toMatch(/--cd-overlay-surface:\s*var\(--cd-color-surface\)/);
    const shared = readFileSync(repoPath('packages/ui/src/styles/base.css'), 'utf8');
    const modal = ruleBody(shared, '.cd-modal:not(.cd-modal--inline)');
    expect(modal).toContain('background: var(--cd-modal-bg)');
    // 对话框同样必须有毛玻璃：45% + 深模糊才不透字
    expect(modal).toContain('backdrop-filter: var(--cd-overlay-blur, none)');
    // 抽屉（端详情 / 用量）也算浮层，但它用**独立的一档 10px**（--cd-drawer-blur）：
    // 整屏高的竖条面积大，3px 在这么大的面上看不出来，看不出玻璃质感。
    // 选择器必须是 `.cd-modal.cd-modal--drawer`（0,2,0）：上面那条
    // `.cd-modal:not(.cd-modal--inline)` 的 :not() 也计一个类，单写类名会被它压住。
    const drawer = ruleBody(shared, '.cd-modal.cd-modal--drawer');
    expect(drawer).toContain('background: var(--cd-modal-bg)');
    expect(drawer).toContain('backdrop-filter: var(--cd-drawer-blur, none)');
    expect(drawer).not.toContain('--cd-overlay-blur');
    // 抽屉在图片主题下不盖遮罩：视觉上只剩右侧那块玻璃详情（规则在 select.css）
    const selectCss = readFileSync(repoPath('packages/ui/src/styles/select.css'), 'utf8');
    expect(ruleBody(selectCss, 'html[data-chat-bg] .cd-modal-overlay--drawer')).toContain(
      'background: transparent',
    );
    expect(ruleBody(selectCss, '.cd-modal--drawer')).toContain('position: relative');
    expect(ruleBody(shared, '.cd-modal-overlay')).toContain('--cd-color-overlay');
    expect(ruleBody(shared, '.cd-modal')).toContain('--cd-panel-surface-raised');
    const workspace = read('src/components/SessionWorkspace/SessionWorkspace.module.css');
    expect(ruleBody(workspace, ':global(html[data-chat-bg]) .wbFrame')).toContain('--cd-modal-bg');
    const onboarding = read('src/components/Onboarding/index.module.css');
    expect(ruleBody(onboarding, ':global(html[data-chat-bg]) .card')).toContain('--cd-modal-bg');
    const plugin = read('src/components/PluginPanel/index.module.css');
    expect(ruleBody(plugin, '.row')).toContain('--cd-panel-surface');
    expect(ruleBody(plugin, '.row')).toContain('--cd-panel-border');
  });
});

describe('侧栏悬浮蒙版：时间被遮住', () => {
  it('hover/focus 时 threadTime 隐藏，rowActions 在 meta 之上并带实心蒙版；行尾不再写「进行中」', () => {
    const sidebar = read('src/components/Sidebar/index.module.css');
    expect(sidebar).toMatch(
      /\.row:hover \.threadTime,[\s\S]*?\.row\[data-confirming\] \.threadTime \{[\s\S]*?opacity:\s*0;[\s\S]*?visibility:\s*hidden;/,
    );
    // 进行中 / 排队只看行首状态点，状态文字只给读屏（.srOnly），没有 .threadLive 样式了
    expect(sidebar).not.toContain('.threadLive');
    expect(ruleBody(sidebar, '.rowActions')).toMatch(/z-index:\s*1/);
    expect(ruleBody(sidebar, '.rowActions')).toMatch(/min-width:\s*0/);
    expect(ruleBody(sidebar, '.rowActions')).toContain('var(--cd-color-nav-bg) 100%');
    // 侧栏选中色比通用选中色浅一档（.sidebar 上的 --sb-selected-bg），蒙版跟着用它
    expect(ruleBody(sidebar, '.sidebar')).toMatch(/--sb-selected-bg:[^;]*var\(--cd-color-nav-bg\)/);
    expect(ruleBody(sidebar, '.row[data-active] .rowActions')).toContain(
      'var(--sb-selected-bg) 100%',
    );
    expect(ruleBody(sidebar, '.row .thread')).toMatch(/z-index:\s*0/);
  });
});

describe('确认框与弹出菜单层级', () => {
  it('确认框令牌（--cd-z-modal-top）严格高于弹出菜单/提示令牌（--cd-z-tooltip）且低于 toast', () => {
    expect(token('--cd-z-modal')).toBeLessThan(token('--cd-z-tooltip'));
    expect(token('--cd-z-tooltip')).toBeLessThan(token('--cd-z-modal-top'));
    expect(token('--cd-z-modal-top')).toBeLessThan(token('--cd-z-toast'));

    const shared = readFileSync(repoPath('packages/ui/src/styles/base.css'), 'utf8');
    expect(ruleBody(shared, '.cd-modal-overlay--top')).toContain('z-index: var(--cd-z-modal-top)');
  });

  it('各浮层菜单使用 --cd-z-tooltip，避免压住顶层确认弹窗', () => {
    const menus = [
      'src/components/ModelControls/index.module.css',
      'src/components/PermissionModeChip/index.module.css',
      'src/components/BranchPicker/index.module.css',
      'src/components/ProjectPicker/index.module.css',
      'src/components/WorkspacePicker/index.module.css',
      'src/components/PreviewChat/index.module.css',
    ];
    for (const file of menus) {
      const menu = ruleBody(read(file), '.menu');
      expect(menu, `${file} .menu 应使用 --cd-z-tooltip`).toContain('z-index: var(--cd-z-tooltip)');
      expect(menu, `${file} .menu 不应使用 --cd-z-modal-top`).not.toMatch(
        /z-index:\s*var\(--cd-z-modal-top\)/,
      );
    }
  });
});

describe('workspace-card 与侧栏圆角及非全屏左右留白', () => {
  it('默认非全屏时左右均留出 --cd-space-2 间距且右上角圆角，侧栏展开无缝拼接、全屏与图片主题各自贴边', () => {
    const appCss = read('src/App.css');
    const card = ruleBody(appCss, '.workspace-card');
    expect(card).toContain(
      'margin: var(--cd-space-2) var(--cd-space-2) var(--cd-space-0-5) var(--cd-space-2)',
    );
    expect(card).toContain(
      'border-radius: var(--cd-radius-xl) var(--cd-radius-xl) var(--cd-radius-xl) 0',
    );
    expect(ruleBody(appCss, "[data-panel='open'] + .workspace-card")).toContain('margin-left: 0');
    const fullCard = ruleBody(appCss, 'html[data-window-fullscreen] .workspace-card');
    expect(fullCard).toContain('margin-left: 0');
    expect(fullCard).toContain('margin-right: 0');
    const chatBgCard = ruleBody(appCss, 'html[data-chat-bg][data-platform] .workspace-card');
    expect(chatBgCard).toContain('margin: 0');
    expect(chatBgCard).toContain('border-radius: 0');

    const sidebarCss = read('src/components/Sidebar/index.module.css');
    expect(ruleBody(sidebarCss, '.panel:not(.panelFloating)')).toContain(
      'margin: var(--cd-space-2) 0 var(--cd-space-0-5) var(--cd-space-2)',
    );
    expect(
      ruleBody(sidebarCss, ':global(html[data-window-fullscreen]) .panel:not(.panelFloating)'),
    ).toContain('margin-left: 0');
    expect(
      ruleBody(sidebarCss, ':global(html[data-chat-bg]) .panel:not(.panelFloating)'),
    ).toContain('margin-left: 0');
  });
});
