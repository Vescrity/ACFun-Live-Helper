import assert from "node:assert/strict"
import { after, test } from "node:test"
import { fileURLToPath } from "node:url"
import { createPinia } from "pinia"
import { createServer } from "vite"
import { BackendDanmuTypes, BackendTypes } from "../src/services/acfunBackend.js"

const storage = new Map()
Object.defineProperty(globalThis, "localStorage", {
  configurable: true,
  value: {
    getItem: (key) => storage.get(key) ?? null,
    setItem: (key, value) => storage.set(key, value),
  },
})
globalThis.window = { setInterval, clearInterval }

const vite = await createServer({
  configFile: false,
  appType: "custom",
  resolve: { alias: { "@": fileURLToPath(new URL("../src", import.meta.url)) } },
  server: { middlewareMode: true, watch: null, ws: false },
})
after(() => vite.close())
const { useLiveStore } = await vite.ssrLoadModule("/src/stores/liveStore.js")

function createLiveStore() {
  storage.clear()
  const store = useLiveStore(createPinia())
  store.log = () => {}
  store.userId = "100"
  store.live.isLive = true
  store.live.liveId = "previous-live"
  store.live.title = "上一场"
  store.room.isLive = true
  store.room.liveId = "previous-live"
  store.room.liveStartTime = Date.now() - 60_000
  return store
}

test("a danmaku disconnect and an unknown AcFun status preserve the running timer", async () => {
  const store = createLiveStore()
  const startedAt = store.room.liveStartTime
  const unexpectedRequests = []
  store.obs.enabled = true
  store.obs.stopStreamingAfterClose = true
  store.request = async (type) => {
    unexpectedRequests.push(type)
    if (type === BackendTypes.GET_USER_LIVE_INFO) throw new Error("timeout")
    assert.equal(type, BackendTypes.GET_LIVE_JOURNAL)
    return { revision: 1, activeStartedAt: startedAt, todaySeconds: 0, records: [] }
  }

  store.handleDanmuMessage({ type: BackendDanmuTypes.DANMU_STOP, liverUID: 100, liveID: "previous-live" })
  assert.deepEqual(unexpectedRequests, [])
  await store.loadRoom()
  assert.equal(store.live.statusPending, true)
  assert.equal(store.live.isLive, true)
  assert.equal(store.room.liveId, "previous-live")
  assert.equal(store.room.liveStartTime, startedAt)
  assert.equal(store.liveHistory.length, 0)
  assert.deepEqual(unexpectedRequests, [BackendTypes.GET_USER_LIVE_INFO, BackendTypes.GET_LIVE_JOURNAL])
})

test("unavailable browser storage does not prevent saving a shared setting", { timeout: 5000 }, async (t) => {
  storage.clear()
  const store = useLiveStore(createPinia())
  const saved = Promise.withResolvers()
  window.go = { main: { App: {
    GetSharedState: async () => "{}",
    PatchSharedState: async (raw) => saved.resolve(JSON.parse(raw)),
  } } }
  t.after(() => { delete window.go })
  assert.equal(await store.loadFromBackend(), true)
  store.setActiveTab("stats")
  assert.equal(useLiveStore(createPinia()).activeTab, "stats")

  t.mock.method(localStorage, "setItem", () => { throw new Error("storage is blocked") })
  store.setTheme("dark")
  assert.match(store.viewPreferenceError, /storage is blocked/)
  store.setGiftStatsDateRange("2026-01-01", "2026-01-02")
  assert.deepEqual((await saved.promise).set, {
    '["giftStats","dateRangeStart"]': "2026-01-01",
    '["giftStats","dateRangeEnd"]': "2026-01-02",
  })
})
