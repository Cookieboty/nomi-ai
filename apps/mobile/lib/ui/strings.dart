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
  String get cannotReachBody => _t('电脑要开着并联网，手机和它在同一网络，或走你自己的通道 / 中继。',
      'Keep the computer on and online, on the same network as this phone, or reachable through your tunnel or relay.');
  String get sectionWaiting => _t('待处理', 'Waiting on you');
  String get sectionRecent => _t('最近', 'Recent');
  String get yesterday => _t('昨天', 'Yesterday');
  List<String> get weekdays => zh ? const ['周一', '周二', '周三', '周四', '周五', '周六', '周日'] : const ['Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat', 'Sun'];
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
  String get emptySessionBody => _t('发一条消息，电脑上的这个会话会接着做。', 'Send a message and the session on your computer picks it up.');
  String get code => _t('代码', 'Code');
  String get copy => _t('复制', 'Copy');
  String get copied => _t('已复制', 'Copied');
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
  String get pairBody => _t('在电脑上打开 设置 → 隐私与权限 → 手机，打开「允许手机连接」，再点「配对新手机」。配对要在同一局域网或你自己的通道上完成。',
      'On the computer, open Settings → Privacy & permissions → Phone, turn on "Allow phone connections" and choose "Pair a new phone". '
      'Pair on the same local network or your own tunnel.');
  String get scan => _t('扫码配对', 'Scan to pair');
  String get scanInstead => _t('改用扫码', 'Scan instead');
  String get pasteFromClipboard => _t('从剪贴板粘贴', 'Paste from clipboard');
  String get pairTagline => _t('在手机上看会话、批准操作、随时叫停。\n一切仍在你的电脑上运行。',
      'Follow sessions, approve actions and stop runs from your phone. Everything still runs on your computer.');
  String get pairStep1 => _t('在电脑上打开 设置 → 隐私与权限 → 手机', 'On your computer, open Settings → Privacy & permissions → Phone');
  String get pairStep2 => _t('打开「允许手机连接」，\n再点「配对新手机」', 'Turn on "Allow phone connections" and choose "Pair a new phone"');
  String get pairStep3 => _t('用这台手机扫描屏幕上的二维码', 'Scan the QR code on screen with this phone');
  String get pairFootnote => _t('只在局域网或你自己的通道上配对 · 凭据只存在系统钥匙串', 'Pair on your network or tunnel · credentials stay in the system keychain');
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
        'PIN_MISMATCH' => _t('证书指纹对不上，可能连到了别的设备；请在电脑上重新生成二维码',
            'The certificate fingerprint does not match; regenerate the QR code on the computer'),
        'UNREACHABLE' || 'DISCONNECTED' || 'TIMEOUT' => _t('连不上电脑：确认两边在同一网络，且电脑上手机访问已打开',
            'Cannot reach the computer: check you are on the same network and phone access is on'),
        'UNAUTHORIZED' || 'PAIR_EXPIRED' || 'PAIR_INVALID' => _t('配对链接已过期或已用过，请在电脑上重新生成',
            'The pairing link expired or was used; generate a new one on the computer'),
        'BAD_PAIR_LINK' => _t('链接里没有证书指纹，请更新电脑上的应用', 'The link has no certificate fingerprint; update the computer app'),
        _ => _t('出错了（$code）', 'Something went wrong ($code)'),
      };

  // ---- settings ----
  String get computer => _t('电脑', 'Computer');
  String get name => _t('名称', 'Name');
  String get fingerprintFooter => _t('和电脑设置页上显示的指纹一致，才说明连的是你的电脑。', 'Matches the fingerprint shown in the computer\'s settings when it is really your computer.');
  String get devicesFooter => _t('在电脑上也可以随时撤销任何一台。', 'You can revoke any of them on the computer as well.');
  String get revokeAction => _t('撤销', 'Revoke');
  String get forgetAction => _t('忘记', 'Forget');
  String get revokeFooter => _t('撤销会删除电脑上这台手机的凭据；忘记只清掉手机上的数据。', 'Revoke deletes this phone\'s credential on the computer; Forget only clears this phone.');
  String get about => _t('Nomi 手机 App · 1.0.0', 'Nomi for phone · 1.0.0');
  String get route => _t('连接', 'Connection');
  String get fingerprint => _t('证书指纹', 'Certificate fingerprint');
  String get devices => _t('已配对的设备', 'Paired devices');
  String get thisPhone => _t('本机', 'This phone');
  String get language => _t('语言', 'Language');
  String get followSystem => _t('跟随系统', 'System');
  String get revoke => _t('撤销这台手机', 'Revoke this phone');
  String get revokeBody => _t('电脑会删除这台手机的凭据，手机上的缓存也会清掉。之后要重新配对。',
      'The computer deletes this phone\'s credential and the phone clears its cache. You will need to pair again.');
  String get revokeNeedsOnline => _t('需要连着电脑才能撤销；也可以在电脑上撤销', 'Connect to revoke, or revoke it on the computer');
  String get forget => _t('忘记这台电脑', 'Forget this computer');
  String get forgetBody => _t('只清掉手机上的凭据和缓存；电脑上的配对记录还在，可以在电脑上撤销。',
      'Clears the credential and cache on this phone only; revoke it on the computer to remove the pairing there.');
  String get noDevices => _t('连上电脑后显示', 'Shown when connected');
}
