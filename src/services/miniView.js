import { computed, shallowRef } from "vue"
import { AcfunBackendClient, BackendTypes, isDuplicateDanmaku, mapBackendDanmuMessage } from "./acfunBackend.js"
import { getBackendURL } from "./nativeBridge.js"

export function useMiniView() {
  const room = shallowRef(null)
  const items = shallowRef([])
  const canReply = computed(() => Boolean(room.value?.liveId && !room.value.pending))
  let client = null
  let running = false
  let retry = 0

  function addEvents(events) {
    const owner = room.value?.userId
    if (!owner || !room.value.liveId) return
    const list = [...items.value]
    for (const message of events) {
      if (String(message.liverUID) !== owner) continue
      for (const item of mapBackendDanmuMessage(message)) {
        if (!isDuplicateDanmaku(list, item)) {
          list.unshift({ ...item, self: String(item.userId) === owner })
        }
      }
    }
    items.value = list.slice(0, 300)
  }

  function applyState(state) {
    const { userId, liveId, onlineCount, pending, recent } = state
    if (userId !== room.value?.userId || liveId !== room.value?.liveId) items.value = []
    room.value = { userId, liveId, onlineCount, pending }
    if (Array.isArray(recent)) addEvents(recent)
  }

  function scheduleReconnect() {
    if (!running || retry) return
    retry = window.setTimeout(() => {
      retry = 0
      connect()
    }, 1500)
  }

  async function connect() {
    let socket
    try {
      const url = await getBackendURL({ mini: true })
      if (!running) return
      if (!url) throw new Error("未取得主实例地址")
      socket = new AcfunBackendClient({ url })
      client = socket
      socket.on("miniState", (state) => { if (client === socket && state) applyState(state) })
      socket.on("danmu", (message) => { if (client === socket) addEvents([message]) })
      socket.on("close", () => { if (client === socket) disconnect() })
      await socket.connect()
    } catch {
      if (!socket || client === socket) disconnect()
    }
  }

  function disconnect() {
    const previous = client
    client = null
    previous?.close()
    room.value = null
    items.value = []
    scheduleReconnect()
  }

  return {
    room,
    items,
    canReply,
    start() {
      if (running) return
      running = true
      connect()
    },
    close() {
      running = false
      window.clearTimeout(retry)
      retry = 0
      disconnect()
    },
    async sendComment(content) {
      const state = room.value
      if (!canReply.value || !client?.isConnected()) throw new Error("主实例未确认当前直播间")
      await client.request(BackendTypes.SEND_COMMENT, {
        liveID: state.liveId,
        liverUID: Number(state.userId),
        content,
      }, { userID: state.userId })
    },
  }
}
