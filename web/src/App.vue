<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { confirmNetwork, getSession, logout, Unauthorized } from './api'
import LoginForm from './LoginForm.vue'
import OverviewPage from './OverviewPage.vue'
import PasskeysPage from './PasskeysPage.vue'
import ProfilePage from './ProfilePage.vue'
import StoragePage from './StoragePage.vue'
import DisksPage from './DisksPage.vue'
import AppsPage from './AppsPage.vue'
import SharesPage from './SharesPage.vue'
import AlertsPage from './AlertsPage.vue'
import SystemPage from './SystemPage.vue'
import BrandName from './BrandName.vue'
import Icon from './Icon.vue'
import ThemeSwitch from './ThemeSwitch.vue'
import NotesMenu from './NotesMenu.vue'
import UserMenu from './UserMenu.vue'
import { refresh as refreshNotes } from './notes'

// undefined while the session is being checked, null when logged out.
const user = ref<string | null | undefined>(undefined)
const name = ref('') // the full name, when the account has one
const error = ref('')
type Page = 'overview' | 'storage' | 'disks' | 'shares' | 'apps' | 'alerts' | 'system' | 'profile' | 'passkeys'
const page = ref<Page>('overview')
const tabs: { id: Page; label: string }[] = [
  { id: 'overview', label: 'Overview' },
  { id: 'storage', label: 'Storage' },
  { id: 'disks', label: 'Disks' },
  { id: 'shares', label: 'Shares' },
  { id: 'apps', label: 'Apps' },
  { id: 'alerts', label: 'Alerts' },
  { id: 'system', label: 'System' },
]

async function check() {
  try {
    const s = await getSession()
    name.value = s.name ?? ''
    user.value = s.user
  } catch (e) {
    if (e instanceof Unauthorized) user.value = null
    else error.value = (e as Error).message
  }
}

function loggedIn(who: string) {
  user.value = who
  page.value = 'overview'
  check() // for the full name
}

async function doLogout() {
  try {
    await logout()
  } finally {
    user.value = null
  }
}

// A network change made from the old address is kept from the new one
// through a link with its token: that works before logging in, because the
// session cookie belongs to the old address.
const netNote = ref('')
const netBad = ref(false)
async function keepNetwork() {
  const m = window.location.hash.match(/^#confirm=([A-Za-z0-9_-]+)$/)
  if (!m) return
  history.replaceState(null, '', window.location.pathname + window.location.search)
  try {
    await confirmNetwork(m[1])
    netNote.value = 'The network change is kept.'
  } catch (e) {
    netBad.value = true
    netNote.value = `The network change was not kept: ${(e as Error).message}`
  }
}

onMounted(() => {
  keepNetwork()
  check()
})

// The notes button keeps up with the overview on every page.
let notesTimer: number | undefined
async function notesNow() {
  try {
    await refreshNotes()
  } catch (e) {
    if (e instanceof Unauthorized) user.value = null
    // Otherwise the pages show what is wrong.
  }
}
watch(user, (u) => {
  window.clearInterval(notesTimer)
  if (!u) return
  notesNow()
  notesTimer = window.setInterval(notesNow, 30_000)
})
onBeforeUnmount(() => window.clearInterval(notesTimer))
</script>

<template>
  <p v-if="netNote" :class="['callout', netBad ? 'callout--warn' : 'callout--ok', 'net-note']" role="status">{{ netNote }}</p>
  <main v-if="error" class="page">
    <section class="status status--bad" role="alert">
      <Icon name="cross" class="status__icon" />
      <div>
        <h2>byonas cannot reach its server</h2>
        <p>{{ error }}</p>
      </div>
    </section>
  </main>
  <LoginForm v-else-if="user === null" @done="loggedIn" />
  <template v-else-if="user">
    <header class="topbar">
      <BrandName />
      <nav class="tabs" aria-label="Sections">
        <button
          v-for="t in tabs"
          :key="t.id"
          type="button"
          class="tab"
          :aria-current="page === t.id ? 'page' : undefined"
          @click="page = t.id"
        >
          {{ t.label }}
        </button>
      </nav>
      <div class="topbar__end">
        <ThemeSwitch />
        <NotesMenu @overview="page = 'overview'" />
        <UserMenu :user="user" :name="name" @go="(p) => (page = p)" @logout="doLogout" />
      </div>
    </header>
    <main class="page">
      <OverviewPage v-if="page === 'overview'" @unauthorized="user = null" />
      <StoragePage v-else-if="page === 'storage'" @unauthorized="user = null" />
      <DisksPage v-else-if="page === 'disks'" @unauthorized="user = null" />
      <SharesPage v-else-if="page === 'shares'" @unauthorized="user = null" />
      <AppsPage v-else-if="page === 'apps'" @unauthorized="user = null" />
      <AlertsPage v-else-if="page === 'alerts'" @unauthorized="user = null" />
      <SystemPage v-else-if="page === 'system'" @unauthorized="user = null" />
      <ProfilePage v-else-if="page === 'profile'" @unauthorized="user = null" />
      <PasskeysPage v-else @unauthorized="user = null" />
    </main>
  </template>
</template>
