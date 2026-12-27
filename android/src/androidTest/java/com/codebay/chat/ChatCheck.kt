package com.codebay.chat

import android.app.Activity
import android.app.Instrumentation
import android.content.Intent
import android.os.Bundle
import android.webkit.WebView
import com.google.zxing.BarcodeFormat
import com.google.zxing.qrcode.QRCodeWriter
import org.json.JSONObject
import java.io.ByteArrayOutputStream
import java.net.*
import java.util.concurrent.CompletableFuture
import java.util.concurrent.TimeUnit

// Exercise the installed WebView and Kotlin bridge without a real account or network.
class ChatCheck : Instrumentation() {
    private lateinit var web: WebView
    private val code = "A".repeat(43)
    private val token = "a".repeat(64)
    @Volatile private var sent = ""
    @Volatile private var status = 200
    private val group = """{"id":"g","name":"Team","avatar":"group:9","members":[{"id":"m","profile_id":"agent1","name":"Dev","avatar":"portrait:12","handle":"dev"}]}"""
    private val second = """{"id":"g2","name":"Review","members":[{"id":"m2","profile_id":"agent1","name":"Dev","handle":"review"}]}"""
    private val dm = """{"id":"d","kind":"dm","members":[{"id":"p","profile_id":"agent1","name":"Dev","avatar":"portrait:12","handle":"dev"}]}"""

    private inner class Fixture(url: URL) : HttpURLConnection(url) {
        val body = ByteArrayOutputStream()
        override fun usingProxy() = false
        override fun disconnect() {}
        override fun connect() {}
        override fun getResponseCode() = status
        override fun getHeaderField(name: String) = if (name == "Cache-Control") "no-store" else null
        override fun getOutputStream() = body
        override fun getInputStream(): java.io.InputStream {
            val op = url.path.removePrefix("/v1/")
            check(url.host == "100.64.0.1" && url.port == 8787)
            check(getRequestProperty("Authorization") == "Bearer " + if (op == "pair") code else token)
            val payload = body.toString("UTF-8")
            val result = when (op) {
                "pair" -> {
                    check(payload == "{}" && requestMethod == "POST")
                    """{"token":"$token"}"""
                }
                "unpair" -> {
                    check(payload == "{}" && requestMethod == "POST")
                    """{"ok":true}"""
                }
                "inbox" -> """{"groups":[$group,$second],"topics":{"g":[{"id":"a","is_main":true}]},"previews":{"a":{"id":1,"text":"hello"}}}"""
                "messages" -> if (requestMethod == "POST") {
                    sent = JSONObject(payload).getString("text")
                    """{"ok":true}"""
                } else if (url.query.contains("part=next")) {
                    """{"id":3,"text":"body"}"""
                } else if (url.query.contains("before=3")) {
                    """{"has_more":true,"messages":[{"id":2,"kind":"user","text":"batch"}]}"""
                } else if (url.query.contains("before=2")) {
                    """{"messages":[{"id":1,"kind":"user","text":"older"}]}"""
                } else {
                    """{"split":true,"has_more":true,"next_part":"next","messages":[{"id":3,"kind":"member","sender":"Other","sender_id":"m","text":"<img src=x>","tool_names":["read"]}]}"""
                }
                "topics" -> if (requestMethod == "POST") {
                    check(JSONObject(payload).getString("title") == "Test")
                    """{"id":"t","title":"Test"}"""
                } else """{"topics":[{"id":"b","is_main":true}]}"""
                "groups" -> """{"groups":[$group,$dm]}"""
                "dm" -> {
                    check(JSONObject(payload).getString("member_id") == "m")
                    """{"id":"d"}"""
                }
                else -> error("unexpected endpoint")
            }
            return result.byteInputStream()
        }
    }

    private fun eval(script: String): String {
        val result = CompletableFuture<String>()
        runOnMainSync { web.evaluateJavascript(script) { result.complete(it) } }
        return result.get(4, TimeUnit.SECONDS)
    }

    private fun await(condition: String) {
        val deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(10)
        while (eval("Boolean($condition)") != "true") {
            check(System.nanoTime() < deadline) { "Timed out waiting for $condition" }
            Thread.sleep(80)
        }
    }

    private fun click(selector: String) {
        val element = "document.querySelector('$selector')"
        await(element)
        eval("$element.click()")
    }

    override fun onCreate(arguments: Bundle?) {
        super.onCreate(arguments)
        start()
    }

    override fun onStart() {
        val result = runCatching { exercise() }
        finish(if (result.isSuccess) Activity.RESULT_OK else Activity.RESULT_CANCELED, Bundle().apply {
            putString("stream", result.exceptionOrNull()?.stackTraceToString() ?: "ChatCheck passed")
        })
    }

    private fun exercise() {
        URL.setURLStreamHandlerFactory { protocol ->
            if (protocol != "http") null else object : URLStreamHandler() {
                override fun openConnection(url: URL) = Fixture(url)
                override fun openConnection(url: URL, proxy: Proxy) = Fixture(url)
            }
        }
        val activity = startActivitySync(Intent(targetContext, MainActivity::class.java)
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)) as MainActivity
        web = MainActivity::class.java.getDeclaredField("web").apply { isAccessible = true }.get(activity) as WebView
        await("document.querySelector('.welcome')")
        val qr = """{"type":"codebay.chat.pair","v":1,"endpoint":"100.64.0.1:8787","code":"$code"}"""
        for (invalid in listOf(qr.replace("100.64", "127.0"), qr.replace("1,", "1,\"v\":1,"), qr.replace(code, "x"))) {
            check(runCatching { Bridge.pair(invalid) }.isFailure)
        }
        val matrix = QRCodeWriter().encode(qr, BarcodeFormat.QR_CODE, 480, 480)
        val frame = ByteArray(512 * 480) { i ->
            if (i % 512 < 480 && matrix[i % 512, i / 512]) 0 else -1
        }
        val decoded = decodeQr(frame, 512, 480, 480)
        check(decoded == qr)
        runOnMainSync {
            MainActivity::class.java.getDeclaredMethod("pair", String::class.java)
                .apply { isAccessible = true }.invoke(activity, decoded)
        }
        await("document.querySelector('.conv-preview')?.innerText==='hello'")
        await("document.querySelector('.conv-avatar .desktop-avatar svg')")
        check(eval("""(() => {
            const probe=document.createElement('div');
            probe.innerHTML=fmt('- **分支**：`feature/demo`\n- **状态**：完成\n\n```js\n@dev\n```\n\n<img src=x>\n\n|A|B|\n|-|-|\n|1|2|');
            return probe.querySelectorAll('li strong').length===2 && probe.querySelector('li code').textContent==='feature/demo'
                && !!probe.querySelector('pre code') && !probe.querySelector('pre .mention,img') && !!probe.querySelector('table');
        })()""") == "true")
        click("[data-nav=me]")
        await("document.body.innerText.includes('100.64.0.1:8787')")
        click("[data-action=open-confirm]")
        click(".dialog [data-action=close-overlay]")
        await("state.active && !state.overlay")
        for (mode in listOf("dark", "light", "system")) {
            click("[data-mode=$mode]")
            await("Native.themeMode()==='$mode' && document.querySelector('[data-mode=$mode]').getAttribute('aria-pressed')==='true'")
            if (mode != "system") await("document.querySelector('.theme-$mode')")
        }
        click("[data-nav=home]")
        click(".conv-item")
        await("document.body.innerText.includes('batch') && document.body.innerText.includes('<img src=x>body')")
        await("document.querySelector('.msg-other .portrait')")
        click(".tool-toggle")
        await("document.querySelector('.tool-box.open') && !document.querySelector('img')")
        click(".more")
        await("document.body.innerText.includes('older')")
        click(".mention-chip")
        click(".send-btn")
        await("!document.querySelector('.composer-input').innerText.trim()")
        check(sent == "@dev")
        click("[data-tab=topics]")
        click(".new-topic")
        eval("document.querySelector('#topic-input').value='Test'")
        eval("createTopic()")
        await("document.querySelector('.screen-topic-chat')")
        eval("goBack();goBack()")
        click("[data-nav=contacts]")
        await("document.querySelectorAll('[data-nav=dm-chat]').length===1")
        click("[data-nav=dm-chat]")
        await("document.querySelector('.screen-dm-chat')")
        await("state.memberList.length===1 && state.memberList[0].dm==='d'")
        status = 503
        eval("document.querySelector('.composer-input').innerText='draft';sendMessage()")
        await("document.querySelector('.send-error') && document.querySelector('.composer-input').innerText==='draft'")
        eval("goBack()")
        click("[data-nav=me]")
        click("[data-action=open-confirm]")
        click(".dialog [data-action=confirm-disconnect]")
        await("state.unpairFailed && state.active")
        status=200
        click(".dialog [data-action=confirm-disconnect]")
        await("document.querySelector('.welcome') && !Native.pairedBefore()")
        runOnMainSync {
            MainActivity::class.java.getDeclaredMethod("pair", String::class.java)
                .apply { isAccessible = true }.invoke(activity, decoded)
        }
        click(".conv-item")
        await("document.querySelector('.msg-other') && !state.pages[currentChatKey()].busy")
        status = 401
        eval("loadMessages()")
        await("document.querySelector('.banner-danger')")
        click(".banner-action")
        await("document.querySelector('.welcome')")
    }
}
