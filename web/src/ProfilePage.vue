<script setup lang="ts">
import { ref } from 'vue'
import { getProfile, getSmb, setSmbPassword, Unauthorized, type Profile, type SmbUser } from './api'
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
        <p class="muted small">
          This is a Linux account of this machine. Its name and login password are changed over SSH, with
          <code>chfn</code> and <code>passwd</code>.
        </p>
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
