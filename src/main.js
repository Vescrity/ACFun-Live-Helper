import { createApp } from "vue"
import { createPinia } from "pinia"
import App from "./App.vue"
import { getProfileName, isMiniMode } from "./services/nativeBridge.js"
import { setStorageProfile } from "./services/profileStorage.js"
import "./styles/app.css"

async function mountApp() {
  const profile = await getProfileName()
  if (typeof profile !== "string" || !profile) throw new Error("主实例未提供配置名称")
  setStorageProfile(profile, await isMiniMode())
  createApp(App)
    .use(createPinia())
    .mount("#app")
}

mountApp().catch((error) => {
  const root = document.getElementById("app")
  root.setAttribute("role", "alert")
  root.textContent = `无法启动界面：${error?.message || error}`
})
