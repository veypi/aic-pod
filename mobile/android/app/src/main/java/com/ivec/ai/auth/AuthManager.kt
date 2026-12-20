package com.ivec.ai.auth

import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import org.json.JSONObject
import android.os.Build
import java.net.HttpURLConnection
import java.net.URL

/** 壳侧认证错误。 */
class AuthException(message: String, val status: Int = 0) : Exception(message)

/**
 * 原生认证管理器：壳是登录态的唯一所有者。
 *
 * 持有 access / refresh token（Keystore 加密存储），统一执行登录、刷新、登出与注销；
 * WebView 里的 cookie 只是网页请求需要的镜像。刷新只有一个执行者（互斥 + 过期判断）。
 */
class AuthManager(
    private var server: String,
    private val store: CredentialStore,
    private val opaque: OpaqueClient
) {
    /** 登录态变化回调（桥发 auth.changed）。 */
    var onStateChanged: ((AuthState) -> Unit)? = null
    /** 会话 cookie 变化回调（同步给 WebView）。 */
    var onCookiesChanged: ((List<Pair<String, String>>) -> Unit)? = null

    var state: AuthState = AuthState(false, null, 0)
        private set

    private var credentials: AuthCredentials? = null
    private val refreshMutex = Mutex()

    val isSignedIn: Boolean get() = state.signedIn

    /** 切换平台地址：档案按服务器隔离。 */
    fun switchServer(next: String) {
        if (next == server) return
        server = next
        credentials = null
        publish(AuthState(false, null, 0))
        publishCookies(emptyList())
        restore()
    }

    /** 冷启动恢复：从加密档案读回凭据。 */
    fun restore() {
        val host = host()
        val archive = store.load(host) ?: return
        val account = archive.accounts[archive.currentUid] ?: return
        credentials = account.credentials
        publish(AuthState(true, account.credentials.user, account.credentials.expiresAtMillis))
        publishCookies(cookiesFor(account.credentials))
    }

    suspend fun login(username: String, password: String) {
        val first = opaque.call("loginInit", listOf(password))
        val begin = beginOPAQUE(
            "/vb/api/auth/password/login/begin",
            JSONObject().put("username", username).put("message", first.message)
        )
        val final = opaque.call("loginFinish", listOf(first.id, begin.message))
        val result = request(
            "/vb/api/auth/password/login/finish", "POST",
            JSONObject().put("ceremony_id", begin.ceremonyID).put("message", final.message),
            emptyMap()
        )
        acceptAuthentication(result)
    }

    suspend fun loginCode(type: String, target: String, code: String) {
        authenticate("/vb/api/auth/login/code", JSONObject().put("type", type).put("target", target).put("code", code))
    }

    suspend fun register(input: JSONObject) {
        val password = input.getString("password")
        val first = opaque.call("registrationInit", listOf(password))
        val body = JSONObject()
        for (key in input.keys()) {
            if (key != "password") body.put(key, input.get(key))
        }
        body.put("message", first.message)
        val begin = beginOPAQUE("/vb/api/auth/password/register/begin", body)
        val final = opaque.call("registrationFinalize", listOf(first.id, begin.message))
        val result = request(
            "/vb/api/auth/password/register/finish", "POST",
            JSONObject().put("ceremony_id", begin.ceremonyID).put("message", final.message),
            emptyMap()
        )
        acceptAuthentication(result)
    }

    /** 统一刷新：并发调用共享同一次请求（互斥 + 过期判断）。 */
    suspend fun refresh(): AuthState = refreshMutex.withLock {
        val current = credentials ?: throw AuthException("未登录", 401)
        if (current.expiresAtMillis > System.currentTimeMillis() + 30_000) return@withLock state
        val result = request(
            path = "/vb/api/auth/refresh",
            method = "POST",
            body = JSONObject(),
            headers = mapOf("Cookie" to "${current.refreshCookieName}=${current.refreshToken}")
        )
        val next = credentialsFrom(result)
        if (next.user.id != current.user.id) {
            clearLocal()
            throw AuthException("刷新后账户发生变化，已停止连接", 401)
        }
        val archive = store.load(host()) ?: CredentialStore.Archive("", emptyMap())
        store.save(host(), archive.copy(currentUid = next.user.id, accounts = archive.accounts + (next.user.id to CredentialStore.Account(next))))
        credentials = next
        publish(AuthState(true, next.user, next.expiresAtMillis))
        publishCookies(cookiesFor(next))
        state
    }

    /** 供后续 Host 接入使用的最新 access token。 */
    suspend fun accessToken(): String {
        val current = credentials ?: throw AuthException("未登录", 401)
        if (current.expiresAtMillis <= System.currentTimeMillis() + 30_000) refresh()
        return credentials?.accessToken ?: current.accessToken
    }

    /** 登出：先吊销服务端会话，再清本机凭据与 cookie。 */
    suspend fun signOut() {
        credentials?.let { current ->
            try {
                request(
                    path = "/vb/api/auth/logout",
                    method = "POST",
                    body = JSONObject(),
                    headers = mapOf("Authorization" to "Bearer ${current.accessToken}")
                )
            } catch (_: Exception) {
                // 服务端不可达时也要清本机登录态。
            }
        }
        clearLocal()
    }

    /** 注销账号：服务端删除账号，本机凭据一并清掉。 */
    suspend fun deleteAccount(codeType: String? = null, code: String? = null) {
        val current = credentials ?: throw AuthException("未登录", 401)
        val proof = JSONObject()
        if (!codeType.isNullOrEmpty()) proof.put("code_type", codeType)
        if (!code.isNullOrEmpty()) proof.put("code", code)
        request(
            path = "/vb/api/auth/account",
            method = "DELETE",
            body = if (proof.length() == 0) null else proof,
            headers = mapOf("Authorization" to "Bearer ${current.accessToken}")
        )
        clearLocal()
    }

    // MARK: - 内部

    private data class OpaqueBegin(val ceremonyID: String, val message: String)

    private suspend fun beginOPAQUE(path: String, body: JSONObject): OpaqueBegin {
        applyClientParams(body)
        val result = request(path, "POST", body, emptyMap())
        val payload = JSONObject(result.body)
        val ceremonyID = payload.optString("ceremony_id")
        val message = payload.optString("message")
        if (ceremonyID.isEmpty() || message.isEmpty()) throw AuthException("服务返回了无法识别的 OPAQUE 响应")
        return OpaqueBegin(ceremonyID, message)
    }

    private suspend fun authenticate(path: String, body: JSONObject) {
        applyClientParams(body)
        val result = request(path, "POST", body, emptyMap())
        acceptAuthentication(result)
    }

    private fun acceptAuthentication(result: HttpResult) {
        val next = credentialsFrom(result)
        val archive = store.load(host()) ?: CredentialStore.Archive("", emptyMap())
        val accounts = archive.accounts.toMutableMap()
        if (archive.currentUid.isNotEmpty() && archive.currentUid != next.user.id) {
            accounts.remove(archive.currentUid)
        }
        accounts[next.user.id] = CredentialStore.Account(next)
        store.save(host(), CredentialStore.Archive(next.user.id, accounts))
        credentials = next
        publish(AuthState(true, next.user, next.expiresAtMillis))
        publishCookies(cookiesFor(next))
    }

    private fun clearLocal() {
        val archive = store.load(host())
        if (archive != null && archive.currentUid.isNotEmpty()) {
            val accounts = archive.accounts.toMutableMap()
            accounts.remove(archive.currentUid)
            store.save(host(), CredentialStore.Archive("", accounts))
        }
        credentials = null
        publish(AuthState(false, null, 0))
        publishCookies(emptyList())
    }

    private fun publish(next: AuthState) {
        state = next
        onStateChanged?.invoke(next)
    }

    private fun publishCookies(cookies: List<Pair<String, String>>) {
        onCookiesChanged?.invoke(cookies)
    }

    /** 凭据对应的 cookie（access + refresh + 会话到期提示）。 */
    private fun cookiesFor(credentials: AuthCredentials): List<Pair<String, String>> = listOf(
        credentials.accessCookieName to credentials.accessToken,
        credentials.refreshCookieName to credentials.refreshToken,
        // 网页端用非 HttpOnly 的 vb_expires 判断「有没有会话、是否已到期」（零请求短路）：
        // 优先原样转发登录/刷新响应里的那条 cookie；冷启动的旧档案没有它，才按 access exp 构造。
        (credentials.sessionExpiryCookie?.let { it.name to it.value }
            ?: ("vb_expires" to (credentials.expiresAtMillis / 1000).toString()))
    )

    private fun host(): String = URL(server).host

    /**
     * 登录来源声明：client_id 每安装实例唯一（偏好文件持久化），
     * 服务端按 (用户, client_id) 复用同一行会话凭据；写死成常量会让一台设备
     * 登录顶掉另一台（旧 access / refresh token 立即失效）。
     * client_name / client_type / client_os 只是自报，服务端不做枚举校验。
     */
    private fun applyClientParams(body: JSONObject) {
        val model = (Build.MANUFACTURER + " " + Build.MODEL).trim()
        body.put("client_id", store.installId())
        body.put("client_name", if (model.isEmpty()) "Android" else model)
        body.put("client_type", "app")
        body.put("client_os", "Android " + Build.VERSION.RELEASE)
    }

    /** 从登录 / 刷新响应里取凭据：只认 HttpOnly 的 access + refresh cookie。 */
    private fun credentialsFrom(result: HttpResult): AuthCredentials {
        val access = result.cookies.firstOrNull { it.name.lowercase().endsWith("access") }
            ?: result.cookies.firstOrNull { JWT.type(it.value) == "access" }
        val refresh = result.cookies.firstOrNull { it.name.lowercase().endsWith("refresh") }
            ?: result.cookies.firstOrNull { JWT.type(it.value) == "refresh" }
        if (access == null || refresh == null || !access.httpOnly || !refresh.httpOnly ||
            access.value.isEmpty() || refresh.value.isEmpty()
        ) {
            throw AuthException("登录响应缺少 HttpOnly 会话凭证")
        }
        val payload = JWT.payload(access.value)
        if (payload?.optString("type") != "access") {
            throw AuthException("登录响应不是动态 Web access token")
        }
        val uid = JWT.uid(access.value) ?: throw AuthException("登录响应不是动态 Web access token")
        val refreshPayload = JWT.payload(refresh.value)
        if (refreshPayload?.optString("type") != "refresh" || JWT.uid(refresh.value) != uid) {
            throw AuthException("登录响应的 refresh token 与用户身份不一致")
        }
        val body = try { JSONObject(result.body) } catch (_: Exception) { JSONObject() }
        val info = body.optJSONObject("user") ?: JSONObject()
        if (info.has("id") && info.getString("id") != uid) {
            throw AuthException("登录用户与访问凭证不一致")
        }
        val user = AuthUser(
            id = uid,
            username = info.optString("username").ifEmpty { null },
            nickname = info.optString("nickname").ifEmpty { null }
        )
        val expiresIn = body.optLong("expires_in", 900L) * 1000L
        return AuthCredentials(
            accessToken = access.value,
            refreshToken = refresh.value,
            accessCookieName = access.name,
            refreshCookieName = refresh.name,
            user = user,
            expiresAtMillis = JWT.expiresAt(access.value, System.currentTimeMillis() + expiresIn),
            sessionExpiryCookie = result.cookies.firstOrNull { it.name == "vb_expires" }
        )
    }

    private suspend fun request(
        path: String,
        method: String,
        body: JSONObject?,
        headers: Map<String, String>
    ): HttpResult = withContext(Dispatchers.IO) {
        val url = URL(server.trimEnd('/') + "/" + path.trimStart('/'))
        val connection = url.openConnection() as HttpURLConnection
        try {
            connection.requestMethod = method
            connection.instanceFollowRedirects = false
            connection.connectTimeout = 20_000
            connection.readTimeout = 20_000
            connection.setRequestProperty("Accept", "application/json")
            headers.forEach { (key, value) ->
                if (!key.equals("Origin", ignoreCase = true)) connection.setRequestProperty(key, value)
            }
            // 平台对带 Cookie 的写操作（refresh）强制同源：Origin 必须与请求目标一致。
            // 主机按 Host 请求头的规则省略默认端口，调用方不能覆盖这个头。
            connection.setRequestProperty("Origin", originOf(url))
            if (body != null) {
                connection.doOutput = true
                connection.setRequestProperty("Content-Type", "application/json")
                connection.outputStream.use { it.write(body.toString().toByteArray()) }
            }
            val status = connection.responseCode
            val stream = if (status in 200..299) connection.inputStream else connection.errorStream
            val text = stream?.bufferedReader()?.use { it.readText() } ?: ""
            val cookies = connection.headerFields
                .filterKeys { it != null && it.equals("Set-Cookie", ignoreCase = true) }
                .flatMap { it.value }
                .flatMap { SetCookie.split(it) }
                .mapNotNull { SetCookie.parse(it) }
            if (status !in 200..299) {
                val message = try {
                    JSONObject(text).optString("message")
                } catch (_: Exception) {
                    ""
                }
                throw AuthException(if (message.isEmpty()) "服务返回 $status" else message, status)
            }
            HttpResult(status, text, cookies)
        } finally {
            connection.disconnect()
        }
    }

    private data class HttpResult(val status: Int, val body: String, val cookies: List<ParsedCookie>)

    /** 请求 URL 对应的 origin：协议 + 主机 + 非默认端口。 */
    private fun originOf(url: URL): String {
        val port = url.port
        val explicit = port != -1 && !((url.protocol == "http" && port == 80) || (url.protocol == "https" && port == 443))
        return "${url.protocol}://${url.host}" + if (explicit) ":$port" else ""
    }
}
