<script setup lang="ts">
import { Button } from '@/components/ui/button'
import { Card, CardAction, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import FormField from './components/FormField.vue'
import Notice from './components/Notice.vue'
import PageHead from './components/PageHead.vue'
import StateBadge from './components/StateBadge.vue'
import { ref } from 'vue'
import { getProfile, getSmb, setLoginPassword, setProfileName, setSmbPassword, Unauthorized, type Profile, type SmbUser } from './api'
import { useLive } from './live'

// The account that is logged in: as Linux knows it, and its Samba password
// for the SMB shares.

const emit = defineEmits<{ unauthorized: [] }>()

const profile = ref<Profile | null>(null)
const smb = ref<{ installed: boolean; me?: SmbUser } | null>(null)
const error = ref('')

function fail(e: unknown) {
  if (e instanceof Unauthorized) emit('unauthorized')
  else error.value = (e as Error).message
}

async function load() {
  try {
    profile.value = await getProfile()
    const s = await getSmb()
    smb.value = { installed: s.installed, me: s.users.find((u) => u.name === profile.value?.user) }
    error.value = ''
  } catch (e) {
    fail(e)
  }
}
useLive(load, 30_000)

const ADMIN = ['sudo', 'wheel', 'admin']
const DT = 'text-xs font-semibold tracking-wider text-muted-foreground uppercase'

const pwOpen = ref(false)
const pw = ref({ a: '', b: '' })
const pwError = ref('')
const pwDone = ref(false)
const busy = ref(false)

async function savePassword() {
  pwError.value = ''
  if (pw.value.a.length < 8) {
    pwError.value = 'At least 8 characters.'
    return
  }
  if (pw.value.a !== pw.value.b) {
    pwError.value = 'The two passwords differ.'
    return
  }
  busy.value = true
  try {
    await setSmbPassword(profile.value!.user, pw.value.a)
    pwOpen.value = false
    pw.value = { a: '', b: '' }
    pwDone.value = true
    await load()
  } catch (e) {
    if (e instanceof Unauthorized) emit('unauthorized')
    else pwError.value = (e as Error).message
  } finally {
    busy.value = false
  }
}

// The full name, and the login password.
const nameOpen = ref(false)
const nameValue = ref('')
const nameError = ref('')

function startName() {
  nameValue.value = profile.value?.name ?? ''
  nameError.value = ''
  nameOpen.value = true
}

async function saveName() {
  nameError.value = ''
  busy.value = true
  try {
    await setProfileName(nameValue.value)
    nameOpen.value = false
    await load()
  } catch (e) {
    if (e instanceof Unauthorized) emit('unauthorized')
    else nameError.value = (e as Error).message
  } finally {
    busy.value = false
  }
}

const loginOpen = ref(false)
const login = ref({ current: '', a: '', b: '' })
const loginError = ref('')
const loginDone = ref(false)

async function saveLogin() {
  loginError.value = ''
  if (login.value.a.length < 8) {
    loginError.value = 'The new password needs at least 8 characters.'
    return
  }
  if (login.value.a !== login.value.b) {
    loginError.value = 'The two new passwords differ.'
    return
  }
  busy.value = true
  try {
    await setLoginPassword(login.value.current, login.value.a)
    loginOpen.value = false
    login.value = { current: '', a: '', b: '' }
    loginDone.value = true
  } catch (e) {
    if (e instanceof Unauthorized) emit('unauthorized')
    else loginError.value = (e as Error).message
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <PageHead title="Profile">
    <p class="text-muted-foreground">The account you are logged in with.</p>
  </PageHead>

  <Notice v-if="error" kind="warn">{{ error }}</Notice>

  <template v-if="profile">
    <Card>
      <CardHeader>
        <CardTitle class="font-semibold">Account</CardTitle>
      </CardHeader>
      <CardContent class="grid gap-4">
        <dl class="grid grid-cols-[repeat(auto-fill,minmax(min(100%,12rem),1fr))] gap-3">
          <div class="rounded-lg border bg-muted/40 px-4 py-3">
            <dt :class="DT">Name</dt>
            <dd class="mt-0.5 font-semibold break-words">{{ profile.name || '–' }}</dd>
          </div>
          <div class="rounded-lg border bg-muted/40 px-4 py-3">
            <dt :class="DT">User name</dt>
            <dd class="mt-0.5 font-semibold break-words">{{ profile.user }}</dd>
          </div>
          <div v-if="profile.home" class="rounded-lg border bg-muted/40 px-4 py-3">
            <dt :class="DT">Home folder</dt>
            <dd class="mt-0.5 font-semibold break-all">{{ profile.home }}</dd>
          </div>
          <div class="rounded-lg border bg-muted/40 px-4 py-3">
            <dt :class="DT">Groups</dt>
            <dd class="mt-1 flex flex-wrap gap-1.5">
              <StateBadge v-for="g in profile.groups" :key="g" :kind="ADMIN.includes(g) ? 'info' : ''">{{ g }}</StateBadge>
            </dd>
          </div>
        </dl>
        <form v-if="nameOpen" class="flex flex-wrap items-end gap-3" @submit.prevent="saveName">
          <FormField label="Name">
            <Input v-model="nameValue" maxlength="100" autocomplete="name" />
          </FormField>
          <Button type="submit" :disabled="busy">{{ busy ? 'Saving…' : 'Save' }}</Button>
          <Button variant="ghost" type="button" @click="nameOpen = false">Cancel</Button>
        </form>
        <p v-if="nameError" class="text-sm text-bad">{{ nameError }}</p>
        <div v-if="!nameOpen">
          <Button variant="outline" size="sm" type="button" @click="startName">Change name</Button>
        </div>
      </CardContent>
    </Card>

    <Card>
      <CardHeader>
        <CardTitle class="font-semibold">Login password</CardTitle>
        <CardAction>
          <Button v-if="!loginOpen" variant="outline" size="sm" type="button" @click="(loginOpen = true), (loginDone = false), (loginError = '')">
            Change password
          </Button>
        </CardAction>
      </CardHeader>
      <CardContent class="grid gap-4">
        <Notice v-if="loginDone" kind="ok">The login password is changed. It counts for byonas and for SSH.</Notice>
        <p v-else class="text-muted-foreground">The password you log in with here and over SSH. Passkeys keep working.</p>
        <form v-if="loginOpen" class="grid gap-5" @submit.prevent="saveLogin">
          <input :value="profile.user" autocomplete="username" class="sr-only" tabindex="-1" aria-hidden="true" />
          <FormField label="Current password">
            <Input v-model="login.current" type="password" autocomplete="current-password" required />
          </FormField>
          <div class="flex flex-wrap items-end gap-3">
            <FormField label="New password">
              <Input v-model="login.a" type="password" autocomplete="new-password" minlength="8" required />
            </FormField>
            <FormField label="Again">
              <Input v-model="login.b" type="password" autocomplete="new-password" minlength="8" required />
            </FormField>
          </div>
          <p v-if="loginError" class="text-sm text-bad">{{ loginError }}</p>
          <div class="flex flex-wrap items-end gap-3">
            <Button type="submit" :disabled="busy">{{ busy ? 'Saving…' : 'Change password' }}</Button>
            <Button variant="ghost" type="button" @click="loginOpen = false">Cancel</Button>
          </div>
        </form>
      </CardContent>
    </Card>

    <Card v-if="smb?.installed">
      <CardHeader>
        <CardTitle class="font-semibold">Samba password</CardTitle>
        <CardAction>
          <Button v-if="!pwOpen" variant="outline" size="sm" type="button" @click="(pwOpen = true), (pwDone = false)">
            {{ smb.me?.samba ? 'Change password' : 'Set password' }}
          </Button>
        </CardAction>
      </CardHeader>
      <CardContent class="grid gap-4">
        <Notice v-if="pwDone" kind="ok">The Samba password is saved.</Notice>
        <p v-else-if="smb.me?.samba && !smb.me.disabled" class="text-muted-foreground">This account has a Samba password, so it can open the SMB shares it is allowed on.</p>
        <p v-else class="text-muted-foreground">This account has no Samba password yet, so it cannot open SMB shares.</p>
        <form v-if="pwOpen" class="flex flex-wrap items-end gap-3" @submit.prevent="savePassword">
          <input :value="profile.user" autocomplete="username" class="sr-only" tabindex="-1" aria-hidden="true" />
          <FormField label="New Samba password">
            <Input v-model="pw.a" type="password" autocomplete="new-password" minlength="8" required />
          </FormField>
          <FormField label="Again">
            <Input v-model="pw.b" type="password" autocomplete="new-password" minlength="8" required />
          </FormField>
          <Button type="submit" :disabled="busy">{{ busy ? 'Saving…' : 'Save' }}</Button>
          <Button variant="ghost" type="button" @click="pwOpen = false">Cancel</Button>
        </form>
        <p v-if="pwError" class="text-sm text-bad">{{ pwError }}</p>
      </CardContent>
    </Card>
  </template>
  <p v-else-if="!error" class="text-muted-foreground">Reading your account…</p>
</template>
