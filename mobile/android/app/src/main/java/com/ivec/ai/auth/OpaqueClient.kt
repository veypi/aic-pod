package com.ivec.ai.auth

import android.annotation.SuppressLint
import android.content.Context
import android.util.Base64
import android.webkit.JavascriptInterface
import android.webkit.WebResourceError
import android.webkit.WebResourceRequest
import android.webkit.WebView
import android.webkit.WebViewClient
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.withContext
import org.json.JSONObject
import java.util.UUID
import java.util.concurrent.ConcurrentHashMap
import kotlin.coroutines.resume
import kotlin.coroutines.resumeWithException

data class OpaqueMessage(val id: String, val message: String)
class OpaqueException(message: String, val code: Int, val status: Int) : Exception(message)

/** 安装包 assets 内的 OPAQUE WASM；WebView 只做本地计算，不请求认证 API。 */
@SuppressLint("SetJavaScriptEnabled")
class OpaqueClient(context: Context) {
    private val webView = WebView(context.applicationContext)
    private val pending = ConcurrentHashMap<String, kotlin.coroutines.Continuation<OpaqueMessage>>()
    private var prepared = false
    private var loaded = false
    private var loadError: Exception? = null
    private val loadWaiters = mutableListOf<kotlin.coroutines.Continuation<Unit>>()

    init {
        webView.settings.javaScriptEnabled = true
        webView.settings.allowFileAccess = true
        webView.settings.domStorageEnabled = true
        webView.addJavascriptInterface(Bridge(), "AicOpaque")
        webView.webViewClient = object : WebViewClient() {
            override fun onPageFinished(view: WebView, url: String) {
                loaded = true
                loadWaiters.forEach { it.resume(Unit) }
                loadWaiters.clear()
            }

            override fun onReceivedError(view: WebView, request: WebResourceRequest, error: WebResourceError) {
                if (!request.isForMainFrame) return
                loadError = AuthException("OPAQUE 页面加载失败：${error.description}")
                loadWaiters.forEach { it.resumeWithException(loadError!!) }
                loadWaiters.clear()
            }
        }
        webView.loadUrl("file:///android_asset/opaque/opaque-bridge.html")
    }

    suspend fun call(method: String, args: List<String>): OpaqueMessage = withContext(Dispatchers.Main) {
        prepare()
        val id = UUID.randomUUID().toString()
        val argsJSON = org.json.JSONArray(args).toString()
        val script = "globalThis.vbaseOpaqueBridge.invoke(${JSONObject.quote(id)}, ${JSONObject.quote(method)}, ${JSONObject.quote(argsJSON)})"
        suspendCancellableCoroutine { continuation ->
            pending[id] = continuation
            webView.evaluateJavascript(script, null)
        }
    }

    private suspend fun prepare() {
        if (prepared) return
        loadError?.let { throw it }
        if (!loaded) {
            suspendCancellableCoroutine<Unit> { continuation -> loadWaiters.add(continuation) }
        }
        loadError?.let { throw it }
        val bytes = webView.context.assets.open("opaque/opaque.wasm").use { it.readBytes() }
        val base64 = Base64.encodeToString(bytes, Base64.NO_WRAP)
        webView.evaluateJavascript("globalThis.vbaseOpaquePrepare(${JSONObject.quote(base64)})", null)
        prepared = true
    }

    fun destroy() {
        webView.destroy()
    }

    private inner class Bridge {
        @JavascriptInterface
        fun complete(id: String, payload: String) {
            val continuation = pending.remove(id) ?: return
            try {
                val root = JSONObject(payload)
                if (root.optBoolean("ok")) {
                    val result = root.getJSONObject("result")
                    continuation.resume(OpaqueMessage(result.optString("id"), result.optString("message")))
                } else {
                    continuation.resumeWithException(OpaqueException(
                        root.optString("error"), root.optInt("code"), root.optInt("status")
                    ))
                }
            } catch (error: Exception) {
                continuation.resumeWithException(error)
            }
        }
    }
}
