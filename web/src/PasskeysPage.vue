<script setup lang="ts">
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
import Icon from './Icon.vue'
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
</script>

<template>
  <header class="page__head">
    <div>
      <h1>Passkeys</h1>
      <p>Log in with your fingerprint, face or device PIN instead of your password.</p>
    </div>
  </header>

  <section class="card">
    <header class="card__head"><h2>Your passkeys</h2></header>
    <div v-if="list.length" class="table-wrap">
      <table>
        <thead>
          <tr>
            <th scope="col">Name</th>
            <th scope="col">Added</th>
            <th scope="col">Last used</th>
            <th scope="col"><span class="sr-only">Actions</span></th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="p in list" :key="p.id">
            <th scope="row">{{ p.name }}</th>
            <td>{{ date(p.created) }}</td>
            <td>{{ date(p.last_used) }}</td>
            <td class="num"><button type="button" class="danger compact" @click="remove(p)">Remove</button></td>
          </tr>
        </tbody>
      </table>
    </div>
    <p v-else class="empty">No passkeys yet.</p>

    <form v-if="available" class="card__body card__foot form-row" @submit.prevent="add">
      <label class="field field--grow">
        Name for the new passkey
        <input v-model="name" maxlength="64" placeholder="for example: laptop, phone" required />
      </label>
      <button type="submit" class="primary" :disabled="busy">
        <Icon name="plus" />{{ busy ? 'Waiting for the device…' : 'Add a passkey' }}
      </button>
    </form>
    <p v-else class="card__body card__foot muted">
      Passkeys need an address the browser trusts. Open byonas through a name its certificate covers (set in
      /etc/default/byonas-web), not through its IP address or a self-signed certificate.
    </p>
  </section>
  <p v-if="error" class="error" role="alert">{{ error }}</p>
</template>
