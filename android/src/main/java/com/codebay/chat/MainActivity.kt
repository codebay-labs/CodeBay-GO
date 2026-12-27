package com.codebay.chat

import android.Manifest
import android.content.Intent
import android.content.pm.PackageManager
import android.content.res.Configuration
import android.graphics.Color
import android.net.Uri
import android.os.Bundle
import android.provider.Settings
import android.webkit.*
import android.widget.FrameLayout
import androidx.activity.ComponentActivity
import androidx.activity.OnBackPressedCallback
import androidx.activity.enableEdgeToEdge
import androidx.activity.result.contract.ActivityResultContracts
import androidx.camera.core.*
import androidx.camera.lifecycle.ProcessCameraProvider
import androidx.camera.view.PreviewView
import androidx.core.content.ContextCompat
import androidx.core.view.ViewCompat
import androidx.core.view.WindowInsetsCompat
import androidx.core.view.WindowInsetsControllerCompat
import com.google.zxing.BinaryBitmap
import com.google.zxing.PlanarYUVLuminanceSource
import com.google.zxing.common.HybridBinarizer
import com.google.zxing.qrcode.QRCodeReader
import org.json.JSONObject
import java.util.concurrent.Executors

class MainActivity : ComponentActivity() {
    private lateinit var web: WebView
    private lateinit var preview: PreviewView
    private val io = Executors.newFixedThreadPool(4)
    private val analyzer = Executors.newSingleThreadExecutor()
    private var camera: ProcessCameraProvider? = null
    private var session: Bridge? = null
    private var generation = 0
    private var scanning = false
    private val permission = registerForActivityResult(ActivityResultContracts.RequestPermission()) {
        if (scanning) {
            if (it) startCamera() else stopWith("denied")
        }
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        val root = FrameLayout(this)
        preview = PreviewView(this).apply { implementationMode = PreviewView.ImplementationMode.COMPATIBLE }
        web = WebView(this).apply {
            setBackgroundColor(Color.TRANSPARENT)
            settings.apply {
                javaScriptEnabled = true
                allowFileAccess = false
                allowContentAccess = false
                blockNetworkLoads = true
                cacheMode = WebSettings.LOAD_NO_CACHE
                setSupportMultipleWindows(false)
            }
            webViewClient = object : WebViewClient() {
                override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest) = true
            }
            addJavascriptInterface(Port(), "Native")
        }
        root.addView(preview)
        root.addView(web)
        ViewCompat.setOnApplyWindowInsetsListener(root) { view, insets ->
            val bars = insets.getInsets(WindowInsetsCompat.Type.systemBars() or
                WindowInsetsCompat.Type.ime() or WindowInsetsCompat.Type.displayCutout())
            view.setPadding(bars.left, bars.top, bars.right, bars.bottom)
            WindowInsetsCompat.CONSUMED
        }
        setContentView(root)
        onBackPressedDispatcher.addCallback(this, object : OnBackPressedCallback(true) {
            override fun handleOnBackPressed() {
                web.evaluateJavascript("window.goBack && goBack()") {
                    if (it != "true") moveTaskToBack(true)
                }
            }
        })
        fun asset(name: String) = assets.open(name).bufferedReader().use { it.readText() }
        val icons = JSONObject()
        for (dir in listOf("agents", "uiicons")) {
            for (file in assets.list(dir).orEmpty()) {
                val svg = asset("$dir/$file")
                icons.put("$dir/${file.removeSuffix(".svg")}",
                    if (dir == "uiicons") svg.replace("#000", "currentColor") else svg)
            }
        }
        val portraits = assets.open("avatars/people.jpg").use {
            java.util.Base64.getEncoder().encodeToString(it.readBytes())
        }
        val html = asset("index.html")
            .replace("/*PORTRAITS*/", portraits)
            .replace("/*AVATARS*/", "const desktopIcons=$icons;\n" + asset("avatar.js")).replace("/*STYLE*/", asset("style.css"))
            .replace("/*UI*/", asset("ui.js"))
            .replace("/*BRAND*/", resources.openRawResource(R.drawable.brand).use {
                java.util.Base64.getEncoder().encodeToString(it.readBytes())
            })
            .replace("/*APP*/", asset("app.js"))
            .replace("/*MARKDOWN*/", asset("markdown.js"))
            .replace("/*MDLIB*/", asset("vendor/markdown-it.min.js"))
        web.loadDataWithBaseURL("https://app.invalid/", html, "text/html", "utf-8", null)
    }

    override fun onConfigurationChanged(newConfig: Configuration) {
        super.onConfigurationChanged(newConfig)
        js("window.applyTheme && applyTheme()")
    }

    private fun js(script: String) {
        if (!isDestroyed) web.evaluateJavascript(script, null)
    }

    private val appearance by lazy { getSharedPreferences("appearance", MODE_PRIVATE) }

    private inner class Port {
        @JavascriptInterface fun pairedBefore() = appearance.getBoolean("pairedBefore", false)

        @JavascriptInterface fun themeMode() = appearance.getString("theme", "system") ?: "system"

        @JavascriptInterface fun setThemeMode(mode: String) {
            if (mode in listOf("system", "light", "dark")) {
                appearance.edit().putString("theme", mode).apply()
            }
        }

        @JavascriptInterface fun dark() =
            resources.configuration.uiMode and Configuration.UI_MODE_NIGHT_MASK == Configuration.UI_MODE_NIGHT_YES

        @JavascriptInterface fun bars(dark: Boolean) = runOnUiThread {
            (web.parent as? FrameLayout)?.setBackgroundColor(if (dark) 0xff101318.toInt() else Color.WHITE)
            WindowInsetsControllerCompat(window, web).apply {
                isAppearanceLightStatusBars = !dark
                isAppearanceLightNavigationBars = !dark
            }
        }

        @JavascriptInterface fun control(action: String) = runOnUiThread {
            if (isDestroyed) return@runOnUiThread
            when (action) {
                "forget" -> appearance.edit().remove("pairedBefore").apply()
                "settings" -> startActivity(Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, Uri.parse("package:$packageName")))
                "stop", "scan" -> {
                    generation++
                    session = null
                    camera?.unbindAll()
                    scanning = action == "scan"
                    if (scanning) {
                        if (checkSelfPermission(Manifest.permission.CAMERA) == PackageManager.PERMISSION_GRANTED) startCamera()
                        else permission.launch(Manifest.permission.CAMERA)
                    }
                }
            }
        }

        @JavascriptInterface fun call(id: Int, action: String, raw: String) = runOnUiThread {
            val bridge = session ?: return@runOnUiThread
            io.execute {
                val result = runCatching { bridge.call(action, JSONObject(raw)) }
                runOnUiThread reply@{
                    if (session !== bridge) return@reply
                    val status = (result.exceptionOrNull() as? HttpFailure)?.status ?: if (result.isFailure) -1 else 0
                    val data = JSONObject.quote(result.getOrNull()?.toString() ?: "{}")
                    js("receive($id,$status,JSON.parse($data))")
                }
            }
        }
    }

    private fun stopWith(screen: String) {
        scanning = false
        camera?.unbindAll()
        js("openScreen('$screen')")
    }

    private fun pair(qr: String) {
        val ticket = generation
        stopWith("pairing")
        io.execute {
            val bridge = runCatching { Bridge.pair(qr) }.getOrNull()
            runOnUiThread {
                if (ticket == generation) {
                    session = bridge
                    if (bridge == null) {
                            js("openScreen('failed')")
                        } else {
                            appearance.edit().putBoolean("pairedBefore", true).apply()
                            js("connected(${JSONObject.quote(bridge.address)})")
                        }
                }
            }
        }
    }

    private fun startCamera() {
        val ticket = generation
        val future = ProcessCameraProvider.getInstance(this)
        future.addListener({
            if (generation != ticket || !scanning) return@addListener
            try {
                val provider = future.get()
                camera = provider
                val view = Preview.Builder().build().apply { setSurfaceProvider(preview.surfaceProvider) }
                val frames = ImageAnalysis.Builder()
                    .setBackpressureStrategy(ImageAnalysis.STRATEGY_KEEP_ONLY_LATEST).build()
                frames.setAnalyzer(analyzer) { image ->
                    val qr = try { decode(image) } finally { image.close() }
                    if (qr != null) runOnUiThread {
                        if (ticket == generation && scanning) {
                            pair(qr)
                        }
                    }
                }
                provider.bindToLifecycle(this, CameraSelector.DEFAULT_BACK_CAMERA, view, frames)
            } catch (_: Exception) {
                stopWith("failed")
            }
        }, ContextCompat.getMainExecutor(this))
    }

    private fun decode(image: ImageProxy): String? = runCatching {
        val plane = image.planes[0]
        val data = ByteArray(plane.buffer.remaining())
        plane.buffer.get(data)
        decodeQr(data, plane.rowStride, image.width, image.height)
    }.getOrNull()

    override fun onDestroy() {
        generation++
        scanning = false
        session = null
        camera?.unbindAll()
        analyzer.shutdownNow()
        io.shutdownNow()
        web.destroy()
        super.onDestroy()
    }
}

internal fun decodeQr(data: ByteArray, stride: Int, width: Int, height: Int): String {
    val source = PlanarYUVLuminanceSource(data, stride, height, 0, 0, width, height, false)
    return QRCodeReader().decode(BinaryBitmap(HybridBinarizer(source))).text
}
