// 平台页的 App 能力桥（window.aicHost v1）与桌面管理面（window.aicDesktop），
// 由 MyGo 在页面脚本之前注入；能力表与偏好快照由 Go 侧填入。
(() => {
  // 等价浏览器恢复旧标签：在页面 Profile 脚本读取 sessionStorage 之前还原本标签工作副本。
  // 只在初次加载目标地址、且该 origin 尚无 sessionStorage 时写入一次；随后由标签自身接管。
  const tabSession = __TAB_SESSION__
  if (window.top === window && !window.__aicTabSessionRestored) {
    window.__aicTabSessionRestored = true
    try {
      if (tabSession && tabSession.url && tabSession.session &&
          location.pathname + location.search + location.hash === tabSession.url &&
          !sessionStorage.getItem("aic.profile.session")) {
        sessionStorage.setItem("aic.profile.session", tabSession.session)
      }
    } catch (_) {}
  }
  // 标签会话变化监听（只做一次）：history 路由、Profile 工作副本写入、页面离开时回报原生层。
  if (window.top === window && !window.__aicTabSessionHooks) {
    window.__aicTabSessionHooks = true
    let tabTimer = null
    const reportTab = () => {
      tabTimer = null
      try {
        const payload = {
          url: location.pathname + location.search + location.hash,
          session: sessionStorage.getItem("aic.profile.session") || "",
        }
        mygo.call("Host.Call", "tab_session_save", payload).catch(err => console.warn("tab session save failed", err))
      } catch (_) {}
    }
    const scheduleTabReport = () => {
      try {
        if (tabTimer !== null) clearTimeout(tabTimer)
        tabTimer = setTimeout(reportTab, 150)
      } catch (_) {}
    }
    try {
      const pushState = history.pushState
      const replaceState = history.replaceState
      history.pushState = function () {
        const r = pushState.apply(this, arguments)
        scheduleTabReport()
        return r
      }
      history.replaceState = function () {
        const r = replaceState.apply(this, arguments)
        scheduleTabReport()
        return r
      }
      window.addEventListener("popstate", scheduleTabReport)
      window.addEventListener("hashchange", scheduleTabReport)
      window.addEventListener("pagehide", reportTab)
      const setItem = Storage.prototype.setItem
      const removeItem = Storage.prototype.removeItem
      Storage.prototype.setItem = function (key, value) {
        const r = setItem.apply(this, arguments)
        if (this === window.sessionStorage && String(key) === "aic.profile.session") scheduleTabReport()
        return r
      }
      Storage.prototype.removeItem = function (key) {
        const r = removeItem.apply(this, arguments)
        if (this === window.sessionStorage && String(key) === "aic.profile.session") scheduleTabReport()
        return r
      }
      scheduleTabReport() // 首文档也落一次地址，覆盖不经 SPA history 的整页加载
    } catch (_) {}
  }
  if (window.aicHost) return
  const listeners = new Map()
  const dispatch = (event, payload) => {
    const handlers = listeners.get(event)
    if (handlers) for (const handler of [...handlers]) handler(payload)
  }
  window.aicHost = {
    version: 1,
    platform: "desktop",
    host_id: __HOST_ID__,
    capabilities: __CAPABILITIES__,
    preferences: __PREFERENCES__,
    call: (method, params) => mygo.call("Host.Call", method, params === undefined ? null : params),
    nearby: {
      scan: timeout => mygo.call("Host.Call", "nearby_scan", { timeout: timeout || 5 }),
      configure: params => mygo.call("Host.Call", "nearby_configure", params || {}),
      detach: hostID => mygo.call("Host.Call", "nearby_detach", { host_id: hostID }),
    },
    on: (event, handler) => {
      if (typeof handler !== "function") throw new TypeError("handler must be a function")
      let handlers = listeners.get(event)
      if (!handlers) {
        handlers = new Set()
        listeners.set(event, handlers)
      }
      handlers.add(handler)
      return () => {
        handlers.delete(handler)
        if (!handlers.size) listeners.delete(event)
      }
    },
    off: (event, handler) => {
      const handlers = listeners.get(event)
      if (!handlers) return
      handlers.delete(handler)
      if (!handlers.size) listeners.delete(event)
    },
  }
  try {
    // 设备偏好变更：Go 侧广播，页面侧 attachClientPrefs 据此跟随。
    mygo.on("theme.changed", payload => dispatch("theme.changed", payload))
    mygo.on("locale.changed", payload => dispatch("locale.changed", payload))
    mygo.on("host.stream", payload => dispatch("host.stream", payload))
    mygo.on("host.notify", payload => dispatch("host.notify", payload))
    // Windows 菜单加速键（AcceleratorKeyPressed）截住 Alt 组合键后推回标准 KeyboardEvent，交给 os.html 现有 keymap。
    mygo.on("desktop.nativekey", ev => {
      try {
        document.dispatchEvent(new KeyboardEvent(ev.type, {
          key: ev.key || "", code: ev.code || "",
          altKey: !!ev.altKey, ctrlKey: !!ev.ctrlKey, shiftKey: !!ev.shiftKey, metaKey: !!ev.metaKey,
          bubbles: true, cancelable: true,
        }))
      } catch (_) {}
    })
    // 同步当前 OS keymap（含用户自定义 leader / 绑定）到原生加速键表。
    const DEFAULT_KEYMAP = { leader: ["alt"], bindings: { space: "launcher", f: "max_window", r: "reload_page", w: "close_window" } }
    const syncNativeKeymap = () => {
      try {
        let km = null
        try { km = JSON.parse(localStorage.getItem("aic-keymap-v2") || "null") } catch (_) {}
        if (!km || !Array.isArray(km.leader) || !km.leader.length || !km.bindings || typeof km.bindings !== "object") {
          km = DEFAULT_KEYMAP
        }
        mygo.call("Desktop.Shortcuts", "set", km).catch(() => {})
      } catch (_) {}
    }
    syncNativeKeymap()
    document.addEventListener("DOMContentLoaded", syncNativeKeymap, { once: true })
    window.addEventListener("aic:keymap-changed", syncNativeKeymap)
    window.addEventListener("storage", e => { if (e.key === "aic-keymap-v2") syncNativeKeymap() })
  } catch (_) {
    /* 桥不可用：页面按纯 Web 降级 */
  }
  window.aicDesktop = {
    isDesktop: true,
    sessionAuth: true,
    minimise: () => mygo.call("Desktop.Window", "minimise"),
    maximise: () => mygo.call("Desktop.Window", "maximise"),
    close: () => mygo.call("Desktop.Window", "close"),
    fullscreen: () => mygo.call("Desktop.Window", "fullscreen"),
    restore: () => mygo.call("Desktop.Window", "restore"),
    // 平台页原生截图（AI page screenshot；Go 侧只截平台主窗口）
    screenshot: () => mygo.call("Desktop.Screenshot"),
    openExternal: url => mygo.call("Host.Call", "external_open", { url }),
    getConfig: () => mygo.call("Desktop.Local", "get_config", null),
    setConfig: config => mygo.call("Desktop.Local", "set_config", config),
    getStatus: () => mygo.call("Desktop.Local", "get_status", null),
    getLog: () => mygo.call("Desktop.Local", "get_log", null),
    start: () => mygo.call("Desktop.Local", "start", null),
    stop: () => mygo.call("Desktop.Local", "stop", null),
  }
  // 平台页的桌面工具栏用 Chromium 的 -webkit-app-region 声明拖动区，MyGo 认 --app-region。
  // 它的选择器按 body.desktop 写就，但组件挂载后的根其实是 div.dock-body.desktop，
  // 所以这里按 class 匹配，并把同一套「不拖」选择器镜像过来；
  // 拖动区在 Chromium 里天然不可选，MyGo 靠 preventDefault，文字区再显式关掉选择。
  const DRAG_CSS = [
    ".desktop{--app-region:drag;user-select:none;-webkit-user-select:none}",
    ".desktop button,.desktop a,.desktop .no-drag,.desktop os-launcher,.desktop v-theme,.desktop v-lang,.desktop layout-ico," +
      ".desktop .nav-scroll .grp,.desktop ai-chat-sessions,.desktop .launcher-row,.desktop .pref-row,.desktop .brand-home" +
      "{--app-region:no-drag;user-select:text;-webkit-user-select:text}",
    ".desktop .desktop-drag{--app-region:drag;user-select:none;-webkit-user-select:none}",
  ].join("")
  // 预加载脚本跑在文档最早期（documentElement 可能还不存在），等 DOM 就绪再插。
  const addDragRegion = () => {
    try {
      const style = document.createElement("style")
      style.setAttribute("data-aic-drag", "")
      style.textContent = DRAG_CSS
      ;(document.head || document.documentElement).appendChild(style)
    } catch (_) {
      /* 插不进去只是不能拖动，不影响功能 */
    }
  }
  if (document.documentElement) addDragRegion()
  else document.addEventListener("DOMContentLoaded", addDragRegion, { once: true })
  // 就绪自检：确认 Go 侧可达（页面被信任、mygo.call 可用）；失败不影响页面。
  try {
    mygo.call("Host.Call", "app_info", null).catch(() => {})
  } catch (_) {
    /* 同上 */
  }
})()
