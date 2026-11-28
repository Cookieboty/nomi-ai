import UIKit

// 外壳只做三件事：打开打包进来的 PWA、把连接信息存进钥匙串、按证书固定值原生拨号。
// 不是第二个编辑器 / 终端；会话、工具、文件与 CLI 登录都留在电脑上。
@main
final class AppDelegate: UIResponder, UIApplicationDelegate {
    func application(
        _ application: UIApplication,
        didFinishLaunchingWithOptions launchOptions: [UIApplication.LaunchOptionsKey: Any]?
    ) -> Bool {
        true
    }
}

final class SceneDelegate: UIResponder, UIWindowSceneDelegate {
    var window: UIWindow?
    private var shell: ShellViewController?

    func scene(
        _ scene: UIScene,
        willConnectTo session: UISceneSession,
        options connectionOptions: UIScene.ConnectionOptions
    ) {
        guard let windowScene = scene as? UIWindowScene else { return }
        let shell = ShellViewController()
        let window = UIWindow(windowScene: windowScene)
        window.rootViewController = shell
        window.makeKeyAndVisible()
        self.window = window
        self.shell = shell
        // 冷启动时就是被配对链接拉起来的：桥会先存着，等 app.js 装好处理函数
        for context in connectionOptions.urlContexts {
            shell.handlePairLink(context.url)
        }
    }

    func scene(_ scene: UIScene, openURLContexts URLContexts: Set<UIOpenURLContext>) {
        for context in URLContexts {
            shell?.handlePairLink(context.url)
        }
    }
}
