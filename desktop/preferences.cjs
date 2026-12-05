'use strict'

// 设备级偏好（主题 / 界面语言）：主进程是唯一事实源。
//
// 存储：userData/preferences.json（设备级，不按服务器或账号分目录）。
// 写入：先写临时文件再 rename —— 半截文件不能当偏好读回来。
// 语义：非法值抛错（调用方不得假成功）；同值是 no-op（不写盘、不广播）。
//
// 不依赖 electron，便于 node --test 直接覆盖。

const fs = require('node:fs')
const path = require('node:path')

const THEMES = ['auto', 'light', 'dark']
const LOCALES = ['system', 'zh-CN', 'en-US']
const DEFAULTS = { theme: 'auto', locale: 'system' }

function normalizeTheme(value) {
  const text = String(value === undefined || value === null ? '' : value)
  return THEMES.includes(text) ? text : null
}

function normalizeLocale(value) {
  const text = String(value === undefined || value === null ? '' : value)
  return LOCALES.includes(text) ? text : null
}

// locale=system 时跟随系统语言；其余按偏好固定。
function resolveLocale(preference, systemLocale) {
  if (preference === 'zh-CN' || preference === 'en-US') return preference
  return String(systemLocale || '').toLowerCase().startsWith('zh') ? 'zh-CN' : 'en-US'
}

class Preferences {
  constructor({ file }) {
    this.file = file
    this.value = { ...DEFAULTS }
    this.load()
  }

  // 读盘：文件缺失或损坏都用默认值（损坏文件不当作偏好）。
  load() {
    let raw = null
    try {
      raw = JSON.parse(fs.readFileSync(this.file, 'utf8'))
    } catch (e) {
      raw = null
    }
    const theme = raw ? normalizeTheme(raw.theme) : null
    const locale = raw ? normalizeLocale(raw.locale) : null
    this.value = {
      theme: theme || DEFAULTS.theme,
      locale: locale || DEFAULTS.locale,
    }
    return this.get()
  }

  get() {
    return { ...this.value }
  }

  // 只接受白名单里的键与值；非法值抛错（同值不算变化）。
  set(patch) {
    const input = patch && typeof patch === 'object' ? patch : {}
    const next = { ...this.value }
    for (const key of Object.keys(input)) {
      if (key !== 'theme' && key !== 'locale') {
        throw new Error('unknown preference: ' + key)
      }
      const value = key === 'theme' ? normalizeTheme(input[key]) : normalizeLocale(input[key])
      if (!value) throw new Error('invalid ' + key + ': ' + String(input[key]))
      next[key] = value
    }
    const changed = next.theme !== this.value.theme || next.locale !== this.value.locale
    if (!changed) return { changed: false, value: this.get() }
    this.write(next)
    this.value = next
    return { changed: true, value: this.get() }
  }

  // 原子写：临时文件 + rename。
  write(next) {
    const dir = path.dirname(this.file)
    fs.mkdirSync(dir, { recursive: true })
    const tmp = this.file + '.tmp'
    fs.writeFileSync(tmp, JSON.stringify(next) + '\n', 'utf8')
    fs.renameSync(tmp, this.file)
  }
}

module.exports = { Preferences, THEMES, LOCALES, DEFAULTS, resolveLocale }
