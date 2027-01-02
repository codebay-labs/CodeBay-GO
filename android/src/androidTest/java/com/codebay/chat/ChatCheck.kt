package com.codebay.chat

import android.content.Context
import android.graphics.Bitmap
import android.os.Looper
import android.os.NetworkOnMainThreadException
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.test.assertIsSelected
import androidx.compose.ui.test.hasAnyAncestor
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.performTouchInput
import androidx.compose.ui.test.swipe
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onRoot
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.compose.ui.test.performScrollToKey
import androidx.compose.ui.test.performTextInput
import androidx.lifecycle.ViewModelProvider
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import com.codebay.chat.core.ChatViewModel
import com.codebay.chat.core.DraftImage
import com.codebay.chat.core.GroupTab
import com.codebay.chat.core.Loc
import com.codebay.chat.core.Overlay
import com.codebay.chat.core.Screen
import com.codebay.chat.core.ThemeMode
import com.codebay.chat.core.Variant
import com.codebay.chat.ui.decodeQr
import com.google.zxing.BarcodeFormat
import com.google.zxing.qrcode.QRCodeWriter
import org.junit.Assert.assertEquals
import org.junit.Assert.assertThrows
import org.junit.Before
import org.junit.BeforeClass
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.ByteArrayOutputStream
import java.io.File
import java.io.FileOutputStream
import java.io.InputStream
import java.net.HttpURLConnection
import java.net.Proxy
import java.net.URL
import java.net.URLStreamHandler
import java.util.Base64
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicInteger

private object FakeServer {
    const val CODE = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
    const val TOKEN = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
    const val QR = """{"type":"codebay.chat.pair","v":1,"endpoint":"100.64.0.1:8787","code":"$CODE"}"""
    const val LONG_NAME = "跨端协作开发负责人 Alexander Chen"
    const val LONG_HOST = "dev-workstation-01.local"
    const val IMAGE_PNG =
        "iVBORw0KGgoAAAANSUhEUgAAADwAAAB4CAIAAAAhVwZfAAAAhElEQVR42u3OIREAIBAAsE+HRpOJJIRA0wWNJ8W/2t0CLO7oSfq6SUJaWlpaWlpaWlpaWlpaWlpaWlpaWlpaWlpaWlpaWlpaWlpaWlpaWlpauiQ9zkzydksiLS0tLS0tLS0tLS0tLS0tLS0tLS0tLS0tLS0tLS0tLS0tLS0tLS0tLV2S/skqIvd1JVD1AAAAAElFTkSuQmCC"

    @Volatile var longHeader = false
    @Volatile var withImage = false
    @Volatile var holdInbox: CountDownLatch? = null
    @Volatile var holdMessages: CountDownLatch? = null
    @Volatile var holdSend: CountDownLatch? = null
    @Volatile var emptyChat = false
    @Volatile var withLinks = false
    @Volatile var withDisabled = false
    @Volatile var allDisabled = false
    @Volatile var status = 200
    @Volatile var previewId = 1L
    val mainThreadRequests = AtomicInteger(0)
    val inboxFailures = AtomicInteger(0)
    val messagesFailures = AtomicInteger(0)
    @Volatile var sent = ""
    @Volatile var sentImages = 0
    @Volatile var sentReplyTo = 0L
    val sentTexts = java.util.concurrent.CopyOnWriteArrayList<String>()

    private val modelJson = com.codebay.chat.core.Json.stringify("[\"deepseek-official\",\"deepseek-v4.1-flash\"]")
    private val group: String
        get() = if (allDisabled) {
            """{"id":"g","name":"Team","avatar":"group:9","members":[{"id":"m","profile_id":"agent1","name":"Dev","avatar":"portrait:12","handle":"dev","enabled":false}]}"""
        } else if (withDisabled) {
            """{"id":"g","name":"Team","avatar":"group:9","members":[{"id":"m","profile_id":"agent1","name":"Dev","avatar":"portrait:12","handle":"dev","enabled":true},{"id":"m2","profile_id":"agent2","name":"Mac1","avatar":"portrait:14","handle":"local-02","enabled":true,"model":$modelJson},{"id":"m3","profile_id":"agent3","name":"Idle","handle":"idle","enabled":false}]}"""
        } else if (longHeader) {
            """{"id":"g","name":"Team","avatar":"group:9","members":[{"id":"m","profile_id":"agent1","name":"$LONG_NAME","avatar":"portrait:12","handle":"dev","remote":"$LONG_HOST"},{"id":"m2","profile_id":"agent2","name":"Mac1","avatar":"portrait:14","handle":"local-02","model":$modelJson}]}"""
        } else {
            """{"id":"g","name":"Team","avatar":"group:9","members":[{"id":"m","profile_id":"agent1","name":"Dev","avatar":"portrait:12","handle":"dev"},{"id":"m2","profile_id":"agent2","name":"Mac1","avatar":"portrait:14","handle":"local-02","model":$modelJson}]}"""
        }
    private val second: String
        get() = if (allDisabled) {
            """{"id":"g2","name":"Review","members":[{"id":"r1","profile_id":"agent1","name":"Dev","handle":"review","enabled":false}]}"""
        } else {
            """{"id":"g2","name":"Review","members":[{"id":"r1","profile_id":"agent1","name":"Dev","handle":"review","enabled":true}]}"""
        }
    private val dm = """{"id":"d","kind":"dm","members":[{"id":"p","profile_id":"agent1","name":"Dev","avatar":"portrait:12","handle":"dev"}]}"""
    private val toolsJson = """[{"name":"bash","kind":"execute","status":"completed","command":"cd /tmp && ls -la","output":"file-a\nfile-b","started_ms":1000,"ended_ms":2500,"phase_idx":1,"phase":"检查文件"}]"""

    fun reset() {
        longHeader = false
        withImage = false
        holdInbox = null
        holdMessages = null
        holdSend = null
        emptyChat = false
        withLinks = false
        withDisabled = false
        allDisabled = false
        status = 200
        previewId = 1L
        mainThreadRequests.set(0)
        inboxFailures.set(0)
        messagesFailures.set(0)
        sent = ""
        sentImages = 0
        sentReplyTo = 0L
        sentTexts.clear()
    }

    private class Fixture(url: URL) : HttpURLConnection(url) {
        val body = ByteArrayOutputStream()
        override fun usingProxy() = false
        override fun disconnect() {}
        override fun connect() {}
        override fun getResponseCode(): Int {
            if (Looper.myLooper() == Looper.getMainLooper()) {
                mainThreadRequests.incrementAndGet()
                throw NetworkOnMainThreadException()
            }
            if (status != 200) return status
            val op = url.path.removePrefix("/v1/")
            if (op == "direct") return if (getRequestProperty("Authorization") == "Bearer $TOKEN") 404 else 401
            if (op == "inbox" && consume(inboxFailures)) return 503
            if (op == "messages" && requestMethod == "GET" && consume(messagesFailures)) return 503
            return 200
        }
        override fun getHeaderField(name: String) = if (name == "Cache-Control") "no-store" else null
        override fun getOutputStream() = body
        override fun getInputStream(): InputStream {
            val op = url.path.removePrefix("/v1/")
            check(url.host == "100.64.0.1" && url.port == 8787)
            check(getRequestProperty("Authorization") == "Bearer " + if (op == "pair") CODE else TOKEN)
            val payload = body.toString("UTF-8")
            if (op == "inbox") holdInbox?.await(6, TimeUnit.SECONDS)
            if (op == "messages" && requestMethod == "GET") {
                holdMessages?.await(6, TimeUnit.SECONDS)
                if (emptyChat) return """{"messages":[]}""".byteInputStream()
            }
            val result = when (op) {
                "pair" -> {
                    check(payload == "{}" && requestMethod == "POST")
                    """{"token":"$TOKEN"}"""
                }
                "unpair" -> {
                    check(payload == "{}" && requestMethod == "POST")
                    """{"ok":true}"""
                }
                "inbox" -> """{"self_avatar":"portrait:14","groups":[$group,$second],"topics":{"g":[{"id":"a","kind":"feature","is_main":true},{"id":"t0","title":"Feature topic","kind":"feature","status":"open"}]},"previews":{"a":{"id":$previewId,"text":"hello","created_at":1700000000000}}}"""
                "messages" -> if (requestMethod == "POST") {
                    val json = com.codebay.chat.core.Json.parse(payload) as com.codebay.chat.core.JValue.Obj
                    sent = json.string("text")
                    sentImages = (json.get("images") as? com.codebay.chat.core.JValue.Arr)?.items?.size ?: 0
                    sentReplyTo = json.optLong("reply_to", 0L)
                    holdSend?.await(30, TimeUnit.SECONDS)
                    sentTexts.add(sent)
                    """{"ok":true}"""
                } else if (url.query.contains("part=next")) {
                    """{"id":3,"text":"body"}"""
                } else if (url.query.contains("before=3")) {
                    """{"has_more":true,"messages":[{"id":2,"kind":"user","text":"batch","trigger_id":3,"created_at":1700000000000}]}"""
                } else if (url.query.contains("before=2")) {
                    """{"messages":[{"id":1,"kind":"member","sender":"Mac1","sender_id":"m2","text":"older","work_action":"member_assign","dispatch_mode":"assign_review","mentions":["dev"],"created_at":1699999990000}]}"""
                } else if (withLinks) {
                    """{"split":false,"has_more":false,"messages":[
                        {"id":8,"kind":"member","sender":"Other","sender_id":"m","text":"@Dev","created_at":1700000008000},
                        {"id":7,"kind":"member","sender":"Other","sender_id":"m","text":"#2","created_at":1700000007000},
                        {"id":6,"kind":"member","sender":"Other","sender_id":"m","text":"[openmd](README.md)","created_at":1700000006000},
                        {"id":5,"kind":"member","sender":"Other","sender_id":"m","text":"`internal/app/foo.go:3`","created_at":1700000005000},
                        {"id":4,"kind":"member","sender":"Other","sender_id":"m","text":"[openbig](backend/api/big.go#L2-L2)","created_at":1700000004000},
                        {"id":2,"kind":"user","sender":"你","text":"target two","created_at":1699999999000}
                    ]}"""
                } else if (longHeader) {
                    """{"split":true,"has_more":true,"next_part":"next","messages":[{"id":3,"kind":"member","sender":"Other","sender_id":"m","text":"<img src=x>","tools":$toolsJson,"duration_ms":1500,"hop":2,"mentions":["dev"],"context":{"used":100000,"size":128000,"proxy_input":100000,"proxy_output":8900,"compact":"compacted","after_used":85000,"after_size":128000},"created_at":1700000000000}]}"""
                } else if (withImage) {
                    """{"split":true,"has_more":true,"next_part":"next","messages":[{"id":3,"kind":"member","sender":"Other","sender_id":"m","text":"<img src=x>","images":[{"mime_type":"image/png","data":"$IMAGE_PNG"}],"tools":$toolsJson,"duration_ms":1500,"mentions":["dev"],"context":{"used":1200,"size":4000},"created_at":1700000000000}]}"""
                } else if (sentTexts.isNotEmpty()) {
                    val extra = sentTexts.mapIndexed { index, text ->
                        val escaped = text.replace("\\", "\\\\").replace("\"", "\\\"")
                        """{"id":${10 + index},"kind":"user","sender":"你","text":"$escaped","status":"done","created_at":${1700000001000L + index}}"""
                    }.joinToString(",")
                    val separator = if (extra.isEmpty()) "" else ","
                    """{"has_more":false,"messages":[{"id":3,"kind":"member","sender":"Other","sender_id":"m","text":"<img src=x>body","tools":$toolsJson,"duration_ms":1500,"mentions":["dev"],"context":{"used":1200,"size":4000},"created_at":1700000000000}$separator$extra]}"""
                } else {
                    """{"split":true,"has_more":true,"next_part":"next","messages":[{"id":3,"kind":"member","sender":"Other","sender_id":"m","text":"<img src=x>","tools":$toolsJson,"duration_ms":1500,"mentions":["dev"],"context":{"used":1200,"size":4000},"created_at":1700000000000}]}"""
                }
                "file/preview" -> {
                    val params = url.query.orEmpty().split("&").mapNotNull { part ->
                        val idx = part.indexOf('=')
                        if (idx <= 0) null else part.substring(0, idx) to java.net.URLDecoder.decode(part.substring(idx + 1), "UTF-8")
                    }.toMap()
                    val path = params["path"].orEmpty()
                    val offset = params["offset"]?.toIntOrNull() ?: 0
                    val line = params["line"]?.toIntOrNull() ?: 0
                    val endLine = params["end_line"]?.toIntOrNull()?.takeIf { it > 0 } ?: line
                    val safePath = path.replace("\\", "\\\\").replace("\"", "\\\"")
                    when {
                        path.endsWith("big.go") && offset > 0 -> """{"path":"$safePath","name":"big.go","remote":"dev-box","kind":"text","bytes":20,"mod_time":1700000000000,"text":"line six\nline seven","start_line":6,"end_line":7,"total_lines":7,"target_line":$line,"target_end_line":$endLine,"truncated":false,"has_more":false,"next_offset":0}"""
                        path.endsWith("big.go") -> """{"path":"$safePath","name":"big.go","remote":"dev-box","kind":"text","bytes":50,"mod_time":1700000000000,"text":"line one\nline two\nline three\nline four\nline five","start_line":1,"end_line":5,"total_lines":7,"target_line":$line,"target_end_line":$endLine,"truncated":true,"has_more":true,"next_offset":6}"""
                        path.endsWith(".md") -> """{"path":"$safePath","name":"README.md","remote":"","kind":"text","bytes":32,"mod_time":1700000000000,"text":"# Title\n\n[Guide](./helper.go#L2)","start_line":1,"end_line":3,"total_lines":3,"target_line":1,"target_end_line":1,"truncated":false,"has_more":false,"next_offset":0}"""
                        else -> """{"path":"$safePath","name":"${path.substringAfterLast('/')}","remote":"","kind":"text","bytes":40,"mod_time":1700000000000,"text":"line one\nline two\nline three\nline four\nline five","start_line":1,"end_line":5,"total_lines":5,"target_line":$line,"target_end_line":$endLine,"truncated":false,"has_more":false,"next_offset":0}"""
                    }
                }
                "topics" -> if (requestMethod == "POST") {
                    val json = com.codebay.chat.core.Json.parse(payload) as com.codebay.chat.core.JValue.Obj
                    check(json.string("title") == "Test")
                    """{"id":"t","title":"Test","kind":"general","status":"open"}"""
                } else """{"topics":[{"id":"b","is_main":true},{"id":"t0","title":"Feature topic","kind":"feature","status":"open"}]}"""
                "groups" -> """{"groups":[$group,$dm]}"""
                "dm" -> {
                    val json = com.codebay.chat.core.Json.parse(payload) as com.codebay.chat.core.JValue.Obj
                    check(json.string("member_id") == "m")
                    """{"id":"d"}"""
                }
                else -> error("unexpected endpoint")
            }
            return result.byteInputStream()
        }
    }

    private fun consume(counter: AtomicInteger): Boolean {
        while (true) {
            val current = counter.get()
            if (current <= 0) return false
            if (counter.compareAndSet(current, current - 1)) return true
        }
    }

    fun connection(url: URL): HttpURLConnection = Fixture(url)
}

@RunWith(AndroidJUnit4::class)
class ChatCheck {
    @get:Rule
    val rule = createAndroidComposeRule<MainActivity>()

    private val vm: ChatViewModel
        get() = ViewModelProvider(rule.activity)[ChatViewModel::class.java]

    companion object {
        private val installed = AtomicBoolean(false)

        @JvmStatic
        @BeforeClass
        fun installTransport() {
            if (!installed.compareAndSet(false, true)) return
            URL.setURLStreamHandlerFactory { protocol ->
                if (protocol != "http") null else object : URLStreamHandler() {
                    override fun openConnection(url: URL) = FakeServer.connection(url)
                    override fun openConnection(url: URL, proxy: Proxy) = FakeServer.connection(url)
                }
            }
        }
    }

    @Before
    fun setUp() {
        FakeServer.reset()
        rule.runOnIdle {
            KeystoreSessionStore(rule.activity.applicationContext).clear()
            vm.openConnect()
        }
        rule.waitForIdle()
    }

    private fun waitTag(tag: String) {
        try {
            rule.waitUntil(8000) {
                rule.onAllNodesWithTag(tag).fetchSemanticsNodes().isNotEmpty()
            }
        } catch (failure: Throwable) {
            val s = vm.state
            throw AssertionError(
                "waiting $tag; screen=${s.screen} active=${s.active} variant=${s.variant} toast=${s.toast}",
                failure,
            )
        }
    }

    private fun waitText(text: String) {
        try {
            rule.waitUntil(8000) {
                rule.onAllNodesWithText(text, substring = true).fetchSemanticsNodes().isNotEmpty()
            }
        } catch (failure: Throwable) {
            val s = vm.state
            throw AssertionError(
                "waiting text=$text; screen=${s.screen} active=${s.active} variant=${s.variant} " +
                    "drafts=${s.drafts} failedKey=${s.failedKey} sending=${s.sending} toast=${s.toast}",
                failure,
            )
        }
    }

    @Test
    fun dragTabBar() {
        rule.runOnIdle {
            vm.openScan()
            vm.submitQr(FakeServer.QR)
        }
        waitTag("screen-home")
        rule.onNodeWithTag("tab-messages").assertIsSelected()
        rule.onNodeWithTag("tab-bar").performTouchInput {
            swipe(Offset(width / 6f, center.y), center, 350)
        }
        waitTag("screen-contacts")
        rule.onNodeWithTag("tab-contacts").assertIsSelected()
        val lens = rule.onNodeWithTag("tab-lens")
        fun lensCenter() = lens.fetchSemanticsNode().boundsInRoot.center.x
        val start = lensCenter()
        rule.mainClock.autoAdvance = false
        val midway = try {
            rule.onNodeWithTag("tab-me").performClick()
            rule.mainClock.advanceTimeBy(96)
            lensCenter()
        } finally {
            rule.mainClock.autoAdvance = true
        }
        waitTag("screen-me")
        rule.waitForIdle()
        val end = lensCenter()
        check(midway > start && midway < end) { "Lens positions: $start, $midway, $end" }
        rule.onNodeWithTag("tab-me").assertIsSelected()
        rule.onNodeWithTag("tab-bar").performTouchInput {
            swipe(Offset(width * 5f / 6f, center.y), Offset(width / 6f, center.y), 350)
        }
        waitTag("screen-home")
        rule.onNodeWithTag("tab-messages").assertIsSelected()
    }

    @Test
    fun unreadBadgesKeepRoundGeometry() {
        try {
            rule.runOnIdle {
                vm.openScan()
                vm.submitQr(FakeServer.QR)
            }
            waitTag("screen-home")
            waitText("hello")
            FakeServer.previewId = 2L
            rule.runOnIdle { vm.refreshAction() }
            val tags = listOf("unread-badge-conv-g", "unread-badge-tab", "unread-badge-total")
            for (tag in tags) {
                rule.waitUntil(8000) {
                    rule.onAllNodesWithTag(tag, useUnmergedTree = true).fetchSemanticsNodes().isNotEmpty()
                }
            }
            rule.waitForIdle()
            val d = rule.activity.resources.displayMetrics.density
            for (tag in tags) {
                val badge = rule.onNodeWithTag(tag, useUnmergedTree = true).fetchSemanticsNode().boundsInRoot
                check(badge.width >= badge.height - 0.5f) {
                    "$tag stretched vertically: ${badge.width / d}x${badge.height / d}dp"
                }
                check(kotlin.math.abs(badge.width - badge.height) <= 1f) {
                    "$tag not circular: ${badge.width / d}x${badge.height / d}dp"
                }
            }
        } finally {
            FakeServer.previewId = 1L
            FakeServer.reset()
        }
    }

    @Test
    fun initialLoadingAndEmptyChat() {
        val inbox = CountDownLatch(1)
        val chat = CountDownLatch(1)
        val refresh = CountDownLatch(1)
        FakeServer.holdInbox = inbox
        FakeServer.holdMessages = chat
        FakeServer.emptyChat = true
        try {
            rule.runOnIdle {
                vm.openScan()
                vm.submitQr(FakeServer.QR)
            }
            waitTag("loading-messages")
            rule.onAllNodesWithText(Loc.t("没有找到匹配的会话", "No matching chats")).assertCountEquals(0)
            inbox.countDown()
            waitText("hello")
            FakeServer.holdInbox = refresh
            rule.runOnIdle { vm.refreshAction() }
            waitTag("inbox-refresh")
            waitText("hello")
            refresh.countDown()
            rule.waitUntil(5000) { !vm.state.showInboxRefresh }
            rule.onNodeWithTag("conv-group-g").performClick()
            waitTag("loading-messages")
            val empty = Loc.t("还没有消息", "No messages yet")
            rule.onAllNodesWithText(empty).assertCountEquals(0)
            chat.countDown()
            waitText(empty)
            rule.onAllNodesWithTag("loading-messages").assertCountEquals(0)
        } finally {
            inbox.countDown()
            chat.countDown()
            refresh.countDown()
            FakeServer.reset()
        }
    }

    @Test
    fun sentMessageEchoesBeforeServerConfirms() {
        val hold = CountDownLatch(1)
        FakeServer.holdSend = hold
        try {
            rule.runOnIdle {
                vm.openScan()
                vm.submitQr(FakeServer.QR)
            }
            waitTag("screen-home")
            waitText("hello")
            rule.onNodeWithTag("conv-group-g").performClick()
            waitTag("screen-group")
            waitText("batch")
            rule.onNodeWithTag("composer-input").performTextInput("optimistic echo")
            rule.onNodeWithTag("send-btn").performClick()
            waitText("optimistic echo")
            try {
                rule.waitUntil(1500) {
                    vm.state.pendingMessages["group:g"].orEmpty().isNotEmpty()
                }
            } catch (failure: Throwable) {
                val s = vm.state
                throw AssertionError(
                    "pending missing; drafts=${s.drafts} failed=${s.failedKey} toast=${s.toast} " +
                        "sending=${s.sending} pending=${s.pendingMessages} screen=${s.screen} " +
                        "routes=${s.routes.keys} sentTexts=${FakeServer.sentTexts}",
                    failure,
                )
            }
            check(vm.state.drafts["group:g"].isNullOrEmpty())
            waitText(Loc.t("发送中…", "Sending…"))
            hold.countDown()
            rule.waitUntil(8000) {
                FakeServer.sentTexts.contains("optimistic echo") &&
                    vm.state.pendingMessages["group:g"].orEmpty().isEmpty()
            }
            rule.waitUntil(8000) {
                rule.onAllNodesWithText("optimistic echo").fetchSemanticsNodes().isNotEmpty()
            }
            rule.onAllNodesWithText("optimistic echo").assertCountEquals(1)
            rule.onAllNodesWithText(Loc.t("发送中…", "Sending…")).assertCountEquals(0)
        } finally {
            hold.countDown()
            FakeServer.reset()
        }
    }

    @Test
    fun pairedInboxRunsOffMainThread() {
        rule.runOnIdle {
            vm.openScan()
            vm.submitQr(FakeServer.QR)
        }
        rule.waitUntil(8000) { vm.state.inboxLoaded || FakeServer.mainThreadRequests.get() > 0 }
        assertEquals(0, FakeServer.mainThreadRequests.get())
        assertEquals(Variant.Normal, vm.state.variant)
        waitText("hello")
    }

    @Test
    fun initialInboxFailureKeepsLoading() {
        FakeServer.inboxFailures.set(1)
        try {
            rule.runOnIdle {
                vm.openScan()
                vm.submitQr(FakeServer.QR)
            }
            rule.waitUntil(8000) {
                vm.state.screen == Screen.Home && vm.state.variant == Variant.Offline && !vm.state.inboxLoaded
            }
            waitTag("loading-messages")
            waitText(Loc.t("正在重新连接…", "Reconnecting…"))
            val empty = Loc.t("没有找到匹配的会话", "No matching chats")
            rule.onAllNodesWithText(empty).assertCountEquals(0)
            capture("home-reconnecting")
            waitText("hello")
            rule.waitUntil(8000) { vm.state.inboxLoaded && vm.state.variant == Variant.Normal }
            rule.onAllNodesWithTag("loading-messages").assertCountEquals(0)
        } finally {
            FakeServer.inboxFailures.set(0)
            FakeServer.reset()
        }
    }

    @Test
    fun topicLoadShowsSpinnerInsteadOfBlank() {
        val chat = CountDownLatch(1)
        try {
            rule.runOnIdle {
                vm.openScan()
                vm.submitQr(FakeServer.QR)
            }
            waitTag("screen-home")
            waitText("hello")
            FakeServer.holdMessages = chat
            rule.onNodeWithTag("conv-topic-1:g|2:t0").performClick()
            waitTag("screen-topic-chat")
            waitTag("loading-messages")
            val empty = Loc.t("还没有消息", "No messages yet")
            rule.onAllNodesWithText(empty).assertCountEquals(0)
            capture("topic-loading")
            chat.countDown()
            waitText("<img src=x>body")
            rule.waitUntil(5000) {
                rule.onAllNodesWithTag("loading-messages").fetchSemanticsNodes().isEmpty()
            }
        } finally {
            chat.countDown()
            FakeServer.holdMessages = null
            FakeServer.reset()
        }
    }

    @Test
    fun messageFailureShowsReconnectThenRecovers() {
        try {
            rule.runOnIdle {
                vm.openScan()
                vm.submitQr(FakeServer.QR)
            }
            waitTag("screen-home")
            waitText("hello")
            FakeServer.messagesFailures.set(1)
            rule.onNodeWithTag("conv-group-g").performClick()
            waitTag("screen-group")
            rule.waitUntil(8000) { vm.state.variant == Variant.Offline }
            waitTag("loading-messages")
            waitText(Loc.t("连接中断，正在重连…", "Reconnecting…"))
            val empty = Loc.t("还没有消息", "No messages yet")
            rule.onAllNodesWithText(empty).assertCountEquals(0)
            capture("group-reconnecting")
            waitText("<img src=x>body")
            rule.waitUntil(8000) { vm.state.variant == Variant.Normal }
            rule.onAllNodesWithTag("loading-messages").assertCountEquals(0)
        } finally {
            FakeServer.messagesFailures.set(0)
            FakeServer.reset()
        }
    }

    @Test
    fun imagePreviewFillsScreen() {
        FakeServer.withImage = true
        try {
            rule.runOnIdle {
                vm.openScan()
                vm.submitQr(FakeServer.QR)
            }
            waitTag("screen-home")
            waitText("hello")
            rule.onNodeWithTag("conv-group-g").performClick()
            waitTag("screen-group")
            waitText("<img src=x>body")
            rule.onNodeWithTag("message-list").performScrollToKey("m-3")
            rule.onNodeWithTag("msg-image-3-0").performScrollTo().performClick()
            waitTag("image-preview")
            rule.waitUntil(8000) {
                rule.onAllNodesWithTag("image-preview-image", useUnmergedTree = true)
                    .fetchSemanticsNodes().isNotEmpty()
            }
            rule.waitForIdle()
            val metrics = rule.activity.resources.displayMetrics
            val preview = rule.onNodeWithTag("image-preview").fetchSemanticsNode().boundsInRoot
            check(preview.width >= metrics.widthPixels - 1f && preview.height >= metrics.heightPixels - 1f) {
                "image preview not fullscreen: $preview vs ${metrics.widthPixels}x${metrics.heightPixels}"
            }
            val image = rule.onNodeWithTag("image-preview-image", useUnmergedTree = true)
                .fetchSemanticsNode().boundsInRoot
            check(image.width >= metrics.widthPixels - 1f) { "image too small: $image" }
            check(image.height > image.width) { "image aspect ratio not kept: $image" }
            Thread.sleep(300)
            rule.waitForIdle()
            capture("image-preview")
            rule.onNodeWithTag("image-preview").performClick()
            rule.waitForIdle()
            rule.onAllNodesWithTag("image-preview").assertCountEquals(0)
        } finally {
            FakeServer.withImage = false
            FakeServer.reset()
        }
    }

    @Test
    fun topicBackReturnsToOrigin() {
        try {
            rule.runOnIdle {
                vm.openScan()
                vm.submitQr(FakeServer.QR)
            }
            waitTag("screen-home")
            waitText("hello")
            rule.onNodeWithTag("conv-topic-1:g|2:t0").performClick()
            waitTag("screen-topic-chat")
            rule.onNodeWithContentDescription(Loc.t("返回消息", "Back to chats")).performClick()
            waitTag("screen-home")

            rule.onNodeWithTag("conv-group-g").performClick()
            waitTag("screen-group")
            rule.runOnIdle { vm.switchGroupTab(GroupTab.Topics) }
            waitText("Feature topic")
            rule.onNodeWithText("Feature topic").performClick()
            waitTag("screen-topic-chat")
            rule.onNodeWithContentDescription(Loc.t("返回消息", "Back to chats")).performClick()
            waitTag("screen-group")
            rule.runOnIdle {
                check(vm.state.groupTab == GroupTab.Topics) { "expected topics tab, got ${vm.state.groupTab}" }
            }
        } finally {
            FakeServer.reset()
        }
    }


    @Test
    fun disabledMembersHiddenFromMentionsPickerAndGreyedInGroupInfo() {
        FakeServer.withDisabled = true
        try {
            rule.runOnIdle {
                vm.openScan()
                vm.submitQr(FakeServer.QR)
            }
            waitTag("screen-home")
            waitText("hello")
            rule.onNodeWithTag("conv-group-g").performClick()
            waitTag("screen-group")
            waitText("batch")
            if (rule.onAllNodesWithTag("mention-dev").fetchSemanticsNodes().isEmpty()) rule.onNodeWithTag("night-mention-toggle").performClick()
            waitTag("mention-dev")
            val keys = rule.runOnIdle {
                mapOf(
                    "idle" to vm.state.members.values.first { it.handle == "idle" }.key,
                    "dev" to vm.state.members.values.first { it.handle == "dev" }.key,
                )
            }
            rule.onAllNodesWithTag("mention-idle").assertCountEquals(0)
            rule.onAllNodesWithTag("mention-local-02").assertCountEquals(1)
            waitText(Loc.t("2 位成员", "2 members"))
            rule.runOnIdle { vm.openOverlay(Overlay.GroupInfo) }
            rule.waitUntil(8000) {
                rule.onAllNodesWithTag("member-disabled-${keys.getValue("idle")}", useUnmergedTree = true)
                    .fetchSemanticsNodes().isNotEmpty()
            }
            rule.onAllNodesWithText(Loc.t("已停用", "Disabled"), useUnmergedTree = true)
                .fetchSemanticsNodes().also { check(it.isNotEmpty()) { "missing disabled label" } }
            rule.onNodeWithTag("group-member-${keys.getValue("idle")}", useUnmergedTree = true).performClick()
            rule.waitForIdle()
            check(vm.state.screen == Screen.Group) { "disabled member opened chat" }
            rule.runOnIdle { vm.closeOverlay() }
            rule.waitForIdle()
            rule.runOnIdle { vm.openOverlay(Overlay.DmPicker) }
            rule.waitForIdle()
            rule.onAllNodesWithTag("dm-pick-${keys.getValue("idle")}").assertCountEquals(0)
            rule.onAllNodesWithTag("dm-picker-empty").assertCountEquals(0)
            rule.runOnIdle { vm.closeOverlay() }
        } finally {
            FakeServer.reset()
        }
    }

    @Test
    fun allDisabledGroupHidesMentionBarWithHint() {
        FakeServer.allDisabled = true
        try {
            rule.runOnIdle {
                vm.openScan()
                vm.submitQr(FakeServer.QR)
            }
            waitTag("screen-home")
            waitText("hello")
            rule.onNodeWithTag("conv-group-g").performClick()
            waitTag("screen-group")
            waitText("batch")
            waitTag("mention-all-disabled")
            rule.onAllNodesWithTag("mention-dev").assertCountEquals(0)
            rule.onAllNodesWithTag("mention-local-02").assertCountEquals(0)
            rule.runOnIdle { vm.openOverlay(Overlay.DmPicker) }
            waitTag("dm-picker-empty")
            waitText(Loc.t("暂无可私聊的启用成员", "No enabled members yet"))
        } finally {
            FakeServer.reset()
        }
    }

    @Test
    fun messageFileLinksOpenPreviewAndMessageRefJumps() {
        FakeServer.withLinks = true
        try {
            rule.runOnIdle {
                vm.openScan()
                vm.submitQr(FakeServer.QR)
            }
            waitTag("screen-home")
            waitText("hello")
            rule.onNodeWithTag("conv-group-g").performClick()
            waitTag("screen-group")
            waitText("openbig")

            rule.onNodeWithTag("message-list").performScrollToKey("m-4")
            rule.onNodeWithText("openbig").performClick()
            waitTag("screen-file-preview")
            waitTag("preview-line-2")
            waitText("line two")
            rule.waitUntil(8000) { vm.state.preview.dto?.name == "big.go" && !vm.state.preview.loading }
            waitText("dev-box")
            rule.onNodeWithTag("preview-load-more").performScrollTo().performClick()
            waitText("line seven")
            rule.onNodeWithTag("preview-back").performClick()
            waitTag("screen-group")

            rule.onNodeWithTag("message-list").performScrollToKey("m-5")
            rule.onNodeWithText("internal/app/foo.go:3").performClick()
            waitTag("screen-file-preview")
            rule.waitUntil(8000) {
                vm.state.preview.dto?.path == "internal/app/foo.go" && !vm.state.preview.loading
            }
            waitText("foo.go")
            rule.onNodeWithTag("preview-back").performClick()
            waitTag("screen-group")

            rule.onNodeWithTag("message-list").performScrollToKey("m-6")
            rule.onNodeWithText("openmd").performClick()
            waitTag("screen-file-preview")
            waitTag("preview-markdown")
            waitText("Title")
            rule.onNodeWithTag("preview-mode").performClick()
            waitTag("preview-code")
            waitTag("preview-line-1")
            rule.onNodeWithTag("preview-back").performClick()
            waitTag("screen-group")

            rule.onNodeWithTag("message-list").performScrollToKey("m-7")
            rule.onNodeWithText("#2").performClick()
            rule.waitUntil(8000) { vm.state.highlightMessageId == 2L }

            rule.onNodeWithTag("message-list").performScrollToKey("m-8")
            rule.onNode(hasText("@Dev") and hasAnyAncestor(hasTestTag("message-list"))).performClick()
            rule.waitUntil(8000) { vm.state.drafts["group:g"].orEmpty().contains("@Dev") }
        } finally {
            FakeServer.reset()
        }
    }

    private fun capture(name: String) {
        if (InstrumentationRegistry.getArguments().getString("screenshots") != "1") return
        rule.waitForIdle()
        val bitmap = InstrumentationRegistry.getInstrumentation().uiAutomation.takeScreenshot()
        val dir = File(InstrumentationRegistry.getInstrumentation().targetContext.getExternalFilesDir(null), "shots").apply { mkdirs() }
        FileOutputStream(File(dir, "$name.png")).use { out ->
            bitmap.compress(Bitmap.CompressFormat.PNG, 100, out)
        }
        bitmap.recycle()
    }

    @Test
    fun longSenderAndWrappedContext() {
        FakeServer.longHeader = true
        rule.runOnIdle {
            vm.setThemeMode(ThemeMode.Dark)
            vm.openScan()
            vm.submitQr(FakeServer.QR)
        }
        waitTag("screen-home")
        waitText("hello")
        rule.onNodeWithTag("conv-group-g").performClick()
        waitTag("screen-group")
        waitTag("context-badge")
        waitText("<img src=x>body")
        rule.waitForIdle()

        capture("long-name-dark")
        val d = rule.activity.resources.displayMetrics.density
        val root = rule.onRoot().fetchSemanticsNode().boundsInRoot
        val meta = rule.onNodeWithTag("message-meta-3").fetchSemanticsNode().boundsInRoot
        val inMeta = hasAnyAncestor(hasTestTag("message-meta-3"))
        val name = rule.onNode(hasText(FakeServer.LONG_NAME, substring = true) and inMeta).fetchSemanticsNode().boundsInRoot
        val host = rule.onNode(hasText(FakeServer.LONG_HOST, substring = true) and inMeta).fetchSemanticsNode().boundsInRoot
        val badge = rule.onNodeWithTag("context-badge").fetchSemanticsNode().boundsInRoot
        check(meta.height <= 42f * d) { "meta row wrapped: ${meta.height / d}dp name=$name host=$host badge=$badge" }
        check(meta.right <= root.right + 1f) { "meta row clipped: $meta root=$root" }
        check(name.width > 0f && name.right <= host.left + 1f) { "name=$name host=$host" }
        check(host.width <= 46f * d + 2f) { "host chip did not ellipsize: ${host.width / d}dp" }
        check(badge.left >= host.right - 1f) { "badge overlapped host: badge=$badge host=$host" }
        check(badge.right <= root.right + 1f) { "badge clipped: $badge root=$root" }

        rule.onNodeWithTag("context-badge").performClick()
        waitTag("context-details")
        waitText(Loc.t("已自动压缩", "Auto-compacted"))
        waitText(Loc.t("代理实际输入", "Proxy input"))
        rule.waitForIdle()
        val menu = rule.onNodeWithTag("context-details").fetchSemanticsNode().boundsInRoot
        check(menu.width <= 268f * d + 2f) { "menu too wide: ${menu.width / d}dp" }
        check(menu.height > 68f * d) { "menu not multi-line: ${menu.height / d}dp" }
        capture("long-tooltip-dark")
        InstrumentationRegistry.getInstrumentation().sendKeyDownUpSync(android.view.KeyEvent.KEYCODE_BACK)
        rule.waitForIdle()
        rule.onAllNodesWithTag("context-details").assertCountEquals(0)

        rule.runOnIdle { vm.setThemeMode(ThemeMode.Light) }
        rule.waitForIdle()
        capture("long-name-light")
        rule.onNodeWithTag("context-badge").performClick()
        waitTag("context-details")
        rule.waitForIdle()
        capture("long-tooltip-light")
        InstrumentationRegistry.getInstrumentation().sendKeyDownUpSync(android.view.KeyEvent.KEYCODE_BACK)
        rule.waitForIdle()
        rule.onAllNodesWithTag("context-details").assertCountEquals(0)
    }

    @Test
    fun exercise() {
        val qr = FakeServer.QR
        for (invalid in listOf(
            qr.replace("100.64", "127.0"),
            qr.replace("1,", "1,\"v\":1,"),
            qr.replace(FakeServer.CODE, "x"),
        )) {
            assertThrows(IllegalArgumentException::class.java) { Bridge.parseInvite(invalid) }
        }
        val matrix = QRCodeWriter().encode(qr, BarcodeFormat.QR_CODE, 480, 480)
        val frame = ByteArray(512 * 480) { i ->
            if (i % 512 < 480 && matrix[i % 512, i / 512]) 0 else -1
        }
        assertEquals(qr, decodeQr(frame, 512, 480, 480))

        waitTag("screen-connect")
        rule.runOnIdle {
            vm.openScan()
            vm.submitQr(qr)
        }
        waitTag("screen-home")
        waitText("hello")
        val store = KeystoreSessionStore(rule.activity.applicationContext)
        val saved = store.load()
        check(saved?.endpoint == "100.64.0.1:8787" && saved.token == FakeServer.TOKEN)
        val encrypted = rule.activity.getSharedPreferences("session", Context.MODE_PRIVATE)
            .getString("session_v1", null)
        check(encrypted != null && FakeServer.TOKEN !in encrypted && "100.64.0.1" !in encrypted)

        rule.onNodeWithTag("tab-me").performClick()
        waitTag("screen-me")
        waitText("100.64.0.1:8787")
        rule.onNodeWithTag("me-open-appearance").performClick()
        waitTag("theme-system")
        for (mode in listOf(ThemeMode.Dark, ThemeMode.Light, ThemeMode.System)) {
            rule.onNodeWithTag("theme-${mode.key}").performClick()
            rule.waitForIdle()
            assertEquals(mode, vm.state.themeMode)
        }
        InstrumentationRegistry.getInstrumentation().sendKeyDownUpSync(android.view.KeyEvent.KEYCODE_BACK)
        rule.waitForIdle()
        rule.onNodeWithTag("me-open-connection").performScrollTo().performClick()
        waitTag("screen-connection-settings")
        rule.onNodeWithText(Loc.t("重新配对", "Pair again")).performScrollTo().performClick()
        waitText(Loc.t("更换配对电脑？", "Change computer?"))
        rule.onNodeWithTag("dialog-cancel").performClick()
        rule.waitForIdle()
        assertEquals(Overlay.None, vm.state.overlay)
        InstrumentationRegistry.getInstrumentation().sendKeyDownUpSync(android.view.KeyEvent.KEYCODE_BACK)
        rule.waitForIdle()
        waitTag("screen-me")

        rule.onNodeWithTag("tab-messages").performClick()
        waitTag("screen-home")
        rule.onNodeWithTag("conv-group-g").performClick()
        waitTag("screen-group")
        waitText("batch")
        waitText("<img src=x>body")
        waitTag("context-badge")
        rule.onAllNodesWithText("#3", substring = true).assertCountEquals(0)
        rule.onNodeWithTag("context-badge").performClick()
        waitTag("context-details")
        waitText(Loc.t("上下文 ", "Context ") + "30%")
        check(vm.state.toast == null)
        androidx.test.platform.app.InstrumentationRegistry.getInstrumentation().sendKeyDownUpSync(android.view.KeyEvent.KEYCODE_BACK)
        rule.waitForIdle()
        rule.onAllNodesWithTag("context-details").assertCountEquals(0)
        if (rule.onAllNodesWithTag("mention-dev").fetchSemanticsNodes().isEmpty()) rule.onNodeWithTag("night-mention-toggle").performClick()
        waitTag("mention-dev")
        waitTag("mention-local-02")
        waitText("@Mac1")
        // Message timeline is collapsed by default, even with real phase records.
        rule.onAllNodesWithTag("tool-box").assertCountEquals(0)
        rule.onNodeWithTag("tool-toggle").performClick()
        waitTag("tool-box")
        waitText("检查文件")
        waitText("1.5s")
        rule.onNodeWithTag("tool-item-toggle-3-0").performClick()
        waitTag("tool-output")
        waitText("file-b")
        rule.onNodeWithTag("message-list").performScrollToKey("older")
        rule.onNodeWithTag("load-older").performClick()
        waitText("older")
        waitText(Loc.t("派单 · 回复后自动验收", "Assignment · Review on reply"))
        rule.onNodeWithTag("message-list").performScrollToKey("m-2")
        rule.onNodeWithTag("message-bubble-2").performClick()
        waitTag("self-avatar")
        waitText(Loc.t("引用 Dev", "Quoting Dev"))
        rule.onNodeWithTag("mention-dev").performClick()
        rule.waitForIdle()
        rule.onNodeWithTag("message-list").performScrollToKey("m-3")
        rule.onNodeWithTag("message-bubble-3").performClick()
        rule.onNodeWithTag("msg-quote-3").performClick()
        waitTag("quote-bar")
        rule.runOnIdle {
            vm.addDraftImage(DraftImage("image", "image/png", Base64.getEncoder().encodeToString(byteArrayOf(1, 2, 3))))
        }
        waitTag("draft-image-0")
        rule.onNodeWithTag("send-btn").performClick()
        rule.waitUntil(5000) {
            FakeServer.sent == "@Dev" && FakeServer.sentImages == 1 && FakeServer.sentReplyTo == 3L
        }
        rule.waitForIdle()
        check(!vm.state.quotes.containsKey("group:g"))
        check(vm.state.draftImages["group:g"].orEmpty().isEmpty())

        rule.onNodeWithText(Loc.t("话题", "Topic")).performClick()
        waitText(Loc.t("新建话题", "New topic"))
        rule.onNodeWithText(Loc.t("新建话题", "New topic")).performClick()
        waitTag("screen-new-topic")
        rule.onNodeWithTag("topic-input").performTextInput("Test")
        rule.onNodeWithText(Loc.t("创建", "Create")).performClick()
        waitTag("screen-topic-chat")
        waitText("Test")

        rule.runOnIdle { vm.openHome() }
        waitTag("screen-home")
        rule.waitUntil(8000) {
            rule.onAllNodesWithTag("topic-avatar-sparkles", useUnmergedTree = true).fetchSemanticsNodes().isNotEmpty()
        }
        check(vm.state.topics.getValue("g").any { it.title == "Feature topic" && it.kind == "feature" })
        rule.onNodeWithTag("tab-contacts").performClick()
        waitTag("screen-contacts")
        waitText("Mac1")
        waitText("deepseek-official / deepseek-v4.1-flash")
        rule.onNodeWithText("Dev").performClick()
        waitTag("screen-dm-chat")
        FakeServer.status = 503
        rule.onNodeWithTag("composer-input").performTextInput("draft")
        rule.onNodeWithTag("send-btn").performClick()
        waitText(Loc.t("发送失败，草稿已保留", "Send failed. Draft saved."))
        check(vm.state.drafts.values.any { it == "draft" })
        FakeServer.status = 200
        rule.runOnIdle { vm.openHome() }
        waitTag("screen-home")
        rule.onNodeWithTag("tab-me").performClick()
        waitTag("screen-me")
        rule.onNodeWithTag("me-open-connection").performScrollTo().performClick()
        waitTag("screen-connection-settings")
        rule.onNodeWithText(Loc.t("取消配对", "Unpair")).performScrollTo().performClick()
        waitText(Loc.t("取消配对？", "Unpair this phone?"))
        FakeServer.status = 503
        rule.onNodeWithTag("confirm-unpair").performClick()
        waitText(Loc.t("电脑未确认解除", "The computer did not confirm"))
        waitTag("forget-local")
        FakeServer.status = 200
        rule.onNodeWithTag("confirm-unpair").performClick()
        waitTag("screen-connect")
        check(!vm.state.pairedBefore)
        check(store.load() == null)

        FakeServer.reset()
        rule.runOnIdle {
            vm.openScan()
            vm.submitQr(qr)
        }
        waitTag("screen-home")
        waitText("hello")
        rule.onNodeWithTag("conv-group-g").performClick()
        waitTag("screen-group")
        waitText("batch")
        FakeServer.status = 401
        rule.runOnIdle { vm.loadMessages(false, true) }
        waitText(Loc.t("会话已失效，需要重新扫码配对", "Session expired. Pair again."))
        rule.onNodeWithText(Loc.t("重新配对", "Pair again")).performClick()
        waitTag("screen-connect")
        rule.onAllNodesWithTag("screen-connect").assertCountEquals(1)
        check(store.load() == null)

        FakeServer.reset()
        rule.activity.getSharedPreferences("session", Context.MODE_PRIVATE)
            .edit().putString("session_v1", "corrupt").commit()
        check(store.load() == null)
        check(store.save("100.64.0.1:8787", FakeServer.TOKEN))
        val prefs = rule.activity.getSharedPreferences("appearance", Context.MODE_PRIVATE)
        var restored: ChatViewModel? = null
        rule.runOnIdle {
            restored = ChatViewModel(prefs, store)
        }
        rule.waitUntil(8000) {
            val model = restored
            model != null && model.state.screen == Screen.Home && model.state.active &&
                model.state.computer == "100.64.0.1:8787" && model.state.groups.isNotEmpty()
        }
        store.clear()
        check(store.load() == null)
    }
}
