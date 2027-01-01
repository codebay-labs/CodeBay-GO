package com.codebay.chat

import android.content.Context
import android.graphics.Bitmap
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.asAndroidBitmap
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import com.codebay.chat.core.*
import com.codebay.chat.ui.*
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File

@RunWith(AndroidJUnit4::class)
class DeliverableUiCheck {
    @get:Rule val rule = createComposeRule()
    @Test fun nativeListDetailDiffAndOfflineHtml() {
        java.util.Locale.setDefault(java.util.Locale.SIMPLIFIED_CHINESE)
        val diff = "diff --git a/index.html b/index.html\n--- a/index.html\n+++ b/index.html\n@@ -1 +1 @@\n-old\n+new".toByteArray()
        val inline = """
            const button = document.getElementById('action');
            let count = 0;
            button.addEventListener('click', () => { count++; button.textContent = 'Clicked '+count; parent.postMessage({type:'click', count}, '*'); });
            let parentBlocked = false; try { parent.document.body; } catch (_) { parentBlocked = true; }
            let networkBlocked = false;
            fetch('https://invalid.example/blocked').then(()=>{}).catch(()=>{ networkBlocked=true; });
            window.addEventListener('message', event => {
                if (event.source !== parent || event.data !== 'probe') return;
                const rect = button.getBoundingClientRect();
                parent.postMessage({type:'probe', text:button.textContent, parentBlocked, networkBlocked, color:getComputedStyle(button).backgroundColor, x:rect.x, y:rect.y, width:rect.width, height:rect.height, origin:window.origin}, '*');
            });
        """.trimIndent()
        val style = "html,body{margin:0;background:#e0f2ff;font:20px sans-serif}button{position:absolute;left:24px;top:24px;width:200px;height:64px;background:rgb(12,110,80);color:white;border:0;border-radius:8px}h1{padding:112px 24px 0}"
        val html = "<!doctype html><html><head><meta name='viewport' content='width=device-width,initial-scale=1'><style>$style</style></head><body><button id='action'>Click demo</button><h1>离线交互演示</h1><script>$inline</script></body></html>".toByteArray()
        val bundleHtml = "<!doctype html><html><head><meta name='viewport' content='width=device-width,initial-scale=1'><link rel='stylesheet' href='assets/demo.css'></head><body><button id='action'>Click demo</button><h1>离线交互演示</h1><script src='assets/demo.js'></script></body></html>".toByteArray()
        val bundleFiles = linkedMapOf("index.html" to bundleHtml, "assets/demo.css" to style.toByteArray(), "assets/demo.js" to inline.toByteArray())
        val bundleManifest = Json.stringify(mapOf("version" to 1, "entry" to "index.html", "files" to bundleFiles.map { (path, data) -> mapOf("path" to path, "size" to data.size, "sha256" to sha256(data), "mime" to when { path.endsWith(".html") -> "text/html; charset=utf-8"; path.endsWith(".css") -> "text/css; charset=utf-8"; else -> "text/javascript; charset=utf-8" }) })).toByteArray()
        val bundleBytes = java.io.ByteArrayOutputStream().also { output -> java.util.zip.ZipOutputStream(output).use { zip -> (bundleFiles + ("manifest.json" to bundleManifest)).forEach { (path, bytes) -> zip.putNextEntry(java.util.zip.ZipEntry(path).apply { method = java.util.zip.ZipEntry.STORED; size = bytes.size.toLong(); compressedSize = size; crc = java.util.zip.CRC32().apply { update(bytes) }.value }); zip.write(bytes); zip.closeEntry() } } }.toByteArray()
        val artifact = DeliveryArtifact(8, 2, "demo.html", "text/html", html.size.toLong(), sha256(html))
        val sampleTime = System.currentTimeMillis() - 3600000L
        val item = DeliveryItem("result-1", "g", "t", 3, "m", "高级开发", "node-2", "frontend/web", "turn", "实现工作台 · 交互与接口联调", "完成应用入口和数据加载，补充异常状态及回归测试。", "completed", sampleTime + 120000L, 2, listOf(DeliveryChange("index.html", "modify", 1, 1, "", "", sha256(diff), "tracked")), listOf(artifact, DeliveryArtifact(9, 1, "demo-assets.zip", "application/zip", 8 * 1024 * 1024, "a".repeat(64), sourceOnly = true, sourceNode = 2)), listOf(DeliveryTest("单元测试", "passed", "1 passed")), "source_only", "complete", sourceNode = 2, replicaCount = 1, host = "dev-server", agentKind = "Codex")
        val stage = item.copy(id = "stage-1", stageId = "stage-1", requestMessageId = 10, createdAt = sampleTime, kind = "stage", title = "实现工作台，并完成接口联调与验收", summary = "已完成接口联调与回归测试。", requestText = "请完善应用入口、数据加载和异常处理。要求设计、开发、测试共同协作，提供完整交付成果，并验证各节点同步。", taskStatus = "completed", initiator = "用户", assignees = listOf("高级开发"), verifiers = listOf("架构师"), changes = emptyList(), artifacts = emptyList(), tests = emptyList(), status = "done", coverage = "request_stage", syncState = "source_only", replicaCount = 2, resultIds = listOf(item.id, "result-2"), turnCount = 2, fileCount = 3, artifactCount = 2, testCount = 1, contributors = listOf("高级开发", "架构师"), hosts = listOf("dev-server", "review-server"))
        val other = item.copy(id = "result-2", stageId = stage.stageId, title = "架构验收 · 启动流程", author = "架构师", agentKind = "Claude", node = "node-3", host = "review-server", status = "done", changes = listOf(DeliveryChange("api.go", "modify", 12, 4, "", "", "", "tracked")), artifacts = emptyList(), syncState = "available", coverage = "partial", createdAt = sampleTime + 240000L)
        val second = stage.copy(id = "stage-2", stageId = "stage-2", requestMessageId = 20, title = "优化消息加载与滚动定位", summary = "开发和检查同时执行，仍有成员在处理。", status = "streaming", turnCount = 2, fileCount = 1, artifactCount = 0, testCount = 0, syncState = "partial", resultIds = emptyList(), createdAt = sampleTime + 360000L)
        val historic = item.copy(id = "history", kind = "artifact", createdAt = sampleTime - 3600000L, title = "历史手动共享文件", summary = "原始文件记录 · 未关联需求", changes = emptyList(), tests = emptyList(), artifacts = listOf(artifact), coverage = "causal_unknown", syncState = "available")
        val screen = mutableStateOf(ChatUiState(screen = Screen.Deliverables, active = true, delivery = DeliveryState("g", "t", "移动工作台", items = listOf(second, stage, historic))))
        var hostActivity: android.app.Activity? = null
        rule.setContent {
            val context = LocalContext.current
            AppAssets.init(context)
            var owner: Context = context
            while (owner is android.content.ContextWrapper && owner !is android.app.Activity) owner = owner.baseContext
            hostActivity = owner as? android.app.Activity
            val vm = remember { ChatViewModel(context.getSharedPreferences("delivery_fixture", Context.MODE_PRIVATE), object : SessionStore { override fun save(endpoint:String,token:String,tlsFingerprint:String?)=false; override fun load(): SavedSession?=null; override fun clear()=Unit }) }
            CodeBayTheme(ThemeMode.Dark) {
                Box(Modifier.fillMaxSize().testTag("delivery-fixture-root")) {
                    val state = screen.value
                    when (state.screen) {
                        Screen.Deliverables -> DeliverablesScreen(state, vm)
                        Screen.DeliverableDetail -> DeliverableDetailScreen(state, vm)
                        Screen.DeliverablePreview -> DeliverablePreviewScreen(state, vm)
                        else -> Unit
                    }
                }
            }
        }
        fun awaitTag(tag: String) { rule.waitUntil(5_000) { runCatching { rule.onAllNodesWithTag(tag).fetchSemanticsNodes().isNotEmpty() }.getOrDefault(false) }; rule.onNodeWithTag(tag).assertIsDisplayed() }
        awaitTag("screen-deliverables")
        awaitTag("delivery-card-stage-1"); awaitTag("delivery-share"); capture("deliverable-list")
        rule.runOnIdle { screen.value = screen.value.copy(screen = Screen.DeliverableDetail, delivery = screen.value.delivery.copy(selected = stage, parentStage = stage, stageItems = listOf(item, other))) }
        awaitTag("delivery-request-text"); capture("deliverable-stage"); rule.onNodeWithTag("delivery-detail-content").performScrollToNode(hasTestTag("delivery-card-result-1")); awaitTag("delivery-card-result-1")
        rule.runOnIdle { screen.value = screen.value.copy(screen = Screen.DeliverableDetail, delivery = screen.value.delivery.copy(selected = item)) }
        awaitTag("delivery-change-index.html"); capture("deliverable-detail")
        rule.runOnIdle { screen.value = screen.value.copy(screen = Screen.DeliverablePreview, delivery = screen.value.delivery.copy(preview = DeliveryPreview(item, "index.html", "text/plain", sha256(diff), kind = "patch", loading = false, bytes = diff))) }
        awaitTag("delivery-native-diff"); rule.onNodeWithTag("delivery-download").assertIsDisplayed(); capture("deliverable-diff")
        val instrumentation = InstrumentationRegistry.getInstrumentation()
        fun findWeb(view: android.view.View): android.webkit.WebView? { if (view is android.webkit.WebView) return view; if (view is android.view.ViewGroup) for (i in 0 until view.childCount) findWeb(view.getChildAt(i))?.let { return it }; return null }
        fun webView() = requireNotNull(findWeb(requireNotNull(hostActivity).window.decorView))
        fun eval(code: String): String {
            val result = java.util.concurrent.CompletableFuture<String>()
            rule.runOnIdle { webView().evaluateJavascript(code) { result.complete(it) } }
            return result.get(4, java.util.concurrent.TimeUnit.SECONDS)
        }
        fun waitProbe(): JValue.Obj {
            var response: JValue.Obj? = null
            rule.waitUntil(10_000) {
                val raw = eval("JSON.stringify(window.testProbe || null)")
                val decoded = (Json.parse(raw) as? JValue.Str)?.value
                response = decoded?.let { Json.parse(it) as? JValue.Obj }
                response != null
            }
            return requireNotNull(response)
        }
        fun exercise(bytes: ByteArray, mime: String, name: String, screenshot: String) {
            val version = DeliveryArtifact(8, 2, name, mime, bytes.size.toLong(), sha256(bytes))
            rule.runOnIdle { screen.value = screen.value.copy(delivery = screen.value.delivery.copy(preview = DeliveryPreview(item, name, mime, sha256(bytes), version, "artifact", false, bytes = bytes))) }
            rule.waitUntil(10_000) { rule.onAllNodesWithTag("delivery-html-ready").fetchSemanticsNodes().isNotEmpty() }
            rule.onNodeWithTag("delivery-html-webview").assertIsDisplayed()
            rule.runOnIdle {
                val web = webView()
                org.junit.Assert.assertTrue(web.settings.blockNetworkLoads)
                org.junit.Assert.assertTrue(web.settings.blockNetworkImage)
                org.junit.Assert.assertTrue(web.settings.javaScriptEnabled)
                org.junit.Assert.assertFalse(web.settings.allowFileAccess)
                org.junit.Assert.assertFalse(web.settings.allowContentAccess)
                org.junit.Assert.assertFalse(web.settings.domStorageEnabled)
            }
            // This observer is injected only by test instrumentation into the trusted wrapper.
            // The opaque iframe can communicate results via postMessage, but cannot read the wrapper.
            eval("window.testProbe=null; window.testClick=null; window.addEventListener('message',e=>{if(e.source===document.querySelector('iframe').contentWindow){if(e.data.type==='probe')window.testProbe=e.data;if(e.data.type==='click')window.testClick=e.data}}); document.querySelector('iframe').contentWindow.postMessage('probe','*'); true;")
            val probe = waitProbe()
            org.junit.Assert.assertEquals("Click demo", probe.string("text"))
            org.junit.Assert.assertEquals("rgb(12, 110, 80)", probe.string("color"))
            org.junit.Assert.assertTrue(probe.bool("parentBlocked"))
            org.junit.Assert.assertEquals("null", probe.string("origin"))
            org.junit.Assert.assertTrue(probe.bool("networkBlocked"))
            val geometry = Json.parse((Json.parse(eval("JSON.stringify({w:innerWidth,h:innerHeight})")) as JValue.Str).value) as JValue.Obj
            org.junit.Assert.assertTrue(geometry.long("w") > 0 && geometry.long("h") > 0)
            // Deliver a real Android View touch at the button's DOM geometry, not a JS click.
            val frame = Json.parse((Json.parse(eval("JSON.stringify({x:document.querySelector('iframe').getBoundingClientRect().x,y:document.querySelector('iframe').getBoundingClientRect().y,w:document.querySelector('iframe').getBoundingClientRect().width,h:document.querySelector('iframe').getBoundingClientRect().height})")) as JValue.Str).value) as JValue.Obj
            org.junit.Assert.assertTrue("iframe must have non-zero visible height", (frame.get("h") as JValue.Num).raw.toDouble() > 100)
            val screenshotBefore = instrumentation.uiAutomation.takeScreenshot()
            val shotDir = File(instrumentation.targetContext.getExternalFilesDir(null), "shots").apply { mkdirs() }
            File(shotDir, "$screenshot-before.png").outputStream().use { screenshotBefore.compress(Bitmap.CompressFormat.PNG,100,it) }; screenshotBefore.recycle()
            rule.runOnIdle {
                val web = webView()
                val scaleX = web.width.toFloat() / geometry.long("w").toFloat()
                val scaleY = web.height.toFloat() / geometry.long("h").toFloat()
                val x = (frame.long("x") + probe.long("x") + probe.long("width") / 2) * scaleX
                val y = (frame.long("y") + probe.long("y") + probe.long("height") / 2) * scaleY
                android.util.Log.i("DeliverableUiCheck", "touch $x,$y web=${web.width}x${web.height} viewport=$geometry frame=$frame probe=$probe")
                web.requestFocus()
                val down = android.os.SystemClock.uptimeMillis()
                android.view.MotionEvent.obtain(down,down,android.view.MotionEvent.ACTION_DOWN,x,y,0).also { it.source = android.view.InputDevice.SOURCE_TOUCHSCREEN; web.dispatchTouchEvent(it); it.recycle() }
                android.view.MotionEvent.obtain(down,down+50,android.view.MotionEvent.ACTION_UP,x,y,0).also { it.source = android.view.InputDevice.SOURCE_TOUCHSCREEN; web.dispatchTouchEvent(it); it.recycle() }
            }
            rule.waitUntil(5_000) { eval("window.testClick ? window.testClick.count : 0") == "1" }
            eval("window.testProbe=null; document.querySelector('iframe').contentWindow.postMessage('probe','*'); true;")
            org.junit.Assert.assertEquals("Clicked 1", waitProbe().string("text"))
            Thread.sleep(400)
            val actual = instrumentation.uiAutomation.takeScreenshot()
            val dir = File(instrumentation.targetContext.getExternalFilesDir(null), "shots").apply { mkdirs() }
            File(dir, "$screenshot.png").outputStream().use { actual.compress(Bitmap.CompressFormat.PNG,100,it) }; actual.recycle()
        }
        exercise(bundleBytes, DELIVERY_BUNDLE_MIME, "demo.bundle.zip", "deliverable-html-bundle")
        exercise(html, "text/html", "demo.html", "deliverable-html")

    }
    @Test fun actualStageNavigationFromControllerAndMessageEntry() {
        java.util.Locale.setDefault(java.util.Locale.SIMPLIFIED_CHINESE)
        val stageId = "stage-request"
        val files = """[{"id":50,"version":1,"name":"prototype.html","mime":"text/html","size":123,"digest":"${"a".repeat(64)}"},{"id":51,"version":1,"name":"prototype.zip","mime":"application/zip","size":234,"digest":"${"b".repeat(64)}"}]"""
        val stageList = """{"items":[{"kind":"stage","id":"$stageId","stage_id":"$stageId","channel_id":"g","topic_id":"t","request_message_id":10,"request_text":"请实现工作台并完成接口联调。原始需求很长，需要保持阶段、成员和代码证据关联。","task_status":"in_progress","title":"完成用户需求","summary":"包含协作与接力","status":"streaming","turn_count":2,"file_count":1,"artifact_count":2,"artifacts":$files,"sync_state":"available","test_count":1,"contributors":["开发","验收"],"hosts":["node-1","node-2"],"result_ids":["turn-1","turn-2"]}]}"""
        val child = """{"id":"turn-1","stage_id":"$stageId","kind":"turn","artifacts":$files,"channel_id":"g","topic_id":"t","message_id":11,"request_message_id":10,"author":"开发","node":"1","title":"修改文件","status":"done","changes":[{"path":"main.go","operation":"modify","added":1}]}"""
        val raw = """{"items":[$child,{"id":"turn-2","stage_id":"$stageId","kind":"turn","channel_id":"g","topic_id":"t","message_id":12,"author":"验收","title":"测试执行中","status":"streaming"}]}"""
        var vmRef: ChatViewModel? = null
        rule.setContent {
            val context = LocalContext.current; AppAssets.init(context)
            val vm = remember {
                val session = SavedSession("100.64.0.10:8787", "a".repeat(64))
                val sessions = object : SessionStore { override fun save(endpoint: String, token: String, tlsFingerprint: String?) = false; override fun load() = session; override fun clear() = Unit }
                val transport = ChatTransport { _, action, args -> Json.parse(when (action) {
                    "inbox" -> """{"groups":[{"id":"g","name":"Team"}],"topics":{"g":[{"id":"t","is_main":true}]}}"""
                    "deliverables" -> when { args["stage_id"] == stageId -> raw; args["message_id"] == 11L -> """{"items":[$child]}"""; else -> stageList }
                    else -> "{}"
                }) }
                val pairing = object : PairingOperations { override fun pairQr(qr: String, proof: PairingProof?): Bridge = error("fixture"); override fun pairLan(endpoint: String, password: String, fingerprint: String, proof: PairingProof?): Bridge = error("fixture") }
                ChatViewModel(context.getSharedPreferences("delivery_actual_fixture", Context.MODE_PRIVATE), sessions, null, null, null, null, HttpUpdateClient(), transport, pairing, null, kotlinx.coroutines.Dispatchers.Default, null)
            }; vmRef = vm
            CodeBayTheme(ThemeMode.Dark) { Box(Modifier.fillMaxSize().testTag("delivery-fixture-root")) {
                when (vm.state.screen) { Screen.Deliverables -> DeliverablesScreen(vm.state, vm); Screen.DeliverableDetail -> DeliverableDetailScreen(vm.state, vm); else -> StatusRowCard(MessageDto(11L, kind = "member", text = "共享文件", workAction = "artifact_publish"), "开发", "") { vm.deliveryActions.openMessage("g", "t", 11, "消息成果", Screen.Home) } }
            } }
        }
        rule.waitUntil(10_000) { vmRef?.state?.active == true }
        rule.runOnIdle { vmRef!!.deliveryActions.open("g", "t", "工作台", Screen.Home) }
        rule.waitUntil(10_000) { rule.onAllNodesWithTag("delivery-card-$stageId").fetchSemanticsNodes().isNotEmpty() }
        rule.onNodeWithTag("delivery-share").assertIsDisplayed()
        rule.onNodeWithText("prototype.html").assertExists()
        rule.onNodeWithText("prototype.zip").assertExists()
        rule.onNodeWithText("当前节点内容可用").assertDoesNotExist()
        capture("stage-deliverables")
        rule.onNodeWithTag("delivery-card-$stageId").performClick()
        rule.waitUntil(10_000) { rule.onAllNodesWithTag("delivery-request-text").fetchSemanticsNodes().isNotEmpty() }
        capture("stage-detail")
        rule.onNodeWithTag("delivery-request-expand").performClick()
        rule.onNodeWithTag("delivery-detail-content").performScrollToNode(hasTestTag("delivery-stage-artifact-$stageId-50"))
        rule.onNodeWithText("prototype.html").assertExists()
        rule.onNodeWithTag("delivery-detail-content").performScrollToNode(hasTestTag("delivery-stage-artifact-$stageId-51"))
        rule.onNodeWithText("prototype.zip").assertExists()
        rule.onNodeWithTag("delivery-detail-content").performScrollToNode(hasTestTag("delivery-card-turn-1"))
        rule.onNodeWithTag("delivery-card-turn-1").performClick()
        rule.onNodeWithTag("delivery-change-main.go").assertIsDisplayed()
        rule.onNodeWithTag("delivery-back").performClick(); rule.onNodeWithTag("delivery-detail-content").performScrollToNode(hasTestTag("delivery-card-turn-2")); rule.onNodeWithTag("delivery-card-turn-2").assertExists()
        rule.onNodeWithTag("delivery-back").performClick(); rule.onNodeWithTag("delivery-card-$stageId").assertIsDisplayed()
        rule.onNodeWithTag("delivery-back").performClick(); rule.onNodeWithTag("message-delivery-preview-11").performClick()
        rule.waitUntil(10_000) { rule.onAllNodesWithTag("delivery-change-main.go").fetchSemanticsNodes().isNotEmpty() }
    }

    @Test fun groupKnowledgeCatalogSearchAndExactSourcePreview() {
        java.util.Locale.setDefault(java.util.Locale.SIMPLIFIED_CHINESE)
        val body = "<!doctype html><html><body><h1>Reusable demo</h1><button onclick=\"this.textContent='Done'\">Click</button></body></html>".toByteArray()
        val digest = sha256(body)
        val row = """{"id":"demo-3","channel_id":"g","topic_id":"source","source_topic_title":"设计交付","source_msg_id":11,"request_message_id":10,"stage_id":"stage-demo","kind":"fact","title":"运营工作台 Demo","content":"可复用的工作台交互。包含筛选、导航和任务详情；后续话题直接从该版本迭代。","status":"active","automatic":true,"artifact":{"topic_id":"source","id":9,"message_id":11,"version":3,"name":"workbench.html","kind":"file","mime":"text/html","digest":"$digest","size":${body.size},"source_node":2,"source_only":false,"local_available":true}}"""
        val legacy = """{"id":"legacy","channel_id":"g","topic_id":"other","source_topic_title":"架构决策","source_msg_id":21,"kind":"decision","title":"API 规范","content":"统一接口请求与响应字段","status":"active","automatic":false}"""
        val large = """{"id":"demo-large","channel_id":"g","topic_id":"source","source_topic_title":"设计交付","source_msg_id":12,"kind":"fact","title":"完整资源包","content":"原始 UI 资源，按需从来源节点读取。","status":"active","automatic":true,"artifact":{"topic_id":"source","id":10,"message_id":12,"version":1,"name":"assets.zip","mime":"application/zip","digest":"${"b".repeat(64)}","size":6291456,"source_node":2,"source_only":true,"local_available":false}}"""
        val stage = """{"items":[{"id":"stage-demo","stage_id":"stage-demo","kind":"stage","channel_id":"g","topic_id":"source","request_message_id":10,"message_id":10,"title":"实现工作台","request_text":"请完成工作台 Demo","status":"done"}]}"""
        var vmRef: ChatViewModel? = null
        rule.setContent {
            val context = LocalContext.current; AppAssets.init(context)
            val vm = remember {
                val session = SavedSession("100.64.0.10:8787", "a".repeat(64))
                val sessions = object : SessionStore { override fun save(endpoint: String, token: String, tlsFingerprint: String?) = false; override fun load() = session; override fun clear() = Unit }
                val transport = ChatTransport { _, action, args -> Json.parse(when (action) {
                    "inbox" -> """{"groups":[{"id":"g","kind":"group","name":"产品研发组"}],"topics":{"g":[{"id":"source","title":"设计交付"},{"id":"other","title":"架构决策"}]}}"""
                    "knowledge" -> { require(args["group_id"] == "g" && !args.containsKey("topic_id")); if (args["q"] == "Demo") """{"items":[$row]}""" else """{"items":[$row,$large,$legacy]}""" }
                    "deliverables" -> { require(args["group_id"] == "g" && args["topic_id"] == "source"); if (args["stage_id"] == "stage-demo") """{"items":[]}""" else stage }
                    "deliverable_artifact_blob" -> {
                        require(args["group_id"] == "g" && args["topic_id"] == "source" && args["id"] == 9L && args["version"] == 3 && args["hash"] == digest)
                        """{"hash":"$digest","size":${body.size},"offset":0,"next_offset":${body.size},"done":true,"data":"${java.util.Base64.getEncoder().encodeToString(body)}"}"""
                    }
                    else -> "{}"
                }) }
                val pairing = object : PairingOperations { override fun pairQr(qr: String, proof: PairingProof?): Bridge = error("fixture"); override fun pairLan(endpoint: String, password: String, fingerprint: String, proof: PairingProof?): Bridge = error("fixture") }
                ChatViewModel(context.getSharedPreferences("knowledge_actual_fixture", Context.MODE_PRIVATE), sessions, null, null, null, null, HttpUpdateClient(), transport, pairing, null, kotlinx.coroutines.Dispatchers.Default, null)
            }; vmRef = vm
            CodeBayTheme(ThemeMode.Dark) { Box(Modifier.fillMaxSize().testTag("delivery-fixture-root")) {
                when (vm.state.screen) { Screen.GroupKnowledge -> GroupKnowledgeScreen(vm.state, vm); Screen.Deliverables -> DeliverablesScreen(vm.state, vm); Screen.DeliverableDetail -> DeliverableDetailScreen(vm.state, vm); Screen.DeliverablePreview -> DeliverablePreviewScreen(vm.state, vm); else -> Unit }
            } }
        }
        rule.waitUntil(10_000) { vmRef?.state?.active == true }
        rule.runOnIdle { vmRef!!.knowledgeActions.open("g", "产品研发组", Screen.TopicChat) }
        rule.waitUntil(10_000) { rule.onAllNodesWithTag("knowledge-item-demo-3").fetchSemanticsNodes().isNotEmpty() }
        capture("group-knowledge")
        rule.onNodeWithTag("knowledge-list").performScrollToNode(hasTestTag("knowledge-item-legacy"))
        rule.onNodeWithTag("knowledge-item-legacy").assertIsDisplayed(); capture("group-knowledge-history")
        rule.onNodeWithTag("knowledge-search-input").performTextInput("Demo"); rule.onNodeWithTag("knowledge-search-submit").performClick()
        rule.waitUntil(10_000) { vmRef?.state?.knowledge?.items?.size == 1 }
        rule.onNodeWithTag("knowledge-preview-demo-3").performClick()
        rule.waitUntil(10_000) { rule.onAllNodesWithTag("delivery-html-ready").fetchSemanticsNodes().isNotEmpty() }
        rule.onNodeWithTag("delivery-html-webview").assertIsDisplayed()
        rule.onNodeWithTag("delivery-back").performClick()
        rule.waitUntil(5_000) { rule.onAllNodesWithTag("knowledge-source-demo-3").fetchSemanticsNodes().isNotEmpty() }
        rule.onNodeWithTag("knowledge-source-demo-3").performClick()
        rule.waitUntil(10_000) { rule.onAllNodesWithTag("delivery-request-text").fetchSemanticsNodes().isNotEmpty() }
        rule.onNodeWithTag("delivery-back").performClick()
        rule.onNodeWithTag("screen-group-knowledge").assertExists()
    }

    private fun capture(name: String) {
        val context = InstrumentationRegistry.getInstrumentation().targetContext
        val bitmap = rule.onNodeWithTag("delivery-fixture-root").captureToImage().asAndroidBitmap()
        val dir = File(context.getExternalFilesDir(null), "shots").apply { mkdirs() }
        File(dir, "$name.png").outputStream().use { bitmap.compress(Bitmap.CompressFormat.PNG, 100, it) }
        bitmap.recycle()
    }
}
