<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { confirmNetwork, getSession, logout, Unauthorized } from './api'
import LoginForm from './LoginForm.vue'
import OverviewPage from './OverviewPage.vue'
import PasskeysPage from './PasskeysPage.vue'
import AboutPage from './AboutPage.vue'
import ProfilePage from './ProfilePage.vue'
import StoragePage from './StoragePage.vue'
import DisksPage from './DisksPage.vue'
import AppsPage from './AppsPage.vue'
import SharesPage from './SharesPage.vue'
import BackupsPage from './BackupsPage.vue'
import CloudPage from './CloudPage.vue'
import AlertsPage from './AlertsPage.vue'
import SystemPage from './SystemPage.vue'
import BrandName from './BrandName.vue'
import ThemeSwitch from './ThemeSwitch.vue'
import NotesMenu from './NotesMenu.vue'
import UserMenu from './UserMenu.vue'
import AppNav from './AppNav.vue'
import { SECTIONS } from './sections'
import { CircleX, Menu } from '@lucide/vue'
import Notice from './components/Notice.vue'
import { Button } from '@/components/ui/button'
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle, SheetTrigger } from '@/components/ui/sheet'
import { go, route } from './nav'

// undefined while the session is being checked, null when logged out.
const user = ref<string | null | undefined>(undefined)
const name = ref('') // the full name, when the account has one
const readOnly = ref(false)
const error = ref('')
type Page = 'overview' | 'storage' | 'disks' | 'shares' | 'backups' | 'cloud' | 'apps' | 'alerts' | 'system' | 'profile' | 'passkeys' | 'about'
const PAGES: Page[] = [...SECTIONS.map((t) => t.id), 'profile', 'passkeys', 'about']
// The page in the URL hash; the overview when it names none.
const page = computed<Page>(() => (PAGES.includes(route.value.page as Page) ? (route.value.page as Page) : 'overview'))

async function check() {
  try {
    const s = await getSession()
    name.value = s.name ?? ''
    readOnly.value = !!s.read_only
    user.value = s.user
  } catch (e) {
    if (e instanceof Unauthorized) user.value = null
    else error.value = (e as Error).message
  }
}

function loggedIn(who: string) {
  user.value = who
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

// The slide-out menu on a phone closes once a page is picked.
const menuOpen = ref(false)
function pick(p: Page) {
  menuOpen.value = false
  go(p)
}

const READ_ONLY =
  'byonas shows everything but changes nothing: every change is refused. To allow changes, remove -read-only from /etc/default/byonasd and restart byonasd.'
</script>

<template>
  <Notice v-if="netNote" :kind="netBad ? 'warn' : 'ok'" class="mx-4 mt-4 sm:mx-auto sm:max-w-2xl" role="status">{{ netNote }}</Notice>
  <main v-if="error" class="flex flex-col gap-6 px-4 pt-7 pb-12 sm:px-6 lg:px-8">
    <section class="flex gap-4 rounded-xl border border-bad/40 bg-bad-bg p-5" role="alert">
      <CircleX class="size-8 shrink-0 text-bad" aria-hidden="true" />
      <div class="grid gap-1">
        <h2 class="text-xl font-bold tracking-tight text-bad">byonas cannot reach its server</h2>
        <p>{{ error }}</p>
      </div>
    </section>
  </main>
  <LoginForm v-else-if="user === null" @done="loggedIn" />
  <div v-else-if="user" class="md:flex md:min-h-screen">
    <!-- A wide screen: the sections in a sidebar. -->
    <aside class="sticky top-0 hidden h-screen w-60 shrink-0 flex-col gap-6 overflow-y-auto border-r bg-card px-3 py-5 md:flex">
      <div class="flex items-center justify-between gap-2 pl-2">
        <Button variant="ghost" class="h-auto px-1.5 py-0.5" aria-label="byonas, overview" @click="go('overview')"><BrandName /></Button>
        <NotesMenu @overview="go('overview')" @unauthorized="user = null" />
      </div>
      <AppNav :current="page" @go="go" />
      <div class="mt-auto grid gap-3 border-t pt-4">
        <span v-if="readOnly" class="w-fit rounded-full bg-accent px-2.5 py-0.5 text-xs font-semibold text-accent-foreground" :title="READ_ONLY"
          >Read-only</span
        >
        <ThemeSwitch />
        <UserMenu :user="user" :name="name" @go="go" @logout="doLogout" />
      </div>
    </aside>

    <!-- A phone: a header with the menu behind a button. -->
    <header class="sticky top-0 z-30 flex h-14 items-center gap-2 border-b bg-card px-2 md:hidden">
      <Sheet v-model:open="menuOpen">
        <SheetTrigger class="inline-flex size-10 items-center justify-center rounded-lg hover:bg-muted" aria-label="Menu">
          <Menu class="size-5" aria-hidden="true" />
        </SheetTrigger>
        <SheetContent side="left" class="w-72 gap-6 px-3 py-5">
          <SheetHeader class="p-0 pl-2">
            <SheetTitle><BrandName /></SheetTitle>
            <SheetDescription class="sr-only">The sections of byonas</SheetDescription>
          </SheetHeader>
          <AppNav :current="page" @go="pick" />
          <div class="mt-auto grid gap-3 border-t pt-4">
            <span v-if="readOnly" class="w-fit rounded-full bg-accent px-2.5 py-0.5 text-xs font-semibold text-accent-foreground" :title="READ_ONLY"
              >Read-only</span
            >
            <ThemeSwitch />
          </div>
        </SheetContent>
      </Sheet>
      <Button variant="ghost" class="h-auto px-1.5 py-0.5" aria-label="byonas, overview" @click="go('overview')"><BrandName /></Button>
      <div class="ml-auto flex items-center gap-1">
        <NotesMenu @overview="go('overview')" @unauthorized="user = null" />
        <UserMenu compact :user="user" :name="name" @go="go" @logout="doLogout" />
      </div>
    </header>

    <main class="flex flex-col gap-6 px-4 pt-7 pb-12 sm:px-6 lg:px-8 min-w-0 flex-1">
      <OverviewPage v-if="page === 'overview'" @unauthorized="user = null" />
      <StoragePage v-else-if="page === 'storage'" @unauthorized="user = null" />
      <DisksPage v-else-if="page === 'disks'" @unauthorized="user = null" />
      <SharesPage v-else-if="page === 'shares'" @unauthorized="user = null" />
      <BackupsPage v-else-if="page === 'backups'" @unauthorized="user = null" />
      <CloudPage v-else-if="page === 'cloud'" @unauthorized="user = null" />
      <AppsPage v-else-if="page === 'apps'" @unauthorized="user = null" />
      <AlertsPage v-else-if="page === 'alerts'" @unauthorized="user = null" />
      <SystemPage v-else-if="page === 'system'" @unauthorized="user = null" />
      <ProfilePage v-else-if="page === 'profile'" @unauthorized="user = null" />
      <AboutPage v-else-if="page === 'about'" @unauthorized="user = null" />
      <PasskeysPage v-else @unauthorized="user = null" />
    </main>
  </div>
</template>
