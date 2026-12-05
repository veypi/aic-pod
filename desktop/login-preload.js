// 原生登录页专用桥。只在 app://aic/login.html 暴露，平台工作区无法调用。
const { contextBridge, ipcRenderer } = require('electron')

if (location.protocol === 'app:' && location.hostname === 'aic' && location.pathname === '/login.html') {
  const api = {
    call: (method, params) => ipcRenderer.invoke('native:auth', method, params === undefined ? null : params),
    onSync: handler => {
      if (typeof handler !== 'function') throw new TypeError('handler must be a function')
      const listener = () => handler()
      ipcRenderer.on('native:auth:sync', listener)
      return () => ipcRenderer.removeListener('native:auth:sync', listener)
    },
    // 自绘窗口按钮（登录窗无系统标题栏）：主进程只认 minimise / close。
    windowAction: action => ipcRenderer.invoke('native:window', String(action || '')),
    // 偏好变化（主题 / 界面语言）：主进程下发新文案，登录页立即整页切换。
    onPreferences: handler => {
      if (typeof handler !== 'function') throw new TypeError('handler must be a function')
      const listener = (_event, value) => handler(value || {})
      ipcRenderer.on('native:preferences', listener)
      return () => ipcRenderer.removeListener('native:preferences', listener)
    },
  }
  try {
    contextBridge.exposeInMainWorld('aicNative', api)
  } catch (_) {
    // session preload 与窗口 preload 同时注入时，只暴露一次。
  }
}
