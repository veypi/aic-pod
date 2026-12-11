'use strict'

const fs = require('node:fs/promises')
const path = require('node:path')

// Desktop owns its OPAQUE runtime. The hidden WebView loads only bundled files;
// native-auth performs all network requests and receives HttpOnly cookies.
function createOpaque() {
  let window = null
  let loading = null

  async function ensureWindow() {
    if (window && !window.isDestroyed()) return window
    if (loading) return loading
    loading = (async () => {
      const { BrowserWindow } = require('electron')
      const next = new BrowserWindow({
        show: false,
        webPreferences: { contextIsolation: true, nodeIntegration: false, sandbox: true },
      })
      try {
        await next.loadFile(path.join(__dirname, 'opaque', 'opaque-bridge.html'))
        const wasm = await fs.readFile(path.join(__dirname, 'opaque', 'opaque.wasm'))
        await next.webContents.executeJavaScript(`globalThis.vbaseOpaquePrepare(${JSON.stringify(wasm.toString('base64'))})`, true)
        window = next
        return next
      } catch (error) {
        next.destroy()
        throw error
      } finally {
        loading = null
      }
    })()
    return loading
  }

  async function call(method, args) {
    const target = await ensureWindow()
    const script = `globalThis.vbaseOpaqueBridge.call(${JSON.stringify(method)}, ${JSON.stringify(JSON.stringify(args))})`
    const payload = JSON.parse(await target.webContents.executeJavaScript(script, true))
    if (!payload.ok) {
      throw Object.assign(new Error(payload.error || 'OPAQUE authentication failed'), {
        status: payload.status || 0,
        serverCode: payload.code || 0,
      })
    }
    return payload.result
  }

  return { call }
}

module.exports = { createOpaque }
