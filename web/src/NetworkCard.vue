<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { confirmNetwork, getNetconf, releaseNetwork, undoNetwork, Unauthorized, type NetConfig, type NetconfStatus, type NetInterface, type NetTry, type NetworkStatus } from './api'
import { bytes } from './format'
import Icon from './Icon.vue'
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
  if (c.master) return `Port of ${c.master}`
  if (!c.stack) return c.editable ? 'Not set up' : ''
  if (c.ipv4.mode === 'dhcp') return 'DHCP'
  if (c.ipv4.mode === 'static' || c.ipv6.mode === 'static') return 'Fixed'
  if (c.ipv6.mode === 'auto') return 'IPv6 only'
  return ''
}

// A port of a bond opens the bond.
function open(name: string) {
  const c = configOf(name)
  if (!c) return
  editing.value = c.master ? (configOf(c.master) ?? c) : c
}

// The ports a bond may have: its own and those set up by byonas and in
// no bond.
const free = computed(() => status.value?.configs.filter((c) => c.kind !== 'bond' && !c.master && c.editable) ?? [])
const candidates = computed(() => {
  const e = editing.value
  if (e?.kind !== 'bond') return []
  return [...(status.value?.configs.filter((c) => c.master === e.interface) ?? []), ...free.value]
})

function newBond() {
  const used = new Set(status.value?.configs.map((c) => c.interface))
  let n = 0
  while (used.has(`bond${n}`)) n++
  // The bond takes over the addresses of the port this browser uses, or
  // of the first one that has any.
  const seed = free.value.find((c) => c.interface === viaPort.value) ?? free.value.find((c) => c.stack)
  editing.value = {
    interface: `bond${n}`,
    kind: 'bond',
    stack: '',
    editable: true,
    bond: { mode: 'active-backup', ports: [] },
    ipv4: seed ? seed.ipv4 : { mode: 'dhcp', addresses: [] },
    ipv6: seed ? seed.ipv6 : { mode: 'auto', addresses: [] },
    dns: seed?.dns ?? [],
    mtu: seed?.mtu,
  }
}

// What set a port or a route up, in words.
const BY: Record<string, string> = {
  networkd: 'systemd-networkd',
  netplan: 'netplan',
  ifupdown: 'ifupdown',
  networkmanager: 'NetworkManager',
  ra: 'a router advertisement',
}

// The ports two programs set up at once.
const twice = computed(() => status.value?.configs.filter((c) => c.also?.length) ?? [])

// How one program sets a port up, in a few words.
function how(c: NetConfig): string {
  const v4 = c.ipv4.mode === 'dhcp' ? 'DHCP' : c.ipv4.mode === 'static' ? `fixed ${c.ipv4.addresses.join(', ')}` : ''
  const v6 =
    c.ipv6.mode === 'auto' ? 'IPv6 automatic' : c.ipv6.mode === 'dhcp' ? 'DHCPv6' : c.ipv6.mode === 'static' ? `IPv6 fixed ${c.ipv6.addresses.join(', ')}` : ''
  return [v4, v6].filter(Boolean).join(', ') || 'no addresses'
}

// The IPv4 default routes of a port, with what set each.
const routeWords = (c: NetConfig) =>
  (c.routes ?? [])
    .filter((r) => r.family === 'inet')
    .map((r) => `${BY[r.by] ?? 'another program'} with metric ${r.metric}`)
    .join(' and ')

// What set a gateway, from the routes of its port.
function routeBy(g: NetworkStatus['gateways'][number]): string {
  const r = configOf(g.interface)?.routes?.find((x) => x.gateway === g.address && x.family === g.family && x.metric === g.metric)
  return r?.by ? (BY[r.by] ?? r.by) : ''
}

async function release(c: NetConfig) {
  busy.value = 'release'
  error.value = ''
  try {
    saved(await releaseNetwork(c.interface), '', [c.interface])
  } catch (e) {
    fail(e)
  } finally {
    busy.value = ''
  }
}

const BOND_WORDS: Record<string, string> = { 'active-backup': 'active-backup', '802.3ad': 'LACP', 'balance-alb': 'balance-alb' }

function saved(res: NetTry, next: string, touched: string[]) {
  token.value = res.token
  sessionStorage.setItem(TOKEN_KEY, res.token)
  // Reached through this port on an address that is going away: the
  // change is kept from the new address.
  if (touched.includes(viaPort.value) && next && next !== host) {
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
        <button
          type="button"
          class="compact"
          :disabled="free.length < 2 || !!status?.pending"
          :title="free.length < 2 ? 'A bond needs two ports that byonas can set up and that are in no bond' : undefined"
          @click="newBond"
        >
          <Icon name="plus" />New bond
        </button>
        <label v-if="dockerCount" class="check small"><input v-model="showDocker" type="checkbox" /> Docker networks ({{ dockerCount }})</label>
      </div>
    </header>

    <div v-if="error || status?.pending || twice.length" class="card__body">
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
      <div v-for="c in twice" :key="c.interface" class="callout callout--warn callout--stack" role="status">
        <strong>{{ c.interface }} is set up twice: by {{ BY[c.stack] ?? c.stack }} and by NetworkManager.</strong>
        <span>
          {{ BY[c.stack] ?? c.stack }}: {{ how(c) }}<template v-if="c.file">, from <span class="mono">{{ c.file }}</span></template>.
          NetworkManager: {{ how(c.also![0]) }}<template v-if="c.also![0].connection">, connection “{{ c.also![0].connection }}”</template>.
        </span>
        <span>
          Each asks for its own address and sets its own default route<template v-if="routeWords(c)"> ({{ routeWords(c) }})</template>, and they can take
          the port's settings from each other.
        </span>
        <span class="actions">
          <button type="button" class="primary" :disabled="!!busy || !!status?.pending" @click="release(c)">
            {{ busy === 'release' ? 'Working…' : `Leave ${c.interface} to ${BY[c.stack] ?? c.stack}` }}
          </button>
        </span>
        <span class="muted small">
          NetworkManager then leaves this port alone (a file of byonas in /etc/NetworkManager/conf.d), and its default route goes. Unless you keep it, the change goes back
          after two minutes.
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
              <button v-if="configOf(i.name)" type="button" class="linklike mono" :disabled="!!status?.pending" @click="open(i.name)">
                {{ i.name }}
              </button>
              <span v-else class="mono">{{ i.name }}</span>
              <span class="sub">
                <template v-if="configOf(i.name)?.bond">Bond, {{ BOND_WORDS[configOf(i.name)!.bond!.mode] ?? configOf(i.name)!.bond!.mode }}: {{ configOf(i.name)!.bond!.ports.join(', ') }}</template>
                <template v-else>{{ i.docker ? 'Docker network' : i.kind }}{{ i.master ? `, in ${i.master}` : '' }}</template>{{ i.name === viaPort ? ', you are connected through it' : '' }}<span v-if="configOf(i.name)?.also?.length" class="bad-text">, set up twice</span>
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
              <button v-if="configOf(i.name) && !configOf(i.name)!.master" type="button" class="ghost compact" :disabled="!!status?.pending" @click="open(i.name)">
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
          <span v-for="g in network.gateways" :key="`${g.family} ${g.address} ${g.interface} ${g.metric}`" class="mono">
            {{ g.address }}
            <span class="muted">
              via {{ g.interface }}<template v-if="routeBy(g)">, set by {{ routeBy(g) }}</template><template v-if="network.gateways.length > 1">, metric {{ g.metric }}</template>
            </span>
          </span>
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
      :candidates="candidates"
      :via="editing.interface === viaPort || !!editing.bond?.ports.includes(viaPort)"
      @saved="saved"
      @close="editing = null"
      @unauthorized="emit('unauthorized')"
    />
  </section>
</template>
