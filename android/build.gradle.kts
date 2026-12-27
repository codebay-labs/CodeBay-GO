plugins {
    id("com.android.application") version "8.13.2"
    id("org.jetbrains.kotlin.android") version "2.2.21"
}

android {
    namespace = "com.codebay.chat"
    compileSdk = 36
    defaultConfig {
        testInstrumentationRunner = "com.codebay.chat.ChatCheck"
        minSdk = 26
        targetSdk = 36
        versionCode = 3
        versionName = "0.2.0"
    }
}

dependencies {
    androidTestImplementation("androidx.collection:collection:1.4.2")
    androidTestImplementation("androidx.arch.core:core-runtime:2.2.0")
    implementation("androidx.drawerlayout:drawerlayout:1.1.1")
    implementation("androidx.core:core-ktx:1.16.0")
    implementation("androidx.appcompat:appcompat:1.7.0")
    implementation("androidx.fragment:fragment:1.5.4")
    implementation("org.jetbrains.kotlinx:kotlinx-coroutines-android:1.10.2")
    implementation("androidx.activity:activity:1.10.1")
    for (module in listOf("camera-camera2", "camera-lifecycle", "camera-view")) {
        implementation("androidx.camera:$module:1.6.2")
    }
    implementation("com.google.zxing:core:3.5.4")
}

kotlin.compilerOptions.jvmTarget.set(org.jetbrains.kotlin.gradle.dsl.JvmTarget.JVM_1_8)

// Package the same portrait sheet and vector artwork used by the desktop.
val desktopAvatars by tasks.registering(Sync::class) {
    from("../internal/app/assets") {
        include("avatars/people.jpg", "agents/*.svg")
        for (icon in listOf("feishu-group", "alert", "code", "sparkles", "shield-check",
            "cpu", "workflow", "git-branch", "wrench", "list-checks", "bell", "terminal")) {
            include("uiicons/$icon.svg")
        }
    }
    into(layout.buildDirectory.dir("generated/desktopAvatars"))
}
android.sourceSets.getByName("main").assets.srcDir(layout.buildDirectory.dir("generated/desktopAvatars"))
tasks.named("preBuild") { dependsOn(desktopAvatars) }

val desktopBrand by tasks.registering(Sync::class) {
    from("../resources/icon.png") {
        rename { "brand.png" }
        into("drawable-nodpi")
    }
    into(layout.buildDirectory.dir("generated/desktopBrand"))
}
android.sourceSets.getByName("main").res.srcDir(layout.buildDirectory.dir("generated/desktopBrand"))
tasks.named("preBuild") { dependsOn(desktopBrand) }
