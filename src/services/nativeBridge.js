let webInstance = ""

async function webRequest(path, options = {}) {
  let response
  try {
    const headers = new Headers(options.headers)
    if (webInstance) headers.set('X-ACLIVE-Instance', webInstance)
    response = await fetch(`/api${path}`, { cache: 'no-store', ...options, headers })
  } catch (cause) {
    throw new Error('无法连接主实例', { cause })
  }
  if (!response.ok) {
    throw new Error((await response.text()).trim() || `主实例返回 HTTP ${response.status}`)
  }
  return response
}

async function webJSON(path, options) {
  const response = await webRequest(path, options)
  return response.json()
}

function jsonRequest(method, data) {
  return { method, headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(data) }
}

function wailsApp() {
  return window.go && window.go.main && window.go.main.App
    ? window.go.main.App
    : null
}

export async function getProfileName() {
  const app = wailsApp()
  if (app && app.GetProfileName) return app.GetProfileName()
  const { name, instance } = await webJSON('/profile')
  if (typeof instance !== 'string' || !instance) throw new Error('主实例未提供界面连接标识')
  if (webInstance && webInstance !== instance) throw new Error('主实例已更换，请刷新助手页面')
  webInstance = instance
  return name
}

export async function loadAppState() {
  const app = wailsApp()
  if (app && app.GetSharedState) return JSON.parse(await app.GetSharedState())
  return webJSON('/state')
}

export async function saveAppState(patch) {
  const app = wailsApp()
  if (app && app.PatchSharedState) return app.PatchSharedState(JSON.stringify(patch))
  await webRequest('/state', jsonRequest('PATCH', patch))
}

export async function openCoverFile() {
  const app = wailsApp()
  if (app && app.OpenCoverFile) return app.OpenCoverFile()
  const file = await triggerFileInput('image/jpeg,image/png,image/webp,image/gif')
  return file ? importWebCover(file, 'application/octet-stream') : ""
}

export async function readCoverFile(ref) {
  const app = wailsApp()
  if (app && app.ReadCoverFile) return app.ReadCoverFile(ref)
  return `/api/cover/${encodeURIComponent(ref)}?instance=${encodeURIComponent(webInstance)}`
}

export async function importCoverURL(url) {
  const app = wailsApp()
  if (app && app.ImportCoverURL) return app.ImportCoverURL(url)
  return importWebCover(JSON.stringify({ url }), 'application/json')
}

async function importWebCover(body, contentType) {
  const { ref } = await webJSON('/cover/import', {
    method: 'POST', headers: { 'Content-Type': contentType }, body,
  })
  if (!ref) throw new Error('导入封面未返回图片标识')
  return ref
}

export async function copyText(text) {
  const app = wailsApp()
  if (app && app.CopyText) return app.CopyText(text)
  if (!navigator.clipboard?.writeText) throw new Error('当前浏览器无法访问剪贴板，请手动复制')
  return navigator.clipboard.writeText(text)
}

export async function openExternalURL(url) {
  let target
  try {
    target = new URL(url)
  } catch {
    throw new Error('只支持打开有效的 HTTP(S) 地址')
  }
  if (!['http:', 'https:'].includes(target.protocol) || !target.hostname || target.username || target.password) {
    throw new Error('只支持打开有效的 HTTP(S) 地址')
  }
  const app = wailsApp()
  if (app && app.OpenExternalURL) return app.OpenExternalURL(target.href)
  openBrowserTab(target.href)
}

function openBrowserTab(url) {
  // Open a blank tab first so a null return reliably means the browser blocked it.
  const tab = window.open('about:blank', '_blank')
  if (!tab) throw new Error('浏览器拦截了新标签页，请允许本页面打开弹出窗口')
  try {
    tab.opener = null
    const link = tab.document.createElement('a')
    link.href = url
    link.rel = 'noreferrer'
    tab.document.body.append(link)
    link.click()
  } catch (error) {
    tab.close()
    throw error
  }
}

export async function getSystemFonts() {
  const app = wailsApp()
  if (app && app.GetSystemFonts) return app.GetSystemFonts()
  const data = await webJSON('/fonts')
  return Array.isArray(data) ? data : []
}

export async function getOverlayBaseUrl() {
  const app = wailsApp()
  if (app && app.GetOverlayBaseUrl) return app.GetOverlayBaseUrl()
  return webJSON('/overlay-url')
}

export async function getBackendURL({ mini = false } = {}) {
  const app = wailsApp()
  const url = app && app.GetBackendURL
    ? await app.GetBackendURL()
    : await webJSON(mini ? '/backend-url?view=mini' : '/backend-url')
  if (typeof url !== 'string' || !url) throw new Error('主实例未提供内嵌后端地址')
  return url
}

export async function getLogPath() {
  const app = wailsApp()
  if (app && app.GetLogPath) return app.GetLogPath()
  return webJSON('/log-path')
}

export async function appendLog(message) {
  const app = wailsApp()
  if (app && app.AppendLog) return app.AppendLog(String(message || ""))
  await webRequest('/log', {
    method: 'POST', headers: { 'Content-Type': 'text/plain; charset=utf-8' }, body: String(message || ""),
  })
}

export async function openLogFolder() {
  const app = wailsApp()
  if (app && app.OpenLogFolder) return app.OpenLogFolder()
  await webRequest('/log-folder', { method: 'POST' })
}

export async function getSystemStats() {
  const app = wailsApp()
  if (app && app.GetSystemStats) return app.GetSystemStats()
  return webJSON('/stats')
}

export async function getNetworkDelay() {
  const app = wailsApp()
  if (app && app.GetNetworkDelay) return app.GetNetworkDelay()
  const { delay } = await webJSON('/delay')
  return delay
}

export async function setAlwaysOnTop(enabled) {
  const app = wailsApp()
  if (app && app.SetAlwaysOnTop) return app.SetAlwaysOnTop(enabled)
  throw new Error('浏览器不支持窗口置顶')
}

export async function setWindowSize(width, height) {
  const app = wailsApp()
  if (app && app.SetWindowSize) return app.SetWindowSize(width, height)
  throw new Error('浏览器窗口大小由浏览器管理')
}

export async function isMiniMode() {
  const app = wailsApp()
  if (app && app.IsMiniMode) return app.IsMiniMode()
  return window.location.pathname === '/mini'
}

export async function setMouseClickThrough(enable) {
  const app = wailsApp()
  if (app && app.SetMouseClickThrough) return app.SetMouseClickThrough(Boolean(enable))
  throw new Error('浏览器不支持鼠标穿透')
}

export async function setMouseClickThroughHotkey(mods, vk) {
  const app = wailsApp()
  if (app && app.SetMouseClickThroughHotkey) {
    return app.SetMouseClickThroughHotkey(Number(mods) || 0, Number(vk) || 0)
  }
  throw new Error('浏览器不支持桌面全局热键')
}

export function onClickThroughToggle(handler) {
  const runtime = window.runtime
  if (runtime && runtime.EventsOn) {
    runtime.EventsOn("mini:click-through-toggle", () => {
      try { handler() } catch {}
    })
    return () => {
      if (runtime.EventsOff) runtime.EventsOff("mini:click-through-toggle")
    }
  }
  return () => {}
}

export async function launchMiniWindow() {
  const app = wailsApp()
  if (app && app.LaunchMiniWindow) return app.LaunchMiniWindow()
  openBrowserTab(new URL('/mini', window.location.href).href)
}

export async function downloadPlaybackToFile(userId, liveId, name) {
  const app = wailsApp()
  if (app && app.DownloadPlaybackToFile) {
    const path = await app.DownloadPlaybackToFile(userId, liveId, name)
    return path ? { path } : null
  }
  const { url } = await webJSON('/playback/prepare', jsonRequest('POST', { userId, liveId, name }))
  const link = document.createElement('a')
  link.href = url
  link.download = ''
  document.body.append(link)
  link.click()
  link.remove()
  return { browser: true }
}

export async function getTTSVoices() {
  const app = wailsApp()
  if (app && app.GetTTSVoices) return app.GetTTSVoices()

  return webJSON('/tts/voices')
}

export async function generateTTS(provider, voiceName, text, speed, volume, pitch, languageHint) {
  const settings = {
    provider: String(provider || ""),
    voiceName: String(voiceName || ""),
    text: String(text || ""),
    speed: Number(speed) || 1.0,
    volume: Number.isFinite(Number(volume)) && volume != null ? Math.round(Number(volume)) : 80,
    pitch: Number(pitch) || 1.0,
    languageHint: String(languageHint || "")
  }
  const app = wailsApp()
  if (app && app.GenerateTTS) {
    const { provider, voiceName, text, speed, volume, pitch, languageHint } = settings
    return app.GenerateTTS(provider, voiceName, text, speed, volume, pitch, languageHint)
  }
  const { audio } = await webJSON('/tts/generate', jsonRequest('POST', settings))
  return audio
}

// 浏览器环境下触发 `<input type=file>` 选择文件
function triggerFileInput(accept) {
  return new Promise((resolve) => {
    const input = document.createElement('input')
    input.type = 'file'
    input.accept = accept
    input.addEventListener('change', () => resolve(input.files?.[0] ?? null), { once: true })
    input.addEventListener('cancel', () => resolve(null), { once: true })
    input.click()
  })
}
