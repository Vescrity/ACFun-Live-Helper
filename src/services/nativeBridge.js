// WebUI API 辅助：WebUI 模式下通过 HTTP 调后端
const API_BASE = '/api'

async function apiGet(path) {
  try {
    const res = await fetch(API_BASE + path)
    if (!res.ok) return null
    return res.json()
  } catch {
    return null
  }
}

async function apiPost(path, body) {
  try {
    await fetch(API_BASE + path, {
      method: 'POST',
      headers: { 'Content-Type': 'text/plain' },
      body: String(body ?? ''),
    })
  } catch { /* ignore */ }
}

// 带 JSON 响应解析的 POST
async function apiPostJSON(path, body) {
  try {
    const res = await fetch(API_BASE + path, {
      method: 'POST',
      headers: { 'Content-Type': 'text/plain' },
      body: String(body ?? ''),
    })
    if (!res.ok) return null
    return res.json()
  } catch {
    return null
  }
}

function wailsApp() {
  return window.go && window.go.main && window.go.main.App
    ? window.go.main.App
    : null
}

export async function getProfileName() {
  const app = wailsApp()
  if (app && app.GetProfileName) return app.GetProfileName()
  return apiGet('/profile')
}

export async function loadAppState() {
  const app = wailsApp()
  if (app && app.GetSharedState) return JSON.parse(await app.GetSharedState())
  const response = await fetch('/api/state', { cache: 'no-store' })
  if (!response.ok) throw new Error((await response.text()).trim())
  return response.json()
}

export async function saveAppState(patch) {
  const app = wailsApp()
  const body = JSON.stringify(patch)
  if (app && app.PatchSharedState) return app.PatchSharedState(body)
  const response = await fetch('/api/state', {
    method: 'PATCH',
    headers: { 'Content-Type': 'application/json' },
    body,
  })
  if (!response.ok) throw new Error((await response.text()).trim())
}

export async function openCoverFile() {
  const app = wailsApp()
  if (app && app.OpenCoverFile) return app.OpenCoverFile()
  // WebUI: 用浏览器原生文件选择
  return triggerFileInput('image/jpeg,image/png,image/webp,image/gif')
}

export async function readCoverFile(filePath) {
  const app = wailsApp()
  if (app && app.ReadCoverFile) return app.ReadCoverFile(filePath)
  const data = await apiGet(`/cover/read?path=${encodeURIComponent(filePath)}`)
  return data?.dataUrl ?? ""
}

export async function saveCoverImage(dataUrl) {
  const app = wailsApp()
  if (app && app.SaveCoverImage) return app.SaveCoverImage(dataUrl)
  const data = await apiPostJSON('/cover/save', dataUrl)
  return data?.path ?? dataUrl
}

export async function copyText(text) {
  const app = wailsApp()
  if (app && app.CopyText) return app.CopyText(text)
  if (navigator.clipboard) return navigator.clipboard.writeText(text)
}

export async function openExternalURL(url) {
  const app = wailsApp()
  if (app && app.OpenExternalURL) return app.OpenExternalURL(url)
  window.open(url, "_blank", "noopener,noreferrer")
}

export async function getSystemFonts() {
  const app = wailsApp()
  if (app && app.GetSystemFonts) return app.GetSystemFonts()
  const data = await apiGet('/fonts')
  return Array.isArray(data) ? data : []
}

export async function getOverlayBaseUrl() {
  const app = wailsApp()
  if (app && app.GetOverlayBaseUrl) return app.GetOverlayBaseUrl()
  const data = await apiGet('/overlay-url')
  if (data?.error) throw new Error(data.error)
  return typeof data === 'string' ? data : ""
}

export async function getBackendURL() {
  const app = wailsApp()
  if (app && app.GetBackendURL) return app.GetBackendURL()
  return (await apiGet('/backend-url')) || ""
}

export async function getLogPath() {
  const app = wailsApp()
  if (app && app.GetLogPath) return app.GetLogPath()
  const data = await apiGet('/log-path')
  return data?.path ?? ""
}

export async function appendLog(message) {
  const app = wailsApp()
  if (app && app.AppendLog) return app.AppendLog(String(message || ""))
  apiPost('/log', String(message || ""))
}

export async function openLogFolder() {
  const app = wailsApp()
  if (app && app.OpenLogFolder) return app.OpenLogFolder()
  apiPost('/log-folder')
}

export async function getSystemStats() {
  const app = wailsApp()
  if (app && app.GetSystemStats) return app.GetSystemStats()
  const data = await apiGet('/stats')
  return data ? { cpu: data.cpu ?? 0, memory: data.memory ?? 0 } : { cpu: 0, memory: 0 }
}

export async function getNetworkDelay() {
  const app = wailsApp()
  if (app && app.GetNetworkDelay) return app.GetNetworkDelay()
  const data = await apiGet('/delay')
  return data?.delay ?? -1
}

export async function setAlwaysOnTop(enabled) {
  const app = wailsApp()
  if (app && app.SetAlwaysOnTop) return app.SetAlwaysOnTop(enabled)
  // WebUI: 浏览器无法强制置顶，忽略
}

export async function setWindowSize(width, height) {
  const app = wailsApp()
  if (app && app.SetWindowSize) return app.SetWindowSize(width, height)
  // WebUI: 由浏览器管理窗口大小
}

export async function isMiniMode() {
  const app = wailsApp()
  if (app && app.IsMiniMode) return app.IsMiniMode()
  // WebUI: 路径以 /mini 开头即视为 mini 模式
  return window.location.pathname.startsWith('/mini')
}

export async function setMouseClickThrough(enable) {
  const app = wailsApp()
  if (app && app.SetMouseClickThrough) return app.SetMouseClickThrough(Boolean(enable))
  // WebUI: 不支持鼠标穿透
}

export async function setMouseClickThroughHotkey(mods, vk) {
  const app = wailsApp()
  if (app && app.SetMouseClickThroughHotkey) {
    return app.SetMouseClickThroughHotkey(Number(mods) || 0, Number(vk) || 0)
  }
  // WebUI: 不支持全局热键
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
  // WebUI: 前端直接在新标签页打开 /mini
  window.open('/mini', '_blank', 'noopener,noreferrer')
}

export async function setSharedFloatState(payload) {
  const app = wailsApp()
  if (app && app.SetSharedFloatState) return app.SetSharedFloatState(payload)
  apiPost('/float-state', payload)
}

export async function getSharedFloatState() {
  const app = wailsApp()
  if (app && app.GetSharedFloatState) return app.GetSharedFloatState()
  return (await apiGet('/float-state'))?.state || ""
}

export async function broadcastOverlayStyle(payload) {
  const app = wailsApp()
  if (app && app.BroadcastOverlayStyle) return app.BroadcastOverlayStyle(String(payload || ""))
  apiPost('/overlay-style', String(payload || ""))
}

export async function downloadPlaybackToFile(userId, liveId, name) {
  const app = wailsApp()
  if (app && app.DownloadPlaybackToFile) {
    const path = await app.DownloadPlaybackToFile(userId, liveId, name)
    return path ? { path } : null
  }
  const response = await fetch('/api/playback/prepare', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ userId, liveId, name }),
  })
  if (!response.ok) throw new Error((await response.text()).trim() || '无法准备录播下载')
  const { url } = await response.json()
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

  // WebUI Fallback：调 HTTP 接口拉取发音人列表
  const data = await apiGet('/tts/voices')
  return Array.isArray(data) ? data : []
}

export async function generateTTS(provider, voiceName, text, speed, volume, pitch, languageHint) {
  const app = wailsApp()
  if (app && app.GenerateTTS) {
    return app.GenerateTTS(
      String(provider || ""),
      String(voiceName || ""),
      String(text || ""),
      Number(speed) || 1.0,
      Number(volume) || 80,
      Number(pitch) || 1.0,
      String(languageHint || "")
    )
  }

  // WebUI Fallback：调 HTTP 接口合成语音，接收返回的 base64Uri 字符串
  const res = await apiPostJSON('/tts/generate', JSON.stringify({
    provider: String(provider || ""),
    voiceName: String(voiceName || ""),
    text: String(text || ""),
    speed: Number(speed) || 1.0,
    volume: Number(volume) || 80,
    pitch: Number(pitch) || 1.0,
    languageHint: String(languageHint || "")
  }))
  return res?.path ?? ""
}

// 浏览器环境下触发 `<input type=file>` 选择文件
function triggerFileInput(accept) {
  return new Promise((resolve) => {
    const input = document.createElement('input')
    input.type = 'file'
    input.accept = accept
    input.onchange = () => {
      const file = input.files?.[0]
      if (!file) { resolve(""); return }
      const reader = new FileReader()
      reader.onload = () => resolve(reader.result)
      reader.readAsDataURL(file)
    }
    input.click()
  })
}
