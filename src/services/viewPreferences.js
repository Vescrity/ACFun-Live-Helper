import { profileStorageKey } from "./profileStorage.js"

const viewTabs = new Set(["account", "live", "room", "overlay", "stats", "gift", "logs"])

export function isViewTab(value) {
  return viewTabs.has(value)
}

export function normalizeViewScale(value) {
  const scale = Number(value)
  return Number.isFinite(scale) && scale > 0 ? Math.min(1.5, Math.max(0.5, scale)) : 1
}

function normalize(prefs) {
  return {
    theme: prefs?.theme === "dark" ? "dark" : "light",
    activeTab: isViewTab(prefs?.activeTab) ? prefs.activeTab : "account",
    sidebarCollapsed: prefs?.sidebarCollapsed === true,
    uiScale: normalizeViewScale(prefs?.uiScale),
    guardianClubVisible: prefs?.guardianClubVisible !== false,
  }
}

export function readViewPreferences() {
  try {
    return normalize(JSON.parse(localStorage.getItem(profileStorageKey("ui")) || "null"))
  } catch {
    return normalize(null)
  }
}

export function saveViewPreferences(changes) {
  const preferences = normalize({ ...readViewPreferences(), ...changes })
  localStorage.setItem(profileStorageKey("ui"), JSON.stringify(preferences))
}
