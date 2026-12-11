<script setup lang="ts">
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
  <header class="page__head">
    <div>
      <h1>Profile</h1>
      <p>The account you are logged in with.</p>
    </div>
  </header>

  <p v-if="error" class="callout callout--warn" role="alert">{{ error }}</p>

  <template v-if="profile">
    <section class="card">
      <header class="card__head"><h2>Account</h2></header>
      <div class="card__body">
        <dl class="facts">
          <div class="fact">
            <dt>Name</dt>
            <dd>{{ profile.name || '–' }}</dd>
          </div>
          <div class="fact">
            <dt>User name</dt>
            <dd>{{ profile.user }}</dd>
          </div>
          <div v-if="profile.home" class="fact">
            <dt>Home folder</dt>
            <dd>{{ profile.home }}</dd>
          </div>
          <div class="fact">
            <dt>Groups</dt>
            <dd>
              <span v-for="g in profile.groups" :key="g" :class="['badge', { info: ADMIN.includes(g) }]">{{ g }}</span>
            </dd>
          </div>
        </dl>
        <form v-if="nameOpen" class="form-row" @submit.prevent="saveName">
          <label class="field">
            Name
            <input v-model="nameValue" maxlength="100" autocomplete="name" />
          </label>
          <button type="submit" class="primary" :disabled="busy">{{ busy ? 'Saving…' : 'Save' }}</button>
          <button type="button" class="ghost" @click="nameOpen = false">Cancel</button>
        </form>
        <p v-if="nameError" class="error small">{{ nameError }}</p>
        <div v-if="!nameOpen" class="form-row">
          <button type="button" class="ghost compact" @click="startName">Change name</button>
        </div>
      </div>
    </section>

    <section class="card">
      <header class="card__head">
        <h2>Login password</h2>
        <div class="actions">
          <button v-if="!loginOpen" type="button" class="ghost compact" @click="(loginOpen = true), (loginDone = false), (loginError = '')">
            Change password
          </button>
        </div>
      </header>
      <div class="card__body">
        <p v-if="loginDone" class="callout callout--ok" role="status">The login password is changed. It counts for byonas and for SSH.</p>
        <p v-else class="muted">The password you log in with here and over SSH. Passkeys keep working.</p>
        <form v-if="loginOpen" class="form-stack" @submit.prevent="saveLogin">
          <input :value="profile.user" autocomplete="username" class="sr-only" tabindex="-1" aria-hidden="true" />
          <label class="field">
            Current password
            <input v-model="login.current" type="password" autocomplete="current-password" required />
          </label>
          <div class="form-row">
            <label class="field">
              New password
              <input v-model="login.a" type="password" autocomplete="new-password" minlength="8" required />
            </label>
            <label class="field">
              Again
              <input v-model="login.b" type="password" autocomplete="new-password" minlength="8" required />
            </label>
          </div>
          <p v-if="loginError" class="error small">{{ loginError }}</p>
          <div class="form-row">
            <button type="submit" class="primary" :disabled="busy">{{ busy ? 'Saving…' : 'Change password' }}</button>
            <button type="button" class="ghost" @click="loginOpen = false">Cancel</button>
          </div>
        </form>
      </div>
    </section>

    <section v-if="smb?.installed" class="card">
      <header class="card__head">
        <h2>Samba password</h2>
        <div class="actions">
          <button v-if="!pwOpen" type="button" class="ghost compact" @click="(pwOpen = true), (pwDone = false)">
            {{ smb.me?.samba ? 'Change password' : 'Set password' }}
          </button>
        </div>
      </header>
      <div class="card__body">
        <p v-if="pwDone" class="callout callout--ok" role="status">The Samba password is saved.</p>
        <p v-else-if="smb.me?.samba && !smb.me.disabled" class="muted">This account has a Samba password, so it can open the SMB shares it is allowed on.</p>
        <p v-else class="muted">This account has no Samba password yet, so it cannot open SMB shares.</p>
        <form v-if="pwOpen" class="form-row" @submit.prevent="savePassword">
          <input :value="profile.user" autocomplete="username" class="sr-only" tabindex="-1" aria-hidden="true" />
          <label class="field">
            New Samba password
            <input v-model="pw.a" type="password" autocomplete="new-password" minlength="8" required />
          </label>
          <label class="field">
            Again
            <input v-model="pw.b" type="password" autocomplete="new-password" minlength="8" required />
          </label>
          <button type="submit" class="primary" :disabled="busy">{{ busy ? 'Saving…' : 'Save' }}</button>
          <button type="button" class="ghost" @click="pwOpen = false">Cancel</button>
        </form>
        <p v-if="pwError" class="error small">{{ pwError }}</p>
      </div>
    </section>
  </template>
  <p v-else-if="!error" class="muted">Reading your account…</p>
</template>
