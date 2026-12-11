<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { login, passkeyLoginBegin, passkeyLoginFinish, passkeysAvailable } from './api'
import { cancelled, usePasskey } from './webauthn'
import BrandName from './BrandName.vue'
import ThemeSwitch from './ThemeSwitch.vue'

// Log in with a passkey, or with the Linux account of someone in the admin
// group. The password goes to byonasd, which checks it through PAM; byonas
// keeps no passwords.

const emit = defineEmits<{ done: [user: string] }>()

const user = ref('')
const password = ref('')
const error = ref('')
const busy = ref(false)
const passkeys = ref(false)

onMounted(async () => {
  try {
    passkeys.value = (await passkeysAvailable()).available && 'PublicKeyCredential' in window
  } catch {
    passkeys.value = false
  }
})

async function submit() {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    const session = await login(user.value.trim(), password.value)
    password.value = ''
    emit('done', session.user)
  } catch (e) {
    error.value = (e as Error).message
    password.value = ''
  } finally {
    busy.value = false
  }
}

async function withPasskey() {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    const begin = await passkeyLoginBegin()
    const credential = await usePasskey(begin.options)
    const session = await passkeyLoginFinish(begin.ceremony, credential)
    emit('done', session.user)
  } catch (e) {
    if (!cancelled(e)) error.value = (e as Error).message
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <main class="login">
    <ThemeSwitch class="login__theme" />
    <div class="login__panel">
      <h1 class="login__brand"><BrandName large /></h1>
      <div class="card">
        <div class="card__body">
          <template v-if="passkeys">
            <button type="button" class="primary" :disabled="busy" @click="withPasskey">Log in with a passkey</button>
            <p class="or">or with your password</p>
          </template>
          <form @submit.prevent="submit">
            <label class="field">
              User name
              <input v-model="user" name="username" autocomplete="username" autocapitalize="none" spellcheck="false" required autofocus />
            </label>
            <label class="field">
              Password
              <input v-model="password" name="password" type="password" autocomplete="current-password" required />
            </label>
            <button type="submit" :class="{ primary: !passkeys }" :disabled="busy">{{ busy ? 'Checking…' : 'Log in' }}</button>
          </form>
          <p v-if="error" class="error" role="alert">{{ error }}</p>
        </div>
      </div>
      <p class="login__hint">Use the Linux account of a member of the admin group (sudo).</p>
    </div>
  </main>
</template>
