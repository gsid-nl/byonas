<script setup lang="ts">
import { computed, ref } from 'vue'
import { bootWireguard, deleteWireguard, getWireguard, keepWireguard, turnWireguard, Unauthorized, type WgStatus, type WgTunnel } from './api'
import { ago, bytes } from './format'
import Icon from './Icon.vue'
import InstallButton from './InstallButton.vue'
import { useLive } from './live'
import WireguardDialog from './WireguardDialog.vue'

// The WireGuard tunnels of the VPN tab: up or down, at boot or not, and
// whether the other end answers. Turning one on or off waits for this
// page: the NAS undoes it when the answer does not come back.

const emit = defineEmits<{ unauthorized: [] }>()

const status = ref<WgStatus | null>(null)
const error = ref('')
const busy = ref('')
const open = ref<{ mode: 'new' | 'import' | 'edit'; tunnel: WgTunnel | null } | null>(null)

function fail(e: unknown) {
  if (e instanceof Unauthorized) emit('unauthorized')
  else error.value = (e as Error).message
}

async function load() {
  try {
    status.value = await getWireguard()
  } catch (e) {
    fail(e)
  }
}
const live = useLive(load, () => (busy.value || status.value?.tunnels.some((t) => t.pending) ? 2_000 : 5_000))

const names = computed(() => status.value?.tunnels.map((t) => t.name) ?? [])

// A handshake every two minutes while traffic flows; older, or none, and
// the other end does not answer.
function state(t: WgTunnel): { label: string; kind: string; note: string } {
  if (t.failed) return { label: 'Failed', kind: 'bad', note: 'The last start failed: the Services tab shows its log' }
  if (!t.active) return { label: 'Off', kind: '', note: '' }
  const age = t.handshake ? Date.now() / 1000 - t.handshake : Infinity
  if (age < 180) return { label: 'Connected', kind: 'ok', note: '' }
  return { label: 'No answer', kind: 'warn', note: t.handshake ? 'No handshake for a while: is the other end up?' : 'The other end has not answered yet: check its public key, endpoint and this NAS\'s public key there' }
}

async function step(name: string, fn: () => Promise<void>) {
  busy.value = name
  error.value = ''
  try {
    await fn()
  } catch (e) {
    fail(e)
  } finally {
    busy.value = ''
  }
  await live.now()
}

// The answer to the turn came back, so the page still reaches the NAS:
// keep it.
const turn = (t: WgTunnel, on: boolean) =>
  step(t.name, async () => {
    await turnWireguard(t.name, on)
    await keepWireguard(t.name)
  })
const boot = (t: WgTunnel, on: boolean) => step(t.name, () => bootWireguard(t.name, on))

function remove(t: WgTunnel) {
  if (!window.confirm(`Delete tunnel ${t.name}? Its file goes, with the private key: made again, it gets a new key that the other end has to learn.`)) return
  step(t.name, () => deleteWireguard(t.name))
}

function routes(t: WgTunnel) {
  if (!t.peer) return ''
  return t.peer.full ? 'All traffic' : t.peer.allowed_ips.join(', ')
}

async function saved() {
  await live.now()
}
</script>

<template>
  <section class="card">
    <header class="card__head">
      <h2>WireGuard</h2>
      <div v-if="status?.installed" class="actions">
        <button type="button" class="compact" @click="open = { mode: 'import', tunnel: null }"><Icon name="download" />Import file</button>
        <button type="button" class="compact" @click="open = { mode: 'new', tunnel: null }"><Icon name="plus" />New tunnel</button>
      </div>
    </header>

    <div v-if="error || (status && !status.installed)" class="card__body">
      <pre v-if="error" class="error console" role="alert">{{ error }}</pre>
      <div v-if="status && !status.installed" class="callout">
        <p>WireGuard is not installed. byonas needs its tools to make and run tunnels.</p>
        <InstallButton name="wireguard-tools" @done="load">wireguard-tools</InstallButton>
      </div>
    </div>

    <div v-if="status?.installed && !status.tunnels.length" class="card__body">
      <p class="muted">
        No tunnels yet. Import the file a VPN provider or the other end gave you, or fill one in: this NAS then connects to that server as a client.
      </p>
    </div>

    <div v-if="status?.tunnels.length" class="table-wrap">
      <table class="apps">
        <thead>
          <tr>
            <th scope="col">Tunnel</th>
            <th scope="col">State</th>
            <th scope="col">Last handshake</th>
            <th scope="col" class="num">Received</th>
            <th scope="col" class="num">Sent</th>
            <th scope="col">At boot</th>
            <th scope="col"><span class="sr-only">Actions</span></th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="t in status.tunnels" :key="t.name">
            <th scope="row">
              <button v-if="t.file" type="button" class="linklike mono" @click="open = { mode: 'edit', tunnel: t }">{{ t.name }}</button>
              <span v-else class="mono">{{ t.name }}</span>
              <span class="sub">
                <template v-if="t.peer">{{ t.peer.endpoint }}, {{ routes(t) }}</template>
                <template v-else-if="t.why">{{ t.why }}</template>
              </span>
            </th>
            <td>
              <span :class="['badge', state(t).kind]" :title="state(t).note || undefined">{{ state(t).label }}</span>
              <span v-if="t.pending" class="muted small"> waiting for this page</span>
            </td>
            <td>{{ t.handshake ? ago(t.handshake) : t.active ? 'never' : '–' }}</td>
            <td class="num">{{ t.active ? bytes(t.rx) : '–' }}</td>
            <td class="num">{{ t.active ? bytes(t.tx) : '–' }}</td>
            <td>
              <label v-if="t.file" class="check small">
                <input type="checkbox" :checked="t.boot" :disabled="!!busy" @change="boot(t, ($event.target as HTMLInputElement).checked)" />
                <span class="sr-only">Start {{ t.name }} at boot</span>
              </label>
            </td>
            <td class="row-actions">
              <template v-if="t.file">
                <button v-if="!t.active" type="button" class="compact" :disabled="!!busy" @click="turn(t, true)"><Icon name="play" />Turn on</button>
                <button v-else type="button" class="compact" :disabled="!!busy" @click="turn(t, false)"><Icon name="stop" />Turn off</button>
                <button type="button" class="ghost compact" @click="open = { mode: 'edit', tunnel: t }">Edit</button>
                <button v-if="!t.active" type="button" class="ghost compact danger" :disabled="!!busy" @click="remove(t)">Delete</button>
              </template>
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <WireguardDialog
      v-if="open && status"
      :mode="open.mode"
      :tunnel="open.tunnel"
      :names="names"
      :resolvconf="status.resolvconf"
      @close="open = null"
      @saved="saved"
      @unauthorized="emit('unauthorized')"
    />
  </section>
</template>
