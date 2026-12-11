<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { confirmNetwork, getNetconf, undoNetwork, Unauthorized, type NetConfig, type NetconfStatus, type NetInterface, type NetTry, type NetworkStatus } from './api'
import { bytes } from './format'
import NetworkDialog from './NetworkDialog.vue'
import { useLive } from './live'

// The network card of the System page: one row per interface with how it
// gets its addresses, the name or Edit opening its settings in a dialog.
// A change waits two minutes for Keep it, else the old settings come back.

const props = defineProps<{ network: NetworkStatus }>()
const emit = defineEmits<{ unauthorized: []; changed: [] }>()

const status = ref<NetconfStatus | null>(null)
const error = ref('')
const busy = ref('')
const now = ref(Date.now() / 1000)
const TOKEN_KEY = 'byonas-net-token'
const token = ref(sessionStorage.getItem(TOKEN_KEY) ?? '')
// Where to keep the change when this address stops answering.
const newAddress = ref('')
const lost = ref(false)
const editing = ref<NetConfig | null>(null)
const showDocker = ref(false)

function fail(e: unknown) {
  if (e instanceof Unauthorized) emit('unauthorized')
  else error.value = (e as Error).message
}

async function load() {
  try {
    status.value = await getNetconf()
    error.value = ''
    lost.value = false
    if (!status.value.pending) forgetToken()
  } catch (e) {
    if (status.value?.pending) lost.value = true
    else fail(e)
  }
}

function forgetToken() {
  token.value = ''
  newAddress.value = ''
  sessionStorage.removeItem(TOKEN_KEY)
}

// Every 2 s while a change waits to be kept, else every 10 s; the clock
// of the countdown ticks every second.
let timer = 0
useLive(load, () => (status.value?.pending ? 2_000 : 10_000))
onMounted(() => {
  timer = window.setInterval(() => (now.value = Date.now() / 1000), 1000)
})
onBeforeUnmount(() => clearInterval(timer))

const left = computed(() => {
  const s = Math.max(0, Math.round((status.value?.pending?.deadline ?? 0) - now.value))
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')}`
})

const shown = computed(() => props.network.interfaces.filter((i) => showDocker.value || !i.docker))
const dockerCount = computed(() => props.network.interfaces.filter((i) => i.docker).length)
const configOf = (name: string) => status.value?.configs.find((c) => c.interface === name)
const addresses = (i: NetInterface) => [...i.addresses].sort((a, b) => Number(a.scope === 'link') - Number(b.scope === 'link'))
const speed = (mbps?: number) => (!mbps ? '' : mbps >= 1000 ? `${mbps / 1000} Gb/s` : `${mbps} Mb/s`)

// The port this browser reaches the NAS through, if it uses an address.
const host = window.location.hostname.replace(/^\[|\]$/g, '')
const viaPort = computed(() => props.network.interfaces.find((i) => i.addresses.some((a) => a.address === host))?.name ?? '')

// How a port gets its addresses, in a word.
function mode(c: NetConfig): string {
  if (!c.stack) return c.editable ? 'Not set up' : ''
  if (c.ipv4.mode === 'dhcp') return 'DHCP'
  if (c.ipv4.mode === 'static' || c.ipv6.mode === 'static') return 'Fixed'
  if (c.ipv6.mode === 'auto') return 'IPv6 only'
  return ''
}

function saved(res: NetTry, next: string) {
  const iface = editing.value!.interface
  token.value = res.token
  sessionStorage.setItem(TOKEN_KEY, res.token)
  // Reached through this port on an address that is going away: the
  // change is kept from the new address.
  if (viaPort.value === iface && next && next !== host) {
    const port = window.location.port ? `:${window.location.port}` : ''
    newAddress.value = `${window.location.protocol}//${next}${port}/#confirm=${res.token}`
  }
  load()
  // networkd or ifup loads the change two seconds from now.
  window.setTimeout(() => emit('changed'), 3500)
}

async function keep() {
  busy.value = 'keep'
  try {
    await confirmNetwork(token.value)
    forgetToken()
    await load()
    emit('changed')
  } catch (e) {
    fail(e)
  } finally {
    busy.value = ''
  }
}

async function undo() {
  busy.value = 'undo'
  try {
    await undoNetwork()
    forgetToken()
    await load()
    emit('changed')
  } catch (e) {
    fail(e)
  } finally {
    busy.value = ''
  }
}
</script>

<template>
  <section class="card">
    <header class="card__head">
      <h2>Network</h2>
      <div class="actions">
        <label v-if="dockerCount" class="check small"><input v-model="showDocker" type="checkbox" /> Docker networks ({{ dockerCount }})</label>
      </div>
    </header>

    <div v-if="error || status?.pending" class="card__body">
      <p v-if="error" class="error" role="alert">{{ error }}</p>
      <div v-if="status?.pending" class="callout callout--warn callout--stack" role="status">
        <strong>The change of {{ status.pending.interface }} goes back in {{ left }} unless you keep it.</strong>
        <span v-if="lost">
          This address no longer answers.
          <template v-if="newAddress">Open <a :href="newAddress">{{ newAddress.split('/#')[0] }}</a> to keep the change there.</template>
          <template v-else>Open byonas on the port's new address to keep the change, or wait: the old settings come back by themselves.</template>
        </span>
        <template v-else-if="status.pending.failed">
          <span>Loading the change failed, so it is not kept: undo it, or wait.</span>
          <pre class="console">{{ status.pending.failed }}</pre>
        </template>
        <span v-else-if="!token">It was made from another browser window; keep it there, or undo it here.</span>
        <span class="actions">
          <button v-if="token && !lost && !status.pending.failed" type="button" class="primary" :disabled="!!busy" @click="keep">Keep it</button>
          <button v-if="!lost" type="button" :disabled="!!busy" @click="undo">Undo now</button>
        </span>
      </div>
    </div>

    <div class="table-wrap">
      <table class="apps">
        <thead>
          <tr>
            <th scope="col">Interface</th>
            <th scope="col">State</th>
            <th scope="col">IP settings</th>
            <th scope="col">Addresses</th>
            <th scope="col" class="num">Speed</th>
            <th scope="col" class="num">MTU</th>
            <th scope="col" class="num">Received</th>
            <th scope="col" class="num">Sent</th>
            <th scope="col"><span class="sr-only">Actions</span></th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="i in shown" :key="i.name">
            <th scope="row">
              <button v-if="configOf(i.name)" type="button" class="linklike mono" :disabled="!!status?.pending" @click="editing = configOf(i.name)!">
                {{ i.name }}
              </button>
              <span v-else class="mono">{{ i.name }}</span>
              <span class="sub">
                {{ i.docker ? 'Docker network' : i.kind }}{{ i.master ? `, in ${i.master}` : '' }}{{ i.name === viaPort ? ', you are connected through it' : '' }}
              </span>
            </th>
            <td><span :class="['badge', i.state === 'up' ? 'ok' : i.state === 'down' ? '' : 'info']">{{ i.state === 'up' ? 'Up' : i.state === 'down' ? 'Down' : i.state }}</span></td>
            <td>
              <template v-if="configOf(i.name)">{{ mode(configOf(i.name)!) || '–' }}</template>
            </td>
            <td>
              <span v-for="a in addresses(i)" :key="a.address" :class="['net-addr', 'mono', 'small', { muted: a.scope === 'link' }]">
                {{ a.address }}/{{ a.prefix }}
              </span>
              <span v-if="!i.addresses.length" class="muted">–</span>
            </td>
            <td class="num">{{ speed(i.speed) || '–' }}</td>
            <td class="num" :title="i.mtu > 1500 ? 'Jumbo frames: every switch and machine on the path needs the same' : undefined">
              {{ i.mtu || '–' }}<span v-if="i.mtu > 1500" class="muted small"> jumbo</span>
            </td>
            <td class="num">{{ bytes(i.rx) }}</td>
            <td class="num">{{ bytes(i.tx) }}</td>
            <td class="row-actions">
              <button v-if="configOf(i.name)" type="button" class="ghost compact" :disabled="!!status?.pending" @click="editing = configOf(i.name)!">
                Edit
              </button>
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <div class="card__body net-facts">
      <p>
        <span class="muted">Gateway</span>
        <template v-if="network.gateways.length">
          <span v-for="g in network.gateways" :key="g.address" class="mono">{{ g.address }} <span class="muted">via {{ g.interface }}</span></span>
        </template>
        <span v-else class="bad-text">none: this machine cannot reach the internet</span>
      </p>
      <p>
        <span class="muted">DNS</span>
        <span v-for="d in network.dns" :key="d" class="mono">{{ d }}</span>
        <span v-if="!network.dns.length" class="bad-text">none</span>
      </p>
    </div>

    <NetworkDialog
      v-if="editing"
      :config="editing"
      :via="editing.interface === viaPort"
      @saved="saved"
      @close="editing = null"
      @unauthorized="emit('unauthorized')"
    />
  </section>
</template>
