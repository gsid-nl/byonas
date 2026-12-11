<script setup lang="ts">
import { ref } from 'vue'
import { login } from './api'

// Log in with the Linux account of someone in the admin group. The password
// goes to byonasd, which checks it through PAM; byonas keeps no passwords.

const emit = defineEmits<{ done: [user: string] }>()

const user = ref('')
const password = ref('')
const error = ref('')
const busy = ref(false)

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
</script>

<template>
  <main class="login">
    <h1><span class="brand">byonas</span></h1>
    <form @submit.prevent="submit">
      <label>
        User name
        <input v-model="user" name="username" autocomplete="username" autocapitalize="none" spellcheck="false" required autofocus />
      </label>
      <label>
        Password
        <input v-model="password" name="password" type="password" autocomplete="current-password" required />
      </label>
      <p v-if="error" class="login__error" role="alert">{{ error }}</p>
      <button type="submit" class="primary" :disabled="busy">{{ busy ? 'Checking…' : 'Log in' }}</button>
    </form>
    <p class="login__hint">Use the Linux account of a member of the admin group (sudo).</p>
  </main>
</template>
