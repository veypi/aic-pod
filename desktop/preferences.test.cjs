'use strict'

// 设备级偏好（主题 / 界面语言）：
//   - 主进程是唯一事实源，存储在 userData（设备级，不按服务器/账号分目录）；
//   - 非法值必须 reject，同值必须 no-op（不写盘、不广播）；
//   - 平台页（aicHost）与原生设置窗读写同一份，双向同步。

const test = require('node:test')
const assert = require('node:assert')
const fs = require('node:fs')
const os = require('node:os')
const path = require('node:path')
const vm = require('node:vm')
const { Preferences, resolveLocale, DEFAULTS } = require('./preferences.cjs')

function tmpStore() {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'aic-pref-'))
  return new Preferences({ file: path.join(dir, 'preferences.json') })
}

test('缺省即 auto/system，且偏好文件落在 userData 内（设备级）', () => {
  const store = tmpStore()
  assert.deepEqual(store.get(), DEFAULTS)
  const file = store.file
  assert.equal(path.basename(file), 'preferences.json')
  assert.ok(!file.includes('server'), '偏好不得按服务器分目录')
})

test('非法值必须 reject（不得静默接受）', () => {
  const store = tmpStore()
  assert.throws(() => store.set({ theme: 'blue' }), /invalid theme/)
  assert.throws(() => store.set({ locale: 'fr-FR' }), /invalid locale/)
  assert.throws(() => store.set({ font: 'big' }), /unknown preference/)
  assert.deepEqual(store.get(), DEFAULTS)
  assert.equal(fs.existsSync(store.file), false, '非法写入不得落盘')
})

test('合法值写入并落盘，读回一致', () => {
  const store = tmpStore()
  const result = store.set({ theme: 'dark', locale: 'en-US' })
  assert.equal(result.changed, true)
  assert.deepEqual(result.value, { theme: 'dark', locale: 'en-US' })
  assert.deepEqual(store.get(), { theme: 'dark', locale: 'en-US' })
  const raw = JSON.parse(fs.readFileSync(store.file, 'utf8'))
  assert.deepEqual(raw, { theme: 'dark', locale: 'en-US' })
})

test('同值是 no-op：不改盘也不标 changed', () => {
  const store = tmpStore()
  store.set({ theme: 'dark' })
  const before = fs.readFileSync(store.file, 'utf8')
  const result = store.set({ theme: 'dark' })
  assert.equal(result.changed, false)
  assert.equal(result.value.theme, 'dark')
  assert.equal(fs.readFileSync(store.file, 'utf8'), before)
})

test('损坏的偏好文件按默认值恢复，不当偏好读回', () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'aic-pref-'))
  const file = path.join(dir, 'preferences.json')
  fs.writeFileSync(file, '{ broken')
  const store = new Preferences({ file })
  assert.deepEqual(store.get(), DEFAULTS)
})

test('落盘是原子的：临时文件不残留', () => {
  const store = tmpStore()
  store.set({ theme: 'light' })
  const dir = path.dirname(store.file)
  assert.deepEqual(fs.readdirSync(dir), ['preferences.json'])
})

test('locale=system 跟随系统语言，其余固定', () => {
  assert.equal(resolveLocale('system', 'zh-CN'), 'zh-CN')
  assert.equal(resolveLocale('system', 'zh-TW'), 'zh-CN')
  assert.equal(resolveLocale('system', 'en-US'), 'en-US')
  assert.equal(resolveLocale('system', 'fr-FR'), 'en-US')
  assert.equal(resolveLocale('en-US', 'zh-CN'), 'en-US')
  assert.equal(resolveLocale('zh-CN', 'en-US'), 'zh-CN')
})

// ---- 接线（主进程 / preload / 设置页）----
function read(file) {
  return fs.readFileSync(path.join(__dirname, file), 'utf8')
}

test('主进程是唯一事实源：读写偏好与应用主题', () => {
  const main = read('main.js')
  assert.match(main, /require\("\.\/preferences\.cjs"\)/)
  assert.match(main, /nativeTheme\.themeSource/, 'theme 必须经 nativeTheme 应用')
  assert.match(main, /theme: "auto", locale: "system"/)
  // 同一份偏好被平台页、原生设置窗、托盘共用
  assert.match(main, /case "theme_get"/)
  assert.match(main, /case "theme_set"/)
  assert.match(main, /case "locale_get"/)
  assert.match(main, /case "locale_set"/)
  assert.match(main, /case "get_preferences"/)
  assert.match(main, /case "set_theme"/)
  assert.match(main, /case "set_locale"/)
})

test('偏好变化广播给平台页（theme.changed / locale.changed）', () => {
  const main = read('main.js')
  assert.match(main, /theme\.changed/)
  assert.match(main, /locale\.changed/)
  assert.match(main, /"aic-host:event"/)
})

test('remote-preload 在页面脚本前同步取快照并声明能力', () => {
  const preload = read('remote-preload.js')
  assert.match(preload, /sendSync\('preferences:snapshot'\)/)
  assert.match(preload, /theme: true/)
  assert.match(preload, /locale: true/)
  assert.match(preload, /preferences,/)
})

test('原生登录窗与设置窗订阅偏好变化', () => {
  assert.match(read('login-preload.js'), /native:preferences/)
  assert.match(read('settings-preload.js'), /preferences:changed/)
  assert.match(read('settings-ui/login.html'), /onPreferences/)
  assert.match(read('settings-ui/settings.html'), /onPreferences/)
})

test('设置页外观组：主题三态 + 界面语言三态，且写回主进程', () => {
  const page = read('settings-ui/settings.html')
  assert.match(page, /id="themeSelect"/)
  assert.match(page, /id="localeSelect"/)
  for (const value of ['auto', 'light', 'dark']) {
    assert.ok(page.includes(`value="${value}"`), '缺少主题取值 ' + value)
  }
  for (const value of ['system', 'zh-CN', 'en-US']) {
    assert.ok(page.includes(`value="${value}"`), '缺少语言取值 ' + value)
  }
  assert.match(page, /set_theme/)
  assert.match(page, /set_locale/)
})

test('设置页文案中英齐全（无残留中文硬编码在英文界面）', () => {
  const l10n = JSON.parse(read('settings-ui/l10n.json'))
  const zh = l10n['zh-CN']
  const en = l10n['en-US']
  assert.ok(zh && en, '缺少 zh-CN / en-US 文案表')
  const zhKeys = Object.keys(zh).sort()
  const enKeys = Object.keys(en).sort()
  assert.deepEqual(zhKeys, enKeys, '中英键集必须一致')
  for (const key of zhKeys) {
    assert.ok(String(zh[key]).trim(), key + ' 中文文案为空')
    assert.ok(String(en[key]).trim(), key + ' 英文文案为空')
  }
})

test('设置页用到的每个文案键在合并表里都有中英（client-bridge 公共键 + 桌面自有键）', () => {
  const shared = JSON.parse(read('../client-bridge/l10n.json'))
  const own = JSON.parse(read('settings-ui/l10n.json'))
  const page = read('settings-ui/settings.html')
  const used = new Set([...page.matchAll(/\bt\('(settings\.[a-z0-9_.]+)'\)/g)].map(m => m[1]))
  assert.ok(used.size > 20, '设置页应大量走文案表，实际只找到 ' + used.size + ' 个键')
  for (const locale of ['zh-CN', 'en-US']) {
    const merged = { ...(shared[locale] || {}), ...(own[locale] || {}) }
    for (const key of used) {
      assert.ok(merged[key], locale + ' 缺少文案：' + key)
    }
  }
})

test('主题应用失败不得静默吞错', () => {
  const main = read('main.js')
  assert.match(main, /应用主题失败/)
  const start = main.indexOf('function applyThemePreference')
  const body = main.slice(start, main.indexOf('function loadClientBridgeL10n'))
  assert.ok(!/\/\* 忽略 \*\//.test(body), 'applyThemePreference 仍在静默吞错')
})

test('打包白名单含新增运行时文件', () => {
  const yml = read('electron-builder.yml')
  assert.match(yml, /- preferences\.cjs/)
})
