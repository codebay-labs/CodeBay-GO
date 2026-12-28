package com.codebay.chat.core

import android.content.Context
import android.content.pm.PackageInfo
import android.content.pm.PackageManager
import android.os.Build
import java.io.File
import java.security.MessageDigest

/** Reads APK metadata and signing certificates through the Android package manager. */
class AndroidApkInspector(context: Context) : ApkInspector {
    private val appContext = context.applicationContext
    private val packageManager: PackageManager = appContext.packageManager

    @Suppress("DEPRECATION")
    private fun flags(): Int =
        if (Build.VERSION.SDK_INT >= 28) {
            PackageManager.GET_SIGNING_CERTIFICATES
        } else {
            PackageManager.GET_SIGNATURES
        }

    @Suppress("DEPRECATION")
    override fun inspect(file: File): ApkCertificateInfo {
        val archive = packageManager.getPackageArchiveInfo(file.absolutePath, flags())
            ?: throw UpdateException(UpdateErrorKind.PackageInvalid, "cannot inspect apk")
        val versionCode = if (Build.VERSION.SDK_INT >= 28) {
            archive.longVersionCode
        } else {
            archive.versionCode.toLong()
        }
        return ApkCertificateInfo(
            packageName = archive.packageName,
            versionCode = versionCode,
            versionName = archive.versionName ?: "",
            signatureDigests = certificateDigests(archive),
        )
    }

    @Suppress("DEPRECATION")
    override fun installed(packageName: String): ApkCertificateInfo? {
        val info = try {
            packageManager.getPackageInfo(packageName, flags())
        } catch (_: PackageManager.NameNotFoundException) {
            return null
        }
        val versionCode = if (Build.VERSION.SDK_INT >= 28) {
            info.longVersionCode
        } else {
            info.versionCode.toLong()
        }
        return ApkCertificateInfo(
            packageName = info.packageName,
            versionCode = versionCode,
            versionName = info.versionName ?: "",
            signatureDigests = certificateDigests(info),
        )
    }

    @Suppress("DEPRECATION")
    private fun certificateDigests(info: PackageInfo): Set<String> {
        val signatures = if (Build.VERSION.SDK_INT >= 28) {
            val signing = info.signingInfo
            if (signing != null) {
                if (signing.hasMultipleSigners()) {
                    signing.apkContentsSigners
                } else {
                    signing.signingCertificateHistory
                }
            } else {
                info.signatures
            }
        } else {
            info.signatures
        }
        return signatures?.map { signature ->
            val digest = MessageDigest.getInstance("SHA-256").digest(signature.toByteArray())
            digest.joinToString("") { "%02x".format(it) }
        }?.toSet().orEmpty()
    }
}
