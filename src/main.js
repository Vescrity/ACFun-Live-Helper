import { createApp } from "vue"
import { createPinia } from "pinia"
import App from "./App.vue"
import { getProfileName } from "./services/nativeBridge.js"
import { setStorageProfile } from "./services/profileStorage.js"
import "./styles/app.css"

async function mountApp() {
  setStorageProfile(await getProfileName().catch(() => ""))
  createApp(App)
    .use(createPinia())
    .mount("#app")
}

mountApp()
