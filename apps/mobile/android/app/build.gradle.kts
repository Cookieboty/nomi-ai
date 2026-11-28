plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
}

android {
    namespace = "ai.nomi.phone"
    compileSdk = 35

    defaultConfig {
        applicationId = "ai.nomi.phone"
        minSdk = 26
        targetSdk = 35
        versionCode = 1
        versionName = "0.1.0"
    }

    // 签名配置不入库：release 用你自己的 keystore（见 apps/mobile/README.md），debug 用 Android SDK 自带的调试签名
    buildTypes {
        release {
            isMinifyEnabled = false
        }
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
    kotlinOptions {
        jvmTarget = "17"
    }

    sourceSets["main"].assets.srcDir(layout.buildDirectory.dir("generated/shellAssets"))
}

// 把桌面端的 PWA + 桥打包进 assets/web（需要本机有 Node 20+，见 ../scripts/bundle-web.mjs）
val bundleWeb by tasks.registering(Exec::class) {
    val out = layout.buildDirectory.dir("generated/shellAssets/web")
    inputs.dir(rootProject.file("../../desktop-go/internal/core/mobilecp/pwa"))
    inputs.file(rootProject.file("../shared/native-bridge.js"))
    outputs.dir(out)
    commandLine("node", rootProject.file("../scripts/bundle-web.mjs").absolutePath, out.get().asFile.absolutePath)
}
tasks.named("preBuild") { dependsOn(bundleWeb) }

dependencies {
    implementation("androidx.webkit:webkit:1.12.1")
    implementation("androidx.activity:activity-ktx:1.9.3")
    implementation("com.squareup.okhttp3:okhttp:4.12.0")
}
