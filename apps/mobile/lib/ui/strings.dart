import 'package:material_ui/material_ui.dart';

import '../core/errors.dart';

/// All UI text, Chinese and English. Hand-written instead of gen-l10n: the app has one screen
/// family and two languages, and plain getters keep wording reviewable in one file.
class S {
  const S._(this.zh);
  final bool zh;

  static const supported = [Locale('zh'), Locale('en')];
  static const _zh = S._(true);
  static const _en = S._(false);

  static S forLocale(Locale l) => l.languageCode == 'zh' ? _zh : _en;
  static S of(BuildContext context) => forLocale(Localizations.localeOf(context));

  String _t(String zh, String en) => this.zh ? zh : en;

  // ---- connection status line ----
  String get connecting => _t('正在连接…', 'Connecting…');
  String get directLan => _t('直连 · 局域网', 'Direct · local network');
  String get directTunnel => _t('直连 · 自建通道', 'Direct · your tunnel');
  String get directLoopback => _t('直连 · 本机', 'Direct · this computer');
  String get viaRelay => _t('经中继 · 端到端加密', 'Via relay · end-to-end encrypted');
  String get routeLan => _t('局域网', 'Local network');
  String get routeTunnel => _t('自建通道', 'Your tunnel');
  String get routeLoopback => _t('本机', 'This computer');
  String get routeRelay => _t('中继', 'Relay');
  String get offline => _t('离线 · 电脑要开着', 'Offline · computer must be on');
  String retryIn(int s) => _t('$s 秒后重试', 'retry in ${s}s');
  String get retryNow => _t('重试', 'Retry');
  String get fromCache => _t('显示的是上次的缓存', 'Showing the last cached copy');

  // ---- session list ----
  String get sessions => _t('会话', 'Sessions');
  String get settings => _t('设置', 'Settings');
  String get noSessions => _t('还没有会话', 'No sessions yet');
  String get noSessionsBody => _t('在电脑上开始一个会话，这里会同步出现。', 'Start a session on your computer and it shows up here.');
  String get cannotReach => _t('连不上电脑', 'Can\'t reach your computer');
  String get cannotReachBody => _t(
    '电脑要开着并联网，手机和它在同一网络，或走你自己的通道 / 中继。',
    'Keep the computer on and online, on the same network as this phone, or reachable through your tunnel or relay.',
  );
  String get sectionWaiting => _t('待处理', 'Waiting on you');
  String get sectionRecent => _t('最近', 'Recent');
  String get yesterday => _t('昨天', 'Yesterday');
  List<String> get weekdays =>
      zh ? const ['周一', '周二', '周三', '周四', '周五', '周六', '周日'] : const ['Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat', 'Sun'];
  String get needsYou => _t('等你批准', 'Needs you');
  String get running => _t('运行中', 'Running');
  String get idle => _t('空闲', 'Idle');
  String get failed => _t('出错', 'Error');
  String get untitled => _t('未命名会话', 'Untitled session');
  String get justNow => _t('刚刚', 'now');
  String minutesAgo(int n) => _t('$n 分钟前', '${n}m');
  String hoursAgo(int n) => _t('$n 小时前', '${n}h');
  String daysAgo(int n) => _t('$n 天前', '${n}d');

  // ---- session ----
  String get backToLatest => _t('回到最新', 'Back to latest');
  String get earlierOnComputer => _t('更早的消息在电脑上', 'Earlier messages are on the computer');
  String images(int n) => _t('[$n 张图片，请在电脑上查看]', '[$n image(s), view on the computer]');
  String get emptySession => _t('还没有消息', 'No messages yet');
  String get noCache => _t('这个会话还没有缓存', 'Nothing cached yet');
  String get noCacheBody => _t('连上电脑后会同步这个会话。', 'This session syncs once the computer is reachable.');
  String get emptySessionBody =>
      _t('发一条消息，电脑上的这个会话会接着做。', 'Send a message and the session on your computer picks it up.');
  String get code => _t('代码', 'Code');
  String get copy => _t('复制', 'Copy');
  String get copied => _t('已复制', 'Copied');
  String get codeWrap => _t('切换自动换行', 'Toggle word wrap');
  String codeLines(int n) => _t('$n 行', '$n lines');
  String codeExpand(int n) => _t('展开全部（$n 行）', 'Show all ($n lines)');
  String get codeCollapse => _t('收起代码', 'Collapse');
  String get thinkingLabel => _t('思考过程', 'Thinking');
  String get alertNote => _t('提示', 'Note');
  String get alertTip => _t('建议', 'Tip');
  String get alertImportant => _t('重要', 'Important');
  String get alertWarning => _t('注意', 'Warning');
  String get alertCaution => _t('警告', 'Caution');
  String get mdImageFailed => _t('图片加载失败', 'Image failed to load');
  String get mdImageUnsupported => _t('不支持的图片链接', 'Unsupported image link');
  String get mdImageOnComputer => _t('图片在电脑上，手机无法显示', 'Image is on the computer');
  String mdImageLocal(String path) => _t('本地图片不可用：$path', 'Local image unavailable: $path');
  String get approvalEyebrow => _t('需要你批准', 'NEEDS YOUR APPROVAL');
  String get planTitle => _t('执行计划', 'Plan');
  String get composerHint => _t('继续这段会话···', 'Continue this session…');
  String get composerOffline => _t('离线时只能看缓存', 'Offline: read-only cache');
  String get send => _t('发送', 'Send');
  String get stop => _t('停止', 'Stop');
  String get sending => _t('发送中', 'Sending');
  String get sendFailed => _t('没发出去，请重试', 'Not sent, try again');
  String get stopFailed => _t('停止失败', 'Could not stop');
  String get approve => _t('批准', 'Approve');
  String get reject => _t('拒绝', 'Reject');
  String get planOnComputer => _t('计划请在电脑上批准；这里只能拒绝', 'Approve plans on the computer; you can only reject here');
  String moreApprovals(int n) => _t('还有 $n 张', '$n more');
  String get answerFailed => _t('没处理成功，请重试', 'That did not go through, try again');
  String toolWants(String tool) => _t('要运行 $tool', 'Wants to run $tool');
  String get answerNeedsOnline => _t('连上电脑后才能处理', 'Connect to the computer to answer');
  String get approvalNeeded => _t('需要你的批准', 'Needs your approval');

  // ---- pairing ----
  String get pairTitle => _t('连接你的电脑', 'Connect your computer');
  String get pairBody => _t(
    '在电脑上打开 设置 → 实验性功能，打开「允许手机连接」即可显示绑定二维码。配对要在同一局域网或你自己的通道上完成。',
    'On the computer, open Settings → Experimental features and turn on "Allow phone connections" to show the QR code. '
        'Pair on the same local network or your own tunnel.',
  );
  String get scan => _t('扫码配对', 'Scan to pair');
  String get scanInstead => _t('改用扫码', 'Scan instead');
  String get pasteFromClipboard => _t('从剪贴板粘贴', 'Paste from clipboard');
  String get pairTagline => _t(
    '在手机上看会话、批准操作、随时叫停。\n一切仍在你的电脑上运行。',
    'Follow sessions, approve actions and stop runs from your phone. Everything still runs on your computer.',
  );
  String get pairStep1 =>
      _t('在电脑上打开 设置 → 实验性功能', 'On your computer, open Settings → Experimental features');
  String get pairStep2 =>
      _t('打开「允许手机连接」显示二维码', 'Turn on "Allow phone connections" to show the QR code');
  String get pairStep3 => _t('用这台手机扫描屏幕上的二维码', 'Scan the QR code on screen with this phone');
  String get pairFootnote =>
      _t('只在局域网或你自己的通道上配对 · 凭据只存在系统钥匙串', 'Pair on your network or tunnel · credentials stay in the system keychain');
  String get paste => _t('粘贴配对链接', 'Paste a pairing link');
  String get pasteHint => _t('nomi-phone://pair#…', 'nomi-phone://pair#…');
  String get pair => _t('配对', 'Pair');
  String get pairing => _t('正在配对…', 'Pairing…');
  String get scanHint => _t('对准电脑上的配对二维码', 'Point at the pairing QR code on the computer');
  String get cameraUnavailable => _t('打不开相机，可以改用粘贴链接', 'Camera unavailable; paste the link instead');
  String get badLink => _t('这不是配对链接', 'That is not a pairing link');
  String get enterCode => _t('输入短码', 'Enter a short code');
  String get codeHint => _t('例如 7K3M-9Q2P', 'e.g. 7K3M-9Q2P');
  String get codeSubmit => _t('发送到电脑', 'Send to the computer');
  String get codeWaiting => _t('已发给电脑。请到电脑上确认这台设备。', 'Sent to the computer. Confirm this device there.');
  String codeWaitingFor(String name) => _t('已发给「$name」。请到电脑上确认这台设备。', 'Sent to “$name”. Confirm this device on the computer.');
  String get codeNotFound => _t(
    '没有找到电脑。请确认手机和电脑在同一局域网，并且电脑打开了「允许手机连接」和「在局域网里被发现」。也可以改用配对链接。',
    'No computer was found. Make sure the phone and computer are on the same local network, and that the computer has “Allow phone connections” and “Let paired phones find this computer on the LAN” turned on. You can also use a pairing link.',
  );
  String get codePick => _t('找到多台电脑，请选择要配对的那一台。', 'Several computers were found. Choose the one you want to pair with.');
  String get badCode => _t('请输入电脑上显示的 8 位短码', 'Enter the 8-character short code shown on the computer');
  String get codeRejected => _t('电脑拒绝了这次配对', 'The computer declined this pairing');
  String get codeExpired => _t('短码已过期或已作废，请在电脑上重新生成', 'The short code expired or was voided; generate a new one on the computer');
  String get codeUnavailable => _t(
    '电脑当前未开放短码配对，请在电脑上确认设置或改用扫码',
    'Short-code pairing is currently unavailable on the computer; check settings or scan the QR code',
  );
  String get revokedNotice => _t('这台手机已被撤销，需要重新配对', 'This phone was revoked; pair again');
  String get replaceTitle => _t('添加这台电脑？', 'Add this computer?');
  String get replaceBody => _t('配对后会切换到这台电脑。已配对的其他电脑仍会保留。', 'After pairing, this phone switches to that computer. Other pairings on this phone are kept.');
  String get cancel => _t('取消', 'Cancel');
  String get confirm => _t('确定', 'OK');

  String error(String code) => switch (code) {
    'PIN_MISMATCH' => _t(
      '证书指纹对不上，可能连到了别的设备；请在电脑上重新生成二维码',
      'The certificate fingerprint does not match; regenerate the QR code on the computer',
    ),
    'UNREACHABLE' || 'DISCONNECTED' || 'TIMEOUT' => _t(
      '连不上电脑：确认两边在同一网络，且电脑上手机访问已打开',
      'Cannot reach the computer: check you are on the same network and phone access is on',
    ),
    'UNAUTHORIZED' || 'PAIR_EXPIRED' || 'PAIR_INVALID' => _t(
      '配对链接已过期或已用过，请在电脑上重新生成',
      'The pairing link expired or was used; generate a new one on the computer',
    ),
    'BAD_PAIR_LINK' => _t('链接里没有证书指纹，请更新电脑上的应用', 'The link has no certificate fingerprint; update the computer app'),
    _ => _t('出错了（$code）', 'Something went wrong ($code)'),
  };

  // ---- settings ----
  String get computer => _t('电脑', 'Computer');
  String get name => _t('名称', 'Name');
  String get fingerprintFooter => _t(
    '和电脑设置页上显示的指纹一致，才说明连的是你的电脑。',
    'Matches the fingerprint shown in the computer\'s settings when it is really your computer.',
  );
  String get devicesFooter => _t('在电脑上也可以随时撤销任何一台。', 'You can revoke any of them on the computer as well.');
  String get revokeAction => _t('撤销', 'Revoke');
  String get forgetAction => _t('忘记', 'Forget');
  String get revokeFooter => _t(
    '撤销会删除电脑上这台手机的凭据；忘记只清掉手机上的数据。',
    'Revoke deletes this phone\'s credential on the computer; Forget only clears this phone.',
  );
  String get about => _t('Nomi 手机 App · 1.0.0', 'Nomi for phone · 1.0.0');
  String get route => _t('连接', 'Connection');
  String get fingerprint => _t('证书指纹', 'Certificate fingerprint');
  String get devices => _t('已配对的设备', 'Paired devices');
  String get thisPhone => _t('本机', 'This phone');
  String get language => _t('语言', 'Language');
  String get followSystem => _t('跟随系统', 'System');
  String get appearance => _t('外观', 'Appearance');
  String get showMascot => _t('显示诺米形象', 'Show Nomi character');
  String get showMascotFooter => _t(
    '打开后工作台、Agents、设备等页面会显示诺米的插画。欢迎页始终显示。',
    'Shows Nomi illustrations on the workbench, Agents, devices and other pages. The welcome page always shows it.',
  );
  String get revoke => _t('撤销这台手机', 'Revoke this phone');
  String get revokeBody => _t(
    '电脑会删除这台手机的凭据，手机上的缓存也会清掉。之后要重新配对。',
    'The computer deletes this phone\'s credential and the phone clears its cache. You will need to pair again.',
  );
  String get revokeNeedsOnline => _t('需要连着电脑才能撤销；也可以在电脑上撤销', 'Connect to revoke, or revoke it on the computer');
  String get forget => _t('忘记这台电脑', 'Forget this computer');
  String get forgetBody => _t(
    '只清掉手机上的凭据和缓存；电脑上的配对记录还在，可以在电脑上撤销。',
    'Clears the credential and cache on this phone only; revoke it on the computer to remove the pairing there.',
  );
  String get noDevices => _t('连上电脑后显示', 'Shown when connected');

  // ---- brand / welcome ----
  String get appName => _t('Nomi · 诺米', 'Nomi');
  String get welcomeTitle => _t('让每一种 AI 能力，\n都为你所用。', 'Every AI capability,\nworking for you.');
  String get welcomeSub => 'One place. Every AI capability.';
  String get getStarted => _t('开始使用', 'Get started');
  String get skip => _t('跳过', 'Skip');
  String get back => _t('返回', 'Back');

  // ---- tabs (v2 four-tab IA) ----
  String get tabSessions => _t('会话', 'Chats');
  String get tabWorkbench => _t('工作台', 'Workbench');
  String get tabAgents => 'Agents';
  String get tabSettings => _t('设置', 'Settings');
  // Kept so older call sites / comments still compile if referenced.
  String get tabHome => tabWorkbench;
  String get tabTasks => tabAgents;
  String get tabMe => tabSettings;

  // ---- home ----
  String get greeting => _t('你好！有什么可以帮你的吗？', 'Hi! What can I help you with?');
  String get sessionsSubtitle => _t('当前设备的对话记录', 'Conversations on this computer');
  String get newSession => _t('新建会话', 'New chat');
  String get newSessionSoon => _t(
    '手机还不能在电脑上新建会话，协议接通后这里会直接开一个。',
    'This phone cannot start a new session on the computer yet. The button will do that once the protocol supports it.',
  );
  String get pinnedSection => _t('置顶重点', 'Pinned');
  String runningNow(int n) => _t('$n 项进行中', n == 1 ? '1 in progress' : '$n in progress');
  String get recentTimeline => _t('最近时间流', 'Recent');
  String sessionCount(int n) => _t('共 $n 条', n == 1 ? '1 chat' : '$n chats');
  String get selectDevice => _t('选择设备', 'Choose a computer');
  String get selectDeviceSub => _t('切换当前工作空间关联的主机', 'Switch the computer linked to this workspace');
  String devicesOnlineCount(int n) => _t('$n 台在线', n == 1 ? '1 online' : '$n online');
  String get currentDevice => _t('当前设备', 'Current');
  String get onlineCurrent => _t('在线 · 当前设备', 'Online · current');
  String get onlineFree => _t('在线 · 空闲', 'Online · idle');
  String offlineLastSeen(String when) => _t('离线 · 上次连接 $when', 'Offline · last seen $when');
  String get deviceOfflineLocked => _t('离线设备不能切换为当前工作空间', 'An offline computer cannot be selected as the current workspace');
  String get onlyThisComputer => _t(
    '已配对的电脑会列在这里。离线的只能查看，不能切换。',
    'Paired computers are listed here. Offline ones can be viewed but not selected.',
  );
  String get managePairing => _t('管理设备与配对权限', 'Manage pairing and permissions');

  String get myAgents => _t('我的 Agents', 'My Agents');
  String get viewAll => _t('查看全部', 'View all');
  String tasksRunning(int n) => _t('$n 个任务正在运行', n == 1 ? '1 task running' : '$n tasks running');
  String waitingCount(int n) => _t('$n 个任务等你批准', n == 1 ? '1 task needs you' : '$n tasks need you');
  String sessionsTotal(int n) => _t('共 $n 个会话，点开查看', '$n sessions in total');
  String get connectedComputers => _t('连接的电脑', 'Connected computers');
  String devicesOnline(int n) => _t('$n 台设备在线', '$n online');
  String get onlineWorking => _t('在线 · 工作中', 'Online · working');
  String get onlineIdle => _t('在线 · 空闲', 'Online · idle');
  String get onlineShort => _t('在线', 'Online');
  String get offlineShort => _t('离线', 'Offline');
  String get connectingShort => _t('正在连接', 'Connecting');
  String get quickTransfer => _t('文件传输', 'File transfer');
  String get quickAssist => _t('远程协助', 'Remote assist');
  String get quickSync => _t('任务同步', 'Task sync');
  String get workbench => _t('工作台', 'Workbench');
  String get mobileWorkspace => _t('移动工作空间', 'Mobile workspace');
  String get viewAllArrow => _t('查看全部 →', 'See all →');
  String get recentSessions => _t('最近会话', 'Recent chats');
  String get quickActionsGrid => _t('跨端工具', 'Tools');
  String get transferCardSub => _t('手机传文件到电脑 · 接收 To Phone 文件', 'Send files or pull from To Phone');
  String get connectionAndAlerts => _t('设备与提醒', 'Devices & alerts');
  String pairedHostsCount(int n) => _t('已配对 $n 台电脑', n == 1 ? '1 paired computer' : '$n paired computers');
  String pendingApprovalsBanner(int n) => _t('$n 个操作正在等你批准', n == 1 ? '1 action waiting for approval' : '$n actions waiting for approval');
  String get pendingApprovalsTap => _t('点击立即处理', 'Tap to review');
  String get allSessionsLabel => _t('全部会话', 'Total');
  String get agentsSubtitle => _t('查看助手进度与待确认事项', 'Progress and items waiting on you');
  String get runningLabel => _t('运行中', 'Running');
  String get confirmLabel => _t('待确认', 'Needs you');
  String get scanCode => _t('扫码', 'Scan');

  // ---- agents ----
  String get agents => 'Agents';
  String get filterAll => _t('全部', 'All');
  String get filterRunning => _t('运行中', 'Running');
  String get filterConfirm => _t('待确认', 'Needs you');
  String get filterDone => _t('已完成', 'Finished');
  String get noRunning => _t('现在没有运行中的任务', 'Nothing is running right now');
  String get noConfirm => _t('现在没有待确认的事项', 'Nothing is waiting on you');
  String get noDone => _t('还没有完成的任务', 'Nothing finished yet');
  String agentAction(String status) => status;
  String get promoTitle => _t('多个 Agents 并行工作', 'Agents working in parallel');
  String get promoBody => _t('在电脑上同时开几个会话，\n这里一眼看全', 'Start several on your computer\nand follow them all here');

  // ---- coming soon / transfer ----
  String get comingSoon => _t('即将支持', 'Coming soon');
  String get comingSoonBody => _t('这个功能还在路上，上线后会在这里打开。', 'This is on its way and will open here once it ships.');
  String get gotIt => _t('知道了', 'Got it');
  String get fileTransfer => _t('文件传输', 'File transfer');
  String get sendToComputer => _t('发送到电脑', 'Send to computer');
  String get receiveFromComputer => _t('从电脑接收', 'Receive');
  String get pickFile => _t('从手机选取文件', 'Choose files on this phone');
  String get pickPhoto => _t('选取照片', 'Choose photos');
  String get orDrop => _t('文件或照片，单个不超过 25 MB', 'Files or photos, up to 25 MB each');
  String get receiveHint => _t('电脑「Nomi Mobile / To Phone」文件夹里的文件会出现在这里。', 'Files in the computer\'s Nomi Mobile / To Phone folder show up here.');
  String get manyTypes => _t('选取文件或照片，经已配对的连接传到电脑。', 'Pick a file or photo to send over the paired link.');
  String get recentTransfers => _t('最近传输', 'Recent transfers');
  String get transferTarget => _t('目标设备', 'Destination');
  String transferCount(int n) => _t('$n 个文件', n == 1 ? '1 file' : '$n files');
  String get transferSending => _t('正在发送…', 'Sending…');
  String get transferReceiving => _t('正在接收…', 'Receiving…');
  String get transferNone => _t('还没有传输记录', 'No transfers yet');
  String get transferNeedLink => _t('先连上已配对的电脑，才能传输文件。', 'Connect to a paired computer to transfer files.');
  String get transferTooLarge => _t('文件超过 25 MB，没有发送。', 'The file is larger than 25 MB and was not sent.');
  String get transferFailed => _t('传输失败', 'Transfer failed');
  String get transferEmptyList => _t('电脑那边还没有可接收的文件。把文件放到「Nomi Mobile / To Phone」后再刷新。', 'Nothing is waiting on the computer. Place files in Nomi Mobile / To Phone, then refresh.');
  String get refreshList => _t('刷新列表', 'Refresh list');
  String transferProgress(String done, String total) => _t('$done / $total', '$done / $total');
  String transferDelivered(String host, String size) => _t('已送达 $host · $size', 'Delivered to $host · $size');
  String transferSavedOnPhone(String size) => _t('已保存到本机 · $size', 'Saved on this phone · $size');

  // ---- devices ----
  String get myDevices => _t('我的设备', 'My devices');
  String get addDevice => _t('添加设备', 'Add device');
  String lastActive(String when) => _t('上次活跃：$when', 'Last active: $when');
  String get guideTitle => _t('设备连接指南', 'Connecting a device');
  String get guideBody => _t('三步把电脑连到手机', 'Three steps to link your computer');
  String get viewGuide => _t('查看教程', 'View guide');
  String get addDeviceTitle => _t('添加另一台电脑？', 'Add another computer?');
  String get addDeviceBody => _t(
    '扫描或粘贴新电脑上的配对链接。已配对的电脑都会保留，之后可以切换。',
    'Scan or paste the pairing link from the new computer. Existing pairings are kept, and you can switch later.',
  );
  String get addComputer => _t('添加电脑', 'Add a computer');
  String get viaRelayShort => _t('可经中继连接', 'Reachable via relay');
  String get continueAction => _t('继续', 'Continue');
  String get viewDetails => _t('查看详情', 'Details');
  String get metricsSoon => _t('指标即将支持', 'Metrics coming soon');
  String get memory => _t('内存', 'Memory');
  String get network => _t('网络', 'Network');
  String get quickActions => _t('常用操作', 'Quick actions');
  String get sendFile => _t('发送文件', 'Send file');
  String get viewScreen => _t('查看屏幕', 'View screen');
  String get recentActivity => _t('最近活动', 'Recent activity');
  String get noActivity => _t('还没有活动', 'No activity yet');
  String get connectionInfo => _t('连接信息', 'Connection');

  // ---- task sync ----
  String get syncTitle => _t('任务同步', 'Task sync');
  String get syncSub => _t('把电脑上的任务状态同步到这台手机', 'Bring task state from the computer onto this phone');
  String get syncScope => _t('同步范围', 'What to sync');
  String syncSelected(int n, int total) => _t('已选 $n/$total 项', '$n of $total selected');
  String get syncTasks => _t('当前任务', 'Current tasks');
  String get syncTasksNote => _t('任务状态、进度与运行结果', 'Status, progress and results');
  String get syncHistory => _t('会话记录', 'Conversation history');
  String get syncHistoryNote => _t('此项目中的对话内容', 'Chats in this workspace');
  String get syncFiles => _t('文件与素材', 'Files and assets');
  String get syncFilesNote => _t('电脑「To Phone」里你勾选的文件', 'Files you pick from the computer’s To Phone folder');
  String get startSync => _t('开始同步', 'Start sync');
  String get syncing => _t('正在同步数据...', 'Syncing…');
  String get syncCompleted => _t('已完成同步', 'Synced');
  String get syncPickOne => _t('请至少选择 1 项', 'Select at least one item');
  String get syncPickFiles => _t('请勾选要同步到本机的文件', 'Check the files you want on this phone');
  String get lastSyncNever => _t('尚未同步', 'Not synced yet');
  String lastSyncAt(String when) => _t('上次同步于$when', 'Last synced $when');
  String get lastSyncJustNow => _t('上次同步于刚刚', 'Last synced just now');
  String lastSyncToday(String time) => _t('上次同步于今天 $time', 'Last synced today $time');
  String get channelOk => _t('通道正常', 'Link is up');
  String get channelOff => _t('当前离线', 'Offline right now');
  String get syncNeedsOnline => _t('连上电脑后才能同步', 'Connect to the computer to sync');
  String get syncFailed => _t('同步失败，请重试', 'Sync failed, try again');
  String get syncHint => _t(
    '电脑仍是运行主体。同步的是当前任务状态和最近会话记录（最多 30 段、每段 200 条），图片不会过来。文件只传你勾选的「To Phone」文件，不作为发指令的通道。',
    'The computer stays in charge. This copies current task state and recent chats (up to 30 sessions, 200 messages each). Images are not transferred. Only To Phone files you check are copied, and never used as a command channel.',
  );
  String syncSummary({required int tasks, required int histories, required int files, required int failed}) {
    final parts = <String>[];
    if (tasks > 0) parts.add(_t('$tasks 个任务', tasks == 1 ? '1 task' : '$tasks tasks'));
    if (histories > 0) parts.add(_t('$histories 段会话', histories == 1 ? '1 chat' : '$histories chats'));
    if (files > 0) parts.add(_t('$files 个文件', files == 1 ? '1 file' : '$files files'));
    if (failed > 0) parts.add(_t('$failed 项失败', failed == 1 ? '1 failed' : '$failed failed'));
    if (parts.isEmpty) return _t('没有新的内容', 'Nothing new');
    return _t('已同步 ${parts.join(" · ")}', 'Synced ${parts.join(" · ")}');
  }

  // ---- settings / me ----
  String get settingsSubtitle => _t('此手机的连接与偏好', 'Connection and preferences on this phone');
  String get appearanceTheme => _t('外观主题', 'Appearance');
  String get themeLight => _t('浅色', 'Light');
  String get themeLightSub => _t('浅色底与深色文字', 'Light canvas, dark text');
  String get themeDark => _t('深色', 'Dark');
  String get themeDarkSub => _t('深色底与浅色文字', 'Dark canvas, light text');
  String get themeSystem => _t('跟随系统', 'System');
  String get themeSystemSub => _t('随系统外观自动切换昼夜主题', 'Follow the system light or dark appearance');
  String get themeCurrent => _t('当前', 'Current');
  String get themeHighContrast => _t('高对比', 'Contrast');
  String get themeAuto => _t('自动', 'Auto');
  String get preferences => _t('偏好设置', 'Preferences');
  String get taskReminders => _t('任务提醒', 'Task alerts');
  String get taskRemindersSub => _t('请求确认与运行完成提醒', 'Approvals and when a run finishes');
  String get taskRemindersFooter => _t(
    '默认关闭。电脑连接后默认实时传送状态与提醒；打开后会在应用内提示并响应深链接。如需离线后台推送，可在下方配置 ntfy。',
    'Off by default. The computer forwards live status and alerts automatically; turn this on for in-app alerts and deep links, or configure optional offline ntfy push below.',
  );
  String get liveApprovalAlert => _t('有操作正在等你批准', 'An action is waiting for your approval');
  String get liveTurnDoneAlert => _t('一个会话已完成本轮输出', 'A session finished its turn');
  String get viewAction => _t('查看', 'View');
  String get pushSettingsTitle => _t('后台推送（ntfy，可选）', 'Background push (ntfy, optional)');
  String get pushSettingsSub => _t('离开 App 时通过自建 ntfy 服务器提醒', 'Offline alerts via your own ntfy server');
  String get pushEnableTitle => _t('开启后台推送', 'Enable background push');
  String get pushEnableSub => _t('仅发送固定提示，不含会话正文；保存在已连接电脑上', 'Fixed alerts only, no chat content; stored on the computer');
  String get pushUrlLabel => _t('ntfy 主题地址', 'ntfy topic URL');
  String get pushUrlHint => 'https://ntfy.example.com/your-topic';
  String get pushUrlInvalid => _t('地址需为 https://服务器/主题（http:// 仅限本机测试）', 'Must be https://host/topic (http:// on loopback only)');
  String get pushTokenLabel => _t('访问令牌（可选）', 'Access token (optional)');
  String get pushTokenSaved => _t('已存于电脑钥匙串（留空不修改）', 'Saved in computer keychain (leave blank to keep)');
  String get pushTokenHint => _t('无需认证可留空', 'Optional');
  String get pushClearToken => _t('清除令牌', 'Clear token');
  String get pushSave => _t('保存配置', 'Save settings');
  String get pushSavedNotice => _t('后台推送配置已保存', 'Push settings saved');
  String get pushTest => _t('发送测试推送', 'Send test push');
  String get pushTestSuccess => _t('测试推送已发送', 'Test push sent');
  String get pushNeedsOnline => _t('连上电脑后才能读取或修改后台推送配置', 'Connect to your computer to view or change push settings');
  String get pushStatusOn => _t('后台推送已开启', 'Background push is on');
  String get pushStatusOff => _t('后台推送已关闭', 'Background push is off');
  String pushStatusError(String e) => _t('推送异常：$e', 'Push error: $e');
  String get pushFooter => _t(
    '订阅同一主题即可在未打开 App 时收到提醒。访问令牌仅存在电脑系统钥匙串里，不在手机留存。',
    'Subscribe to the same topic for alerts while away. Access tokens stay in the computer keychain only.',
  );
  String pairedWith(String host) => _t('已配对 $host', 'Paired with $host');
  String get notifications => _t('通知设置', 'Notifications');
  String get general => _t('通用设置', 'General');
  String get aboutNomi => _t('关于 Nomi', 'About Nomi');
  String get help => _t('帮助与反馈', 'Help & feedback');
  String get revokeThisPhone => _t('撤销本机', 'Revoke this phone');
  String get version => _t('版本', 'Version');
  String get aboutBody => _t(
    'Nomi 手机 App 让你在手机上跟进电脑上的 AI 会话：看进度、批准操作、随时叫停。所有工作仍在你的电脑上运行。',
    'Nomi for phone lets you follow the AI sessions on your computer: watch progress, approve actions and stop runs. All the work still happens on your computer.',
  );
  String get placeholderArt =>
      _t('界面插画为占位素材，正式发布前会替换。', 'Illustrations are placeholders and will be replaced before release.');
  String get revokeMeFooter =>
      _t('撤销后电脑会删除这台手机的凭据，之后要重新配对。', 'The computer deletes this phone\'s credential; you will need to pair again.');
  String get myComputer => _t('连接的电脑', 'Computer');
  String get pairedPhones => _t('已配对的手机', 'Paired phones');

  // ---- runtime switch & new session ----
  String get switchRuntimeTitle => _t('切换执行底座', 'Switch runtime');
  String get switchRuntimeSub => _t('在内置对话与已配置的 CLI 间切换', 'Switch between Nomi and configured CLI agents');
  String get newSessionSub => _t('选择底座与项目目录开启新对话', 'Choose a runtime and project folder');
  String get runtimeCurrent => _t('当前底座', 'Current');
  String get runtimeConfirmSwitch => _t('切换底座', 'Switch runtime');
  String get runtimeConfirmCreate => _t('开始对话', 'Start chat');
  String get runtimeProjectTitle => _t('选择项目文件夹', 'Select project folder');
  String get runtimeNeedsProject => _t('电脑端尚未添加可用项目文件夹，请先在电脑端添加项目', 'No project folder on the computer yet. Add one on the computer first.');
  String get runtimeOnlineRequired => _t('请先连接电脑后再切换底座', 'Connect to your computer to switch runtime');
  String get newSessionOnlineRequired => _t('请先连接电脑后再新建会话', 'Connect to your computer to start a new chat');
  String get runtimeSessionTitleHint => _t('会话标题（可选）', 'Session title (optional)');
  String get runtimeSwitchedNotice => _t('已切换底座', 'Runtime switched');
  String get runtimeLoading => _t('正在读取电脑端可用底座…', 'Loading available runtimes…');
  String get runtimeLoadFailed => _t('读取底座列表失败，请确认电脑端已更新并重试', 'Could not load runtimes. Check your computer app is up to date.');
  String get runtimeNeedsDesktopUpgrade => _t('请先重启或更新电脑端 Nomi 以启用底座切换与新建会话', 'Restart or update Nomi on your computer to switch runtimes or create chats.');

  // ---- Dynamic Island / Live Updates ----
  String get liveIsland => _t('灵动岛与实时状态条', 'Dynamic Island & Live Updates');
  String get liveIslandSub => _t('任务运行或待确认时在系统灵动岛与顶部胶囊实时显示', 'Mirror active runs and approvals on Dynamic Island & top pill');
  String get liveIslandFooter => _t('开启后会在应用顶部展示实时胶囊，并在支持的 iOS 灵动岛与 Android 通知栏同步进度与一键批准。', 'Shows a live pill in app and syncs progress & quick approve to iOS Dynamic Island and Android Live Updates.');
  String get islandApprovalPending => _t('待确认操作', 'Action pending');
  String get islandRunning => _t('正在执行', 'Running');
  String get islandQuickApprove => _t('批准', 'Approve');
  String get quickApproveDone => _t('已通过远程通知批准操作', 'Approved from quick action');
  String get quickRejectDone => _t('已通过远程通知拒绝操作', 'Rejected from quick action');
  String get quickActionSkipped => _t('请进入会话页面处理此请求', 'Open the chat to handle this request');

  // ---- Workspace Diff & Changes ----
  String get diffChipLabel => _t('改动', 'Changes');
  String get diffTitle => _t('工作区文件改动', 'Workspace changes');
  String get diffEmpty => _t('当前工作区没有未提交的改动', 'No uncommitted changes in this workspace');
  String get diffUnavailable => _t('当前会话没有关联的 Git 工作区', 'No Git repository attached to this session');
  String diffFilesCount(int n) => _t('$n 个文件改动', n == 1 ? '1 file changed' : '$n files changed');
  String get diffTruncatedNotice => _t('部分过长改动已截断，请在电脑端查看完整 Diff', 'Large patches were truncated; view full diff on computer');

  // ---- Granular Approvals, Traces & Multimodal Composer ----
  String get planApproveReady => _t('可以直接在手机端确认执行此计划', 'You can approve this plan directly from your phone');
  String get planModeManual => _t('逐步确认执行', 'Confirm steps');
  String get planModeAuto => _t('自动允许改文件', 'Auto-accept edits');
  String get allowForSession => _t('本会话始终允许', 'Allow for session');
  String get rejectWithFeedback => _t('附修改建议并拒绝', 'Reject with note');
  String get rejectFeedbackHint => _t('告诉智能体为什么拒绝或如何调整…', 'Tell the agent what to change instead…');
  String get sendRejection => _t('发送拒绝说明', 'Send rejection');
  String get attachImage => _t('添加图片', 'Attach image');
  String get removeImage => _t('移除图片', 'Remove image');
  String get slashCommands => _t('快捷指令', 'Quick commands');
  String get voiceInput => _t('语音输入', 'Voice dictation');
  String get voiceListening => _t('正在聆听，点击停止…', 'Listening, tap to stop…');
  String get voiceUnavailable => _t('当前设备不支持语音输入或未授权麦克风', 'Speech recognition unavailable or permission denied');
  String get loadOlder => _t('加载更早的消息', 'Load earlier messages');
  String get loadingOlder => _t('正在加载更早的消息…', 'Loading earlier messages…');
  String get searchSessionsHint => _t('搜索标题、底座或项目…', 'Search chats, runtime or project…');
  String get allProjectsFilter => _t('全部项目', 'All projects');
  String get noProjectOption => _t('不绑定项目文件夹', 'No project folder');
  String get noProjectOptionSub => _t('以通用对话方式运行，无需访问本地代码仓库', 'General chat without workspace folder binding');
  String get agentTaskLabel => _t('子智能体', 'Subagent');
  String get stoppedTag => _t('已停止', 'Stopped');

  // ---- Model selector, reasoning depth & subscription quotas ----
  String get modelSelectTitle => _t('选择模型与思考深度', 'Model & Thinking');
  String get modelSearchHint => _t('搜索模型或供应商…', 'Search models or providers…');
  String get modelFollowDefault => _t('跟随默认模型', 'Follow default');
  String get modelFollowDefaultSub => _t('由当前底座或全局路由自动决定', 'Uses the default runtime model');
  String get modelEmpty => _t('暂无可选模型，请检查电脑端供应商或 CLI 登录状态', 'No models available');
  String get modelLoading => _t('正在同步可用模型列表…', 'Loading available models…');
  String get modelAutoEffortNote => _t('当前模型由系统自动调度思考深度', 'Thinking depth is chosen automatically by this model');
  String get thinkingDepthLabel => _t('思考深度', 'Thinking depth');
  String get sourceOfficial => _t('官方账号', 'Official');
  String get sourceLocal => _t('本机登录', 'Local login');
  String get sourceThirdParty => _t('第三方 API', 'Third-party');
  String get accountLabel => _t('账号', 'Account');
  String get localSignedIn => _t('本机 CLI 已登录', 'Local CLI signed in');
  String get localNotSignedIn => _t('电脑端本机 CLI 尚未登录，请先在电脑端完成登录', 'Not signed in locally on the computer');
  String get quotaTitle => _t('账号与订阅额度', 'Account Quotas');
  String get quotaSub => _t('查看 Antigravity / Claude / Codex / Grok 剩余额度', 'Check subscription quota windows');
  String get quotaRefresh => _t('刷新额度', 'Refresh');
  String get quotaRefreshing => _t('正在刷新…', 'Refreshing…');
  String get quotaExhausted => _t('已达限额', 'Limit reached');
  String get quotaEmpty => _t('暂无订阅额度快照，点右上角刷新从电脑端获取', 'No quota snapshot yet. Tap refresh to fetch.');
  String quotaRemaining(int pct) => _t('剩余 $pct%', '$pct% left');
  String quotaThrottled(int secs) => _t('请求过于频繁，${secs}s 后可重试', 'Throttled, retry in ${secs}s');

  // ---- Ask User Question Card ----
  String get questionTitle => _t('想问你', 'Quick question');
  String questionTimeLeft(String mmss) => _t('还剩 $mmss', '$mmss left');
  String get questionMultiHint => _t('可多选', 'Select all that apply');
  String get questionCustomHint => _t('自己写一个', 'Type your own answer');
  String get questionDetailsHint => _t('再补充一点（可选）', 'Add extra context (optional)');
  String get questionSkip => _t('先跳过', 'Skip');
  String get questionNext => _t('下一题', 'Next');
  String get questionSubmit => _t('提交回答', 'Submit');
  String questionPage(int cur, int total) => '$cur / $total';
  String get questionFailed => _t('提交回答失败，请重试', 'Could not submit answer, try again');

  // ---- Workspace Folder Browser ----
  String get folderPickerTitle => _t('选择电脑工作目录', 'Choose computer folder');
  String get folderBrowseComputer => _t('浏览电脑文件夹…', 'Browse computer folders…');
  String get folderSavedProjects => _t('常用项目', 'Saved projects');
  String get folderShortcutsTitle => _t('电脑常用位置', 'Quick locations');
  String get folderUpLevel => _t('上一级', 'Up');
  String get folderSearchHint => _t('筛选当前目录下的文件夹…', 'Filter subfolders…');
  String folderSelectCurrent(String name) => _t('选择「$name」', 'Use "$name"');
  String get folderSelectPrompt => _t('请先进入具体子文件夹后再选择', 'Open a specific subfolder to select');
  String get folderEmpty => _t('当前目录下没有子文件夹', 'No subfolders here');
  String get folderUnbound => _t('选择文件夹', 'Folder');
  String get folderAddedBadge => _t('已添加', 'Saved');
  String get folderLoadFailed => _t('读取电脑文件夹失败', 'Could not list computer folders');
  String get folderSwitchedNotice => _t('已更新会话工作目录', 'Updated session workspace folder');
  String get folderCreateNewSession => _t('用此文件夹新建会话', 'New session in this folder');

  // ---- Unified Runtime & Model Workbench ----
  String get runtimeAndModelTitle => _t('底座与模型', 'Runtime & Model');
  String get allProvidersLabel => _t('全部', 'All');
  String get vendorAllLabel => _t('全部厂商', 'All vendors');
  String get vendorOtherLabel => _t('其他', 'Other');
  String get quotaExpandLabel => _t('展开', 'Details');
  String get quotaCollapseLabel => _t('收起', 'Hide');
  String get runtimeSectionLabel => _t('执行底座', 'Runtime');
  String switchToRuntimeBtn(String name) => _t('仅切换到 $name', 'Switch to $name');
  String get bindFolderToUseCli => _t('该底座需要绑定电脑工作目录后才可使用', 'Select a computer folder to use this runtime');
  String get pickFolderAction => _t('选择电脑文件夹', 'Choose folder');
  String get viewAllQuotas => _t('全部额度', 'All quotas');

  // ---- Minimal Transcript Mode ----
  String minimalStepsWorked(String dur, int count) => _t('已处理 $dur · $count 步', 'Worked $dur · $count steps');
  String minimalStepsDone(int count) => _t('已完成 $count 步', '$count steps');
  String minimalStepsRunning(int count, String action) =>
      action.isNotEmpty ? _t('第 $count 步 · $action', 'Step $count · $action') : _t('第 $count 步', 'Step $count');
  String get minimalStepThinking => _t('思考中', 'Thinking');
  String minimalStepTool(String name) => _t('调用 $name', 'Running $name');
  String minimalStepsErrors(int count) => _t('$count 处异常', '$count failed');
  String quotaUpdatedAgo(double? updatedAtMs) {
    if (updatedAtMs == null || updatedAtMs <= 0) return '';
    final diffMin = ((DateTime.now().millisecondsSinceEpoch - updatedAtMs) / 60000).floor();
    if (diffMin <= 0) return _t('刚刚更新', 'Updated just now');
    if (diffMin < 60) return _t('$diffMin 分钟前更新', '${diffMin}m ago');
    final h = diffMin ~/ 60;
    return _t('$h 小时前更新', '${h}h ago');
  }

  String effortLabel(String effort) {
    switch (effort.trim().toLowerCase()) {
      case 'minimal':
        return _t('极简', 'Minimal');
      case 'low':
        return _t('轻度', 'Low');
      case 'medium':
        return _t('中', 'Medium');
      case 'high':
        return _t('高', 'High');
      case 'xhigh':
        return _t('极高', 'Extra high');
      case 'max':
        return _t('最高', 'Max');
      case 'ultra':
        return _t('ultra', 'Ultra');
      case 'on':
        return _t('思考开', 'On');
      default:
        return effort;
    }
  }

  String sendError(Object err) {
    if (err is RpcError) {
      if (err.code == 'DISCONNECTED' || err.code == 'TIMEOUT' || err.code == 'UNREACHABLE') {
        return _t('已断开连接，请确认电脑在线后重试', 'Disconnected. Check your computer is online and try again.');
      }
      if (err.code == 'NOT_FOUND') {
        return _t('电脑端未找到该会话（可能已删除或重启电脑端可恢复）', 'Session not found on the computer');
      }
      final msg = err.message.trim();
      if (msg.isNotEmpty) {
        if (msg == 'this conversation is not using the managed runtime') {
          return _t('请更新或重启电脑端 Nomi，使旧对话支持从手机续聊', 'Update or restart Nomi on your computer to reply to this chat');
        }
        return _t('发送失败：$msg', 'Send failed: $msg');
      }
      return _t('发送失败（${err.code}）', 'Send failed (${err.code})');
    }
    return sendFailed;
  }
}
