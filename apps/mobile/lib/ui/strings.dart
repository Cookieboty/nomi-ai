import 'package:material_ui/material_ui.dart';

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
  String get directTunnel => _t('直连 · 你的通道', 'Direct · your tunnel');
  String get directLoopback => _t('直连 · 本机', 'Direct · this computer');
  String get viaRelay => _t('经中继 · 端到端加密', 'Via relay · end-to-end encrypted');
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
  String get mdImageFailed => _t('图片加载失败', 'Image failed to load');
  String get mdImageUnsupported => _t('不支持的图片链接', 'Unsupported image link');
  String get mdImageOnComputer => _t('图片在电脑上，手机无法显示', 'Image is on the computer');
  String mdImageLocal(String path) => _t('本地图片不可用：$path', 'Local image unavailable: $path');
  String get approvalEyebrow => _t('需要你批准', 'NEEDS YOUR APPROVAL');
  String get planTitle => _t('执行计划', 'Plan');
  String get composerHint => _t('发给电脑上的这个会话', 'Message this session on the computer');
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
    '在电脑上打开 设置 → 隐私与权限 → 手机，打开「允许手机连接」，再点「配对新手机」。配对要在同一局域网或你自己的通道上完成。',
    'On the computer, open Settings → Privacy & permissions → Phone, turn on "Allow phone connections" and choose "Pair a new phone". '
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
      _t('在电脑上打开 设置 → 隐私与权限 → 手机', 'On your computer, open Settings → Privacy & permissions → Phone');
  String get pairStep2 =>
      _t('打开「允许手机连接」，\n再点「配对新手机」', 'Turn on "Allow phone connections" and choose "Pair a new phone"');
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
  String get revokedNotice => _t('这台手机已被撤销，需要重新配对', 'This phone was revoked; pair again');
  String get replaceTitle => _t('换成另一台电脑？', 'Switch to another computer?');
  String get replaceBody => _t('会忘掉当前电脑的配对和缓存。', 'This forgets the current computer and its cache.');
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
    '打开后首页、Agents、设备等页面会显示诺米的插画。欢迎页始终显示。',
    'Shows Nomi illustrations on Home, Agents, devices and other pages. The welcome page always shows it.',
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
  String get back => _t('返回', 'Back');

  // ---- tabs ----
  String get tabHome => _t('首页', 'Home');
  String get tabTasks => _t('任务', 'Tasks');
  String get tabMe => _t('我的', 'Me');

  // ---- home ----
  String get greeting => _t('你好！有什么可以帮你的吗？', 'Hi! What can I help you with?');
  String get myAgents => _t('我的 Agents', 'My Agents');
  String get viewAll => _t('查看全部', 'View all');
  String tasksRunning(int n) => _t('$n 个任务正在运行', n == 1 ? '1 task running' : '$n tasks running');
  String waitingCount(int n) => _t('$n 个任务等你批准', n == 1 ? '1 task needs you' : '$n tasks need you');
  String sessionsTotal(int n) => _t('共 $n 个会话，点开查看', '$n sessions in total');
  String get connectedComputers => _t('连接的电脑', 'Connected computers');
  String devicesOnline(int n) => _t('$n 台设备在线', '$n online');
  String get onlineWorking => _t('在线 · 工作中', 'Online · working');
  String get onlineIdle => _t('在线 · 空闲', 'Online · idle');
  String get offlineShort => _t('离线', 'Offline');
  String get connectingShort => _t('正在连接', 'Connecting');
  String get quickTransfer => _t('传输文件', 'Send files');
  String get quickAssist => _t('远程协助', 'Remote help');
  String get quickSync => _t('任务同步', 'Task sync');
  String get scanCode => _t('扫码', 'Scan');

  // ---- agents ----
  String get agents => 'Agents';
  String get filterAll => _t('全部', 'All');
  String get filterRunning => _t('运行中', 'Running');
  String get filterDone => _t('已完成', 'Finished');
  String get noRunning => _t('现在没有运行中的任务', 'Nothing is running right now');
  String get noDone => _t('还没有完成的任务', 'Nothing finished yet');
  String get promoTitle => _t('多个 Agents 并行工作', 'Agents working in parallel');
  String get promoBody => _t('在电脑上同时开几个会话，\n这里一眼看全', 'Start several on your computer\nand follow them all here');

  // ---- coming soon / transfer ----
  String get comingSoon => _t('即将支持', 'Coming soon');
  String get comingSoonBody => _t('这个功能还在路上，上线后会在这里打开。', 'This is on its way and will open here once it ships.');
  String get gotIt => _t('知道了', 'Got it');
  String get fileTransfer => _t('文件传输', 'File transfer');
  String get sendToComputer => _t('发送到电脑', 'Send to computer');
  String get receiveFromComputer => _t('从电脑接收', 'Receive');
  String get pickFile => _t('点击选择文件', 'Tap to choose files');
  String get orDrop => _t('或拖拽文件到此处', 'or drop files here');
  String get manyTypes => _t('支持多种文件类型', 'Many file types supported');
  String get recentTransfers => _t('最近传输', 'Recent transfers');
  String get transferSoon =>
      _t('文件传输即将支持，上线后传过的文件会列在这里。', 'File transfer is coming soon; files you send will be listed here.');

  // ---- devices ----
  String get myDevices => _t('我的设备', 'My devices');
  String get addDevice => _t('添加设备', 'Add device');
  String lastActive(String when) => _t('上次活跃：$when', 'Last active: $when');
  String get guideTitle => _t('设备连接指南', 'Connecting a device');
  String get guideBody => _t('三步把电脑连到手机', 'Three steps to link your computer');
  String get viewGuide => _t('查看教程', 'View guide');
  String get addDeviceTitle => _t('换一台电脑？', 'Use another computer?');
  String get addDeviceBody => _t(
    '每台手机目前只连一台电脑。要添加新电脑，会先忘记现在这台（电脑上的配对记录还在）。',
    'A phone links to one computer for now. Adding a new one forgets the current computer on this phone (its record stays on the computer).',
  );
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
  String get syncTitle => _t('跨设备同步任务与进度', 'Sync tasks across devices');
  String get syncSub => _t('无缝衔接你的工作流', 'Pick up right where you left off');
  String get syncTasks => _t('同步当前任务', 'Sync current tasks');
  String get syncTasksNote => _t('从电脑拉取会话列表与状态', 'Pull the session list and status from the computer');
  String get syncHistory => _t('同步会话记录', 'Sync conversation history');
  String get syncHistoryNote => _t('打开会话时自动同步并缓存', 'Synced and cached when you open a session');
  String get syncFiles => _t('同步文件与素材', 'Sync files and assets');
  String get startSync => _t('开始同步', 'Start syncing');
  String synced(int n) => _t('已同步 $n 个任务', n == 1 ? 'Synced 1 task' : 'Synced $n tasks');
  String get syncNeedsOnline => _t('连上电脑后才能同步', 'Connect to the computer to sync');
  String get syncFailed => _t('同步失败，请重试', 'Sync failed, try again');

  // ---- me ----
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
}
