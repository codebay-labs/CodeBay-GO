package com.codebay.chat.ui

import android.util.Size
import android.view.ViewGroup
import androidx.camera.core.CameraSelector
import androidx.camera.core.ImageAnalysis
import androidx.camera.core.ImageProxy
import androidx.camera.core.Preview
import androidx.camera.core.resolutionselector.ResolutionSelector
import androidx.camera.core.resolutionselector.ResolutionStrategy
import androidx.camera.lifecycle.ProcessCameraProvider
import androidx.camera.view.PreviewView
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.viewinterop.AndroidView
import androidx.core.content.ContextCompat
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver
import androidx.lifecycle.compose.LocalLifecycleOwner
import com.google.zxing.BinaryBitmap
import com.google.zxing.DecodeHintType
import com.google.zxing.PlanarYUVLuminanceSource
import com.google.zxing.common.HybridBinarizer
import com.google.zxing.qrcode.QRCodeReader
import java.util.concurrent.Executors
import java.util.concurrent.atomic.AtomicBoolean

internal fun decodeQr(data: ByteArray, stride: Int, width: Int, height: Int): String {
    val source = PlanarYUVLuminanceSource(data, stride, height, 0, 0, width, height, false)
    return QRCodeReader().decode(BinaryBitmap(HybridBinarizer(source)), mapOf(DecodeHintType.TRY_HARDER to true)).text
}

private class ScannerHolder {
    var provider: ProcessCameraProvider? = null
    var analysis: ImageAnalysis? = null
}

@Composable
fun CameraScanner(
    onQr: (String) -> Unit,
    onError: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val context = LocalContext.current
    val lifecycleOwner = LocalLifecycleOwner.current
    val previewView = remember {
        PreviewView(context).apply {
            layoutParams = ViewGroup.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT,
                ViewGroup.LayoutParams.MATCH_PARENT,
            )
            implementationMode = PreviewView.ImplementationMode.COMPATIBLE
        }
    }
    val holder = remember { ScannerHolder() }
    val executor = remember { Executors.newSingleThreadExecutor() }
    val mainExecutor = remember { ContextCompat.getMainExecutor(context) }
    val triggered = remember { AtomicBoolean(false) }
    val disposed = remember { AtomicBoolean(false) }

    DisposableEffect(lifecycleOwner) {
        fun bind() {
            if (disposed.get() || triggered.get()) return
            val future = ProcessCameraProvider.getInstance(context)
            future.addListener({
                if (disposed.get() || triggered.get()) return@addListener
                try {
                    val provider = future.get()
                    holder.provider = provider
                    provider.unbindAll()
                    val preview = Preview.Builder().build().also {
                        it.setSurfaceProvider(previewView.surfaceProvider)
                    }
                    val analysis = ImageAnalysis.Builder()
                        .setResolutionSelector(
                            ResolutionSelector.Builder().setResolutionStrategy(
                                ResolutionStrategy(Size(1280, 960), ResolutionStrategy.FALLBACK_RULE_CLOSEST_HIGHER_THEN_LOWER),
                            ).build(),
                        )
                        .setBackpressureStrategy(ImageAnalysis.STRATEGY_KEEP_ONLY_LATEST)
                        .build()
                    analysis.setAnalyzer(executor) { image ->
                        val qr = try {
                            decodeImage(image)
                        } catch (_: Exception) {
                            null
                        } finally {
                            image.close()
                        }
                        if (qr != null && triggered.compareAndSet(false, true)) {
                            mainExecutor.execute {
                                if (!disposed.get()) onQr(qr)
                            }
                        }
                    }
                    holder.analysis = analysis
                    provider.bindToLifecycle(
                        lifecycleOwner,
                        CameraSelector.DEFAULT_BACK_CAMERA,
                        preview,
                        analysis,
                    )
                } catch (_: Exception) {
                    mainExecutor.execute {
                        if (!disposed.get()) onError()
                    }
                }
            }, mainExecutor)
        }
        val observer = LifecycleEventObserver { _, event ->
            when (event) {
                Lifecycle.Event.ON_START -> bind()
                Lifecycle.Event.ON_STOP -> {
                    holder.provider?.unbindAll()
                    holder.analysis?.clearAnalyzer()
                    holder.analysis = null
                }
                else -> Unit
            }
        }
        lifecycleOwner.lifecycle.addObserver(observer)
        onDispose {
            disposed.set(true)
            lifecycleOwner.lifecycle.removeObserver(observer)
            holder.provider?.unbindAll()
            holder.analysis?.clearAnalyzer()
            holder.analysis = null
            executor.shutdownNow()
        }
    }

    AndroidView(
        factory = { previewView },
        modifier = modifier.fillMaxSize(),
    )
}

private fun decodeImage(image: ImageProxy): String? {
    val plane = image.planes[0]
    val buffer = plane.buffer
    buffer.rewind()
    val data = ByteArray(buffer.remaining())
    buffer.get(data)
    return decodeQr(data, plane.rowStride, image.width, image.height)
}
