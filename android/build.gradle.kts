plugins {
    id("com.android.application") version "8.13.2"
    id("org.jetbrains.kotlin.android") version "2.2.21"
    id("org.jetbrains.kotlin.plugin.compose") version "2.2.21"
}

val mygoVersion = Regex("\"version\"\\s*:\\s*\"([^\"]+)\"")
    .find(rootProject.file("../mygo.json").readText())
    ?.groupValues
    ?.get(1)
    ?: error("mygo.json is missing a version")

fun versionCodeOf(version: String): Int {
    val parts = version.substringBefore("-").substringBefore("+").split(".")
    val major = parts.getOrNull(0)?.toIntOrNull() ?: error("invalid version: $version")
    val minor = parts.getOrNull(1)?.toIntOrNull() ?: 0
    val patch = parts.getOrNull(2)?.toIntOrNull() ?: 0
    return major * 10000 + minor * 100 + patch
}

val releaseKeystorePath = providers.environmentVariable("ANDROID_KEYSTORE_FILE").orNull?.takeIf { it.isNotBlank() }
val releaseKeystorePassword = providers.environmentVariable("ANDROID_KEYSTORE_PASSWORD").orNull?.takeIf { it.isNotBlank() }
val releaseKeyAlias = providers.environmentVariable("ANDROID_KEY_ALIAS").orNull?.takeIf { it.isNotBlank() }
val releaseKeyPassword = providers.environmentVariable("ANDROID_KEY_PASSWORD").orNull?.takeIf { it.isNotBlank() }
val releaseSigningValues = listOf(releaseKeystorePath, releaseKeystorePassword, releaseKeyAlias, releaseKeyPassword)
val releaseSigningConfigured = releaseSigningValues.all { it != null }
if (releaseSigningValues.any { it != null } && !releaseSigningConfigured) {
    error("Incomplete Android release signing: set ANDROID_KEYSTORE_FILE, ANDROID_KEYSTORE_PASSWORD, ANDROID_KEY_ALIAS and ANDROID_KEY_PASSWORD")
}
if (gradle.startParameter.taskNames.any { it.contains("Release", ignoreCase = true) } && !releaseSigningConfigured) {
    error("Android release signing is not configured: set ANDROID_KEYSTORE_FILE, ANDROID_KEYSTORE_PASSWORD, ANDROID_KEY_ALIAS and ANDROID_KEY_PASSWORD")
}
if (releaseSigningConfigured && !file(requireNotNull(releaseKeystorePath)).isFile) {
    error("ANDROID_KEYSTORE_FILE does not exist")
}

android {
    namespace = "com.codebay.chat"
    compileSdk = 36
    buildFeatures {
        compose = true
        buildConfig = true
    }
    defaultConfig {
        testInstrumentationRunner = "androidx.test.runner.AndroidJUnitRunner"
        minSdk = 26
        targetSdk = 36
        versionCode = versionCodeOf(mygoVersion)
        versionName = mygoVersion
    }
    signingConfigs {
        create("release") {
            if (releaseSigningConfigured) {
                storeFile = file(requireNotNull(releaseKeystorePath))
                storePassword = requireNotNull(releaseKeystorePassword)
                keyAlias = requireNotNull(releaseKeyAlias)
                keyPassword = requireNotNull(releaseKeyPassword)
            }
        }
    }
    buildTypes {
        getByName("release") {
            if (releaseSigningConfigured) {
                signingConfig = signingConfigs.getByName("release")
            }
        }
    }
}

dependencies {
    testImplementation("junit:junit:4.13.2")
    testImplementation("org.jetbrains.kotlinx:kotlinx-coroutines-test:1.10.2")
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
        include("avatars/people.jpg", "agents/*.svg", "uiicons/*.svg")
    }
    into(layout.buildDirectory.dir("generated/desktopAvatars"))
}
android.sourceSets.getByName("main").assets.srcDir(layout.buildDirectory.dir("generated/desktopAvatars"))
tasks.named("preBuild") { dependsOn(desktopAvatars) }

val desktopBrand by tasks.registering(Sync::class) {
    from("../internal/app/assets/home") {
        include("ink-light.jpg", "ink-dark.jpg")
        rename { it.replace("-", "_") }
        into("drawable-nodpi")
    }
    from("../resources/icon.png") {
        rename { "brand.png" }
        into("drawable-nodpi")
    }
    into(layout.buildDirectory.dir("generated/desktopBrand"))
}
android.sourceSets.getByName("main").res.srcDir(layout.buildDirectory.dir("generated/desktopBrand"))
tasks.named("preBuild") { dependsOn(desktopBrand) }
