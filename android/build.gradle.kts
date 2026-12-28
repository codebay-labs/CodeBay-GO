plugins {
    id("com.android.application") version "8.13.2"
    id("org.jetbrains.kotlin.android") version "2.2.21"
    id("org.jetbrains.kotlin.plugin.compose") version "2.2.21"
}

android {
    namespace = "com.codebay.chat"
    compileSdk = 36
    buildFeatures { compose = true }
    defaultConfig {
        testInstrumentationRunner = "androidx.test.runner.AndroidJUnitRunner"
        minSdk = 26
        targetSdk = 36
        versionCode = 3
        versionName = "0.2.0"
    }
}

dependencies {
    testImplementation("junit:junit:4.13.2")
    implementation("androidx.core:core-ktx:1.16.0")
    implementation("org.jetbrains.kotlinx:kotlinx-coroutines-android:1.10.2")
    implementation(platform("androidx.compose:compose-bom:2025.12.01"))
    implementation("androidx.compose.ui:ui")
    implementation("androidx.compose.foundation:foundation")
    implementation("androidx.compose.material3:material3")
    implementation("androidx.activity:activity-compose:1.10.1")
    implementation("androidx.lifecycle:lifecycle-runtime-compose:2.9.4")
    implementation("androidx.lifecycle:lifecycle-viewmodel-ktx:2.9.4")
    for (module in listOf("camera-camera2", "camera-lifecycle", "camera-view")) {
        implementation("androidx.camera:$module:1.6.2")
    }
    implementation("com.google.zxing:core:3.5.4")
    androidTestImplementation(platform("androidx.compose:compose-bom:2025.12.01"))
    androidTestImplementation("androidx.compose.ui:ui-test-junit4")
    androidTestImplementation("androidx.test.ext:junit:1.2.1")
    androidTestImplementation("androidx.test:runner:1.6.2")
    debugImplementation("androidx.compose.ui:ui-test-manifest")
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
