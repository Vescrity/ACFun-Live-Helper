import { createApp } from "vue"
import { createPinia } from "pinia"
import App from "./App.vue"
import { getProfileName, isMiniMode } from "./services/nativeBridge.js"
import { setStorageProfile } from "./services/profileStorage.js"
import "./styles/app.css"

async function mountApp() {
  const profile = await getProfileName().catch(() => "")
  setStorageProfile(profile, await isMiniMode())
  createApp(App)
    .use(createPinia())
    .mount("#app")
}

mountApp()
