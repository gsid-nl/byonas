<script setup lang="ts">
import { Plus } from '@lucide/vue'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import FormField from './components/FormField.vue'
import { Card, CardHeader, CardTitle } from '@/components/ui/card'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import Notice from './components/Notice.vue'
import PageHead from './components/PageHead.vue'
import { ref } from 'vue'
import {
  deletePasskey,
  listPasskeys,
  passkeyRegisterBegin,
  passkeyRegisterFinish,
  passkeysAvailable,
  Unauthorized,
  type PasskeyInfo,
} from './api'
import { cancelled, createPasskey } from './webauthn'
import { useLive } from './live'

// A passkey replaces the password on this NAS: a fingerprint, face or PIN
// on the device instead. It belongs to this address: a passkey made on
// nas.example.org works there and not on the NAS's IP address.

const emit = defineEmits<{ unauthorized: [] }>()

const list = ref<PasskeyInfo[]>([])
const available = ref(false)
const name = ref('')
const error = ref('')
const busy = ref(false)

function fail(e: unknown) {
  if (e instanceof Unauthorized) emit('unauthorized')
  else if (!cancelled(e)) error.value = (e as Error).message
}

async function load() {
  try {
    list.value = await listPasskeys()
    available.value = (await passkeysAvailable()).available && 'PublicKeyCredential' in window
  } catch (e) {
    fail(e)
  }
}

async function add() {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    const begin = await passkeyRegisterBegin()
    const credential = await createPasskey(begin.options)
    await passkeyRegisterFinish(begin.ceremony, name.value.trim(), credential)
    name.value = ''
    await load()
  } catch (e) {
    fail(e)
  } finally {
    busy.value = false
  }
}

async function remove(p: PasskeyInfo) {
  if (!window.confirm(`Remove the passkey "${p.name}"? It will no longer log in.`)) return
  error.value = ''
  try {
    await deletePasskey(p.id)
    await load()
  } catch (e) {
    fail(e)
  }
}

const date = (s?: string) => (s ? new Date(s).toLocaleString() : 'never')

useLive(load, 30_000)

// On a phone every passkey is a block of its own: name and Remove on top.
const ROW = 'max-md:grid max-md:grid-cols-[minmax(0,1fr)_auto] max-md:items-center max-md:gap-x-3 max-md:gap-y-1 max-md:p-4 max-md:[&>td]:p-0!'
</script>

<template>
  <PageHead title="Passkeys">
    <p class="text-muted-foreground">Log in with your fingerprint, face or device PIN instead of your password.</p>
  </PageHead>

  <Card class="gap-0 pb-0">
    <CardHeader class="border-b">
      <CardTitle class="font-semibold">Your passkeys</CardTitle>
    </CardHeader>
    <Table v-if="list.length" class="max-md:block">
      <TableHeader class="max-md:hidden">
        <TableRow>
          <TableHead>Name</TableHead>
          <TableHead class="w-56">Added</TableHead>
          <TableHead class="w-56">Last used</TableHead>
          <TableHead class="w-28"><span class="sr-only">Actions</span></TableHead>
        </TableRow>
      </TableHeader>
      <TableBody class="max-md:block">
        <TableRow v-for="p in list" :key="p.id" :class="ROW">
          <TableCell class="font-semibold">{{ p.name }}</TableCell>
          <TableCell class="max-md:col-span-2"><span class="text-muted-foreground md:hidden">Added </span>{{ date(p.created) }}</TableCell>
          <TableCell class="max-md:col-span-2"><span class="text-muted-foreground md:hidden">Last used </span>{{ date(p.last_used) }}</TableCell>
          <TableCell class="text-right max-md:col-start-2 max-md:row-start-1 max-md:justify-self-end">
            <Button variant="ghost" size="sm" class="text-bad" type="button" @click="remove(p)">Remove</Button>
          </TableCell>
        </TableRow>
      </TableBody>
    </Table>
    <p v-else class="p-8 text-center text-muted-foreground">No passkeys yet.</p>

    <form v-if="available" class="flex flex-wrap items-end gap-3 border-t p-4" @submit.prevent="add">
      <FormField class="min-w-48 flex-1" label="Name for the new passkey">
        <Input v-model="name" maxlength="64" placeholder="for example: laptop, phone" required />
      </FormField>
      <Button type="submit" :disabled="busy">
        <Plus />{{ busy ? 'Waiting for the device…' : 'Add a passkey' }}
      </Button>
    </form>
    <p v-else class="border-t p-4 text-sm text-muted-foreground">
      Passkeys need an address the browser trusts. Open byonas through a name its certificate covers (set in
      <code class="font-mono text-xs">/etc/default/byonas-web</code>), not through its IP address or a self-signed certificate.
    </p>
  </Card>
  <Notice v-if="error" kind="bad">{{ error }}</Notice>
</template>
