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
  store.liveTimerByUser = {
    "100": { liveId: "previous-live", startedAt: store.room.liveStartTime, lastSeenAt: Date.now() },
  }
  store.summary.liveId = "previous-live"
  store.summary.timeline = [{ time: store.room.liveStartTime, onlineCount: 12 }]
  return store
}

test("a late summary updates the original account and broadcast", { timeout: 5000 }, async () => {
  const store = createLiveStore()
  const summaryRequested = Promise.withResolvers()
  const summaryReply = Promise.withResolvers()
  store.request = async (type, data) => {
    if (type === BackendTypes.STOP_LIVE) return { duration: 60_000 }
    if (type === BackendTypes.STOP_DANMU) return {}
    assert.equal(type, BackendTypes.GET_SUMMARY)
    assert.equal(data.liveID, "previous-live")
    summaryRequested.resolve()
    return summaryReply.promise
  }

  const stopping = store.stopLive()
  await summaryRequested.promise
  store.userId = "200"
  store.loadHistoryForCurrentUser()
  store.live.title = "下一场"
  store.live.liveId = "next-live"
  store.live.isLive = true
  store.room.liveId = "next-live"
  store.room.isLive = true
  store.summary.liveId = "next-live"
  store.summary.watchCount = 1
  store.summary.timeline = [{ time: Date.now(), onlineCount: 5 }]
  summaryReply.resolve({ watchCount: 500, duration: 61_000 })
  await stopping

  const [record] = store.liveHistoryByUser["100"]
  assert.equal(record.liveId, "previous-live")
  assert.equal(record.title, "上一场")
  assert.equal(record.timeline[0].onlineCount, 12)
  assert.equal(record.watchCount, 500)
  assert.equal(record.duration, "00:01:01")
  assert.deepEqual(store.liveHistory, [])
  assert.equal(store.summary.liveId, "next-live")
  assert.equal(store.summary.watchCount, 1)
  assert.equal(store.summary.timeline[0].onlineCount, 5)
})

test("a danmaku disconnect leaves an ongoing broadcast and OBS running", { timeout: 5000 }, async () => {
  const store = createLiveStore()
  const newSubscription = Promise.withResolvers()
  const startedAt = store.room.liveStartTime
  const unexpectedRequests = []
  let obsStops = 0
  store.obs.enabled = true
  store.obs.stopStreamingAfterClose = true
  store.stopObsStream = async () => { obsStops += 1 }
  store.request = async (type) => {
    if (type === BackendTypes.GET_USER_LIVE_INFO) return { liveID: "previous-live", onlineCount: 12 }
    if (type === BackendTypes.GET_WATCHING_LIST) return []
    if (type === BackendTypes.GET_DANMU) {
      newSubscription.resolve()
      return {}
    }
    unexpectedRequests.push(type)
    return {}
  }

  try {
    store.handleDanmuMessage({ type: BackendDanmuTypes.DANMU_STOP, liverUID: 100 })
    await newSubscription.promise
    assert.equal(store.live.isLive, true)
    assert.equal(store.room.liveId, "previous-live")
    assert.equal(store.room.liveStartTime, startedAt)
    assert.equal(store.liveHistory.length, 0)
    assert.equal(obsStops, 0)
    assert.deepEqual(unexpectedRequests, [])
  } finally {
    store.stopLiveTimelineSampler()
  }
})
