import { saveAppState } from "./nativeBridge.js"

const fieldsByGroup = new Set(["overlay", "obs", "tts", "giftStats", "coverCrops", "liveTimerByUser", "liveSummaryByUser"])

export function encodeProfileState(state) {
  const entries = []
  const add = (path, value) => entries.push([JSON.stringify(path), value])
  for (const [key, value] of Object.entries(state)) {
    if (key === "liveHistoryByUser") {
      for (const [userId, records] of Object.entries(value)) {
        for (const record of records) add([key, userId, record.liveId], record)
      }
    } else if (key === "liveDailyStatsByUser") {
      for (const [userId, days] of Object.entries(value)) {
        for (const [day, stats] of Object.entries(days)) add([key, userId, day], stats)
      }
    } else if (fieldsByGroup.has(key)) {
      for (const [field, entry] of Object.entries(value)) add([key, field], entry)
    } else {
      add([key], value)
    }
  }
  return JSON.parse(JSON.stringify(Object.fromEntries(entries)))
}

export function decodeProfileState(entries) {
  const state = Object.create(null)
  for (const [key, value] of Object.entries(entries)) {
    const path = JSON.parse(key)
    if (!Array.isArray(path) || path.length < 1 || path.length > 3 || path.some((part) =>
      typeof part !== "string" || !part || ["__proto__", "constructor", "prototype"].includes(part))) {
      throw new Error("配置字段格式错误")
    }
    const [root, field, record] = path
    if (root === "liveHistoryByUser" && path.length === 3) {
      const history = state[root] ??= Object.create(null)
      const records = history[field] ??= []
      records.push(value)
    } else if (root === "liveDailyStatsByUser" && path.length === 3) {
      const accounts = state[root] ??= Object.create(null)
      const days = accounts[field] ??= Object.create(null)
      days[record] = value
    } else if (fieldsByGroup.has(root) && path.length === 2) {
      const group = state[root] ??= Object.create(null)
      group[field] = value
    } else if (path.length === 1 && !fieldsByGroup.has(root) && root !== "liveHistoryByUser" && root !== "liveDailyStatsByUser") {
      state[root] = value
    } else {
      throw new Error("配置字段层级错误")
    }
  }
  for (const records of Object.values(state.liveHistoryByUser ?? {})) {
    records.sort((a, b) => (b.endedAtMs || 0) - (a.endedAtMs || 0))
  }
  return state
}

export class ProfileStateWriter {
  constructor(initial) {
    this.saved = initial
    this.pending = null
    this.saving = null
  }

  save(next) {
    this.pending = next
    if (!this.saving) {
      this.saving = Promise.resolve().then(() => this.flush())
    }
    return this.saving
  }

  async flush() {
    try {
      while (this.pending) {
        const next = this.pending
        this.pending = null
        const set = Object.fromEntries(Object.entries(next).filter(([key, value]) => JSON.stringify(value) !== JSON.stringify(this.saved[key])))
        const remove = Object.keys(this.saved).filter((key) => !Object.hasOwn(next, key))
        if (Object.keys(set).length || remove.length) {
          await saveAppState({ set, remove })
        }
        this.saved = next
      }
    } finally {
      this.saving = null
    }
  }
}
