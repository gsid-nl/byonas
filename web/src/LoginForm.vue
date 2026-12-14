<script setup lang="ts">
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import FormField from './components/FormField.vue'
import { Card, CardContent } from '@/components/ui/card'
import Notice from './components/Notice.vue'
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
  <main class="grid min-h-dvh place-items-center px-4 py-8">
    <ThemeSwitch class="fixed top-4 right-4" />
    <div class="grid w-full max-w-sm gap-7">
      <h1 class="text-center"><BrandName large /></h1>
      <Card>
        <CardContent class="grid gap-5">
          <template v-if="passkeys">
            <Button type="button" class="w-full" :disabled="busy" @click="withPasskey">Log in with a passkey</Button>
            <p class="flex items-center gap-3 text-xs text-muted-foreground before:h-px before:flex-1 before:bg-border after:h-px after:flex-1 after:bg-border">
              or with your password
            </p>
          </template>
          <form class="grid gap-4" @submit.prevent="submit">
            <FormField label="User name">
              <Input v-model="user" name="username" autocomplete="username" autocapitalize="none" spellcheck="false" required autofocus />
            </FormField>
            <FormField label="Password">
              <Input v-model="password" name="password" type="password" autocomplete="current-password" required />
            </FormField>
            <Button :variant="passkeys ? 'outline' : 'default'" type="submit" class="w-full" :disabled="busy">{{ busy ? 'Checking…' : 'Log in' }}</Button>
          </form>
          <Notice v-if="error" kind="bad">{{ error }}</Notice>
        </CardContent>
      </Card>
      <p class="text-center text-sm text-muted-foreground">Use the Linux account of a member of the admin group (sudo).</p>
    </div>
  </main>
</template>
