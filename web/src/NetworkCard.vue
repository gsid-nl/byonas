<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { confirmNetwork, getNetconf, releaseNetwork, undoNetwork, Unauthorized, type NetConfig, type NetconfStatus, type NetInterface, type NetTry, type NetworkStatus } from './api'
import { bytes } from './format'
import { Plus } from '@lucide/vue'
import { Button } from '@/components/ui/button'
import { Card, CardAction, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Checkbox } from '@/components/ui/checkbox'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { cn } from '@/lib/utils'
import LogView from './components/LogView.vue'
import Notice from './components/Notice.vue'
import StateBadge from './components/StateBadge.vue'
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

const sub = 'block text-xs font-normal text-muted-foreground'
// On a phone a number gets its name in front, as its column head is gone.
const num = 'text-right whitespace-nowrap tabular-nums max-xl:text-left max-xl:text-sm'
const numName = 'text-muted-foreground xl:hidden'
</script>

<template>
  <Card class="gap-0 pb-0">
    <CardHeader class="border-b">
      <CardTitle class="font-semibold">Network</CardTitle>
      <CardAction class="flex flex-wrap items-center justify-end gap-3">
        <label v-if="dockerCount" class="flex items-center gap-2 text-xs"><Checkbox v-model="showDocker" /> Docker networks ({{ dockerCount }})</label>
        <Button
          variant="outline"
          size="sm"
          :disabled="free.length < 2 || !!status?.pending"
          :title="free.length < 2 ? 'A bond needs two ports that byonas can set up and that are in no bond' : undefined"
          @click="newBond"
        >
          <Plus />New bond
        </Button>
      </CardAction>
    </CardHeader>

    <CardContent v-if="error || status?.pending || twice.length" class="grid gap-3 border-b py-4">
      <Notice v-if="error" kind="bad">{{ error }}</Notice>
      <Notice v-if="status?.pending" kind="warn" role="status" :title="`The change of ${status.pending.interface} goes back in ${left} unless you keep it.`">
        <p v-if="lost">
          This address no longer answers.
          <template v-if="newAddress">Open <a :href="newAddress" class="text-primary underline">{{ newAddress.split('/#')[0] }}</a> to keep the change there.</template>
          <template v-else>Open byonas on the port's new address to keep the change, or wait: the old settings come back by themselves.</template>
        </p>
        <template v-else-if="status.pending.failed">
          <p>Loading the change failed, so it is not kept: undo it, or wait.</p>
          <LogView>{{ status.pending.failed }}</LogView>
        </template>
        <p v-else-if="!token">It was made from another browser window; keep it there, or undo it here.</p>
        <div class="flex flex-wrap gap-2">
          <Button v-if="token && !lost && !status.pending.failed" size="sm" :disabled="!!busy" @click="keep">Keep it</Button>
          <Button v-if="!lost" variant="outline" size="sm" :disabled="!!busy" @click="undo">Undo now</Button>
        </div>
      </Notice>
      <Notice v-for="c in twice" :key="c.interface" kind="warn" role="status" :title="`${c.interface} is set up twice: by ${BY[c.stack] ?? c.stack} and by NetworkManager.`">
        <p>
          {{ BY[c.stack] ?? c.stack }}: {{ how(c) }}<template v-if="c.file">, from <span class="font-mono">{{ c.file }}</span></template>. NetworkManager:
          {{ how(c.also![0]) }}<template v-if="c.also![0].connection">, connection “{{ c.also![0].connection }}”</template>.
        </p>
        <p>
          Each asks for its own address and sets its own default route<template v-if="routeWords(c)"> ({{ routeWords(c) }})</template>, and they can take the
          port's settings from each other.
        </p>
        <div>
          <Button size="sm" :disabled="!!busy || !!status?.pending" @click="release(c)">
            {{ busy === 'release' ? 'Working…' : `Leave ${c.interface} to ${BY[c.stack] ?? c.stack}` }}
          </Button>
        </div>
        <p class="text-xs text-muted-foreground">
          NetworkManager then leaves this port alone (a file of byonas in /etc/NetworkManager/conf.d), and its default route goes. Unless you keep it, the
          change goes back after two minutes.
        </p>
      </Notice>
    </CardContent>

    <!-- On a phone every interface is a block of its own instead of a row. -->
    <Table class="max-xl:block">
      <TableHeader class="max-xl:hidden">
        <TableRow>
          <TableHead class="w-36">Interface</TableHead>
          <TableHead class="w-24">State</TableHead>
          <TableHead class="w-28">IP settings</TableHead>
          <TableHead>Addresses</TableHead>
          <TableHead class="w-24 text-right">Speed</TableHead>
          <TableHead class="w-28 text-right">MTU</TableHead>
          <TableHead class="w-24 text-right">Received</TableHead>
          <TableHead class="w-24 text-right">Sent</TableHead>
          <TableHead class="w-20"><span class="sr-only">Actions</span></TableHead>
        </TableRow>
      </TableHeader>
      <TableBody class="max-xl:block">
        <TableRow
          v-for="i in shown"
          :key="i.name"
          class="max-xl:grid max-xl:grid-cols-[minmax(0,1fr)_auto] max-xl:gap-x-3 max-xl:gap-y-1.5 max-xl:p-4 max-xl:[&>td]:p-0!"
        >
          <TableCell>
            <Button v-if="configOf(i.name)" variant="link" class="h-auto p-0 font-mono font-semibold" :disabled="!!status?.pending" @click="open(i.name)">
              {{ i.name }}
            </Button>
            <span v-else class="font-mono font-semibold">{{ i.name }}</span>
            <span :class="sub">
              <template v-if="configOf(i.name)?.bond"
                >Bond, {{ BOND_WORDS[configOf(i.name)!.bond!.mode] ?? configOf(i.name)!.bond!.mode }}: {{ configOf(i.name)!.bond!.ports.join(', ') }}</template
              >
              <template v-else>{{ i.docker ? 'Docker network' : i.kind }}{{ i.master ? `, in ${i.master}` : '' }}</template
              >{{ i.name === viaPort ? ', you are connected through it' : '' }}<span v-if="configOf(i.name)?.also?.length" class="text-bad">, set up twice</span>
            </span>
          </TableCell>
          <TableCell class="max-xl:col-start-2 max-xl:row-start-1 max-xl:justify-self-end">
            <StateBadge :kind="i.state === 'up' ? 'ok' : i.state === 'down' ? '' : 'info'">{{ i.state === 'up' ? 'Up' : i.state === 'down' ? 'Down' : i.state }}</StateBadge>
          </TableCell>
          <TableCell class="max-xl:col-span-2 max-xl:text-sm">
            <template v-if="configOf(i.name)">{{ mode(configOf(i.name)!) || '–' }}</template>
          </TableCell>
          <TableCell class="max-xl:col-span-2">
            <span v-for="a in addresses(i)" :key="a.address" :class="cn('block font-mono text-xs break-all', { 'text-muted-foreground': a.scope === 'link' })">
              {{ a.address }}/{{ a.prefix }}
            </span>
            <span v-if="!i.addresses.length" class="text-muted-foreground">–</span>
          </TableCell>
          <TableCell :class="num"><span :class="numName">Speed </span>{{ speed(i.speed) || '–' }}</TableCell>
          <TableCell :class="num" :title="i.mtu > 1500 ? 'Jumbo frames: every switch and machine on the path needs the same' : undefined">
            <span :class="numName">MTU </span>{{ i.mtu || '–' }}<span v-if="i.mtu > 1500" class="text-xs text-muted-foreground"> jumbo</span>
          </TableCell>
          <TableCell :class="num"><span :class="numName">Received </span>{{ bytes(i.rx) }}</TableCell>
          <TableCell :class="num"><span :class="numName">Sent </span>{{ bytes(i.tx) }}</TableCell>
          <TableCell class="text-right max-xl:col-span-2 max-xl:text-left">
            <Button v-if="configOf(i.name) && !configOf(i.name)!.master" variant="ghost" size="sm" class="max-xl:-ml-2.5" :disabled="!!status?.pending" @click="open(i.name)">
              Edit
            </Button>
          </TableCell>
        </TableRow>
      </TableBody>
    </Table>

    <dl class="grid grid-cols-[5rem_minmax(0,1fr)] gap-x-4 gap-y-2 border-t p-4 text-sm">
      <dt class="text-muted-foreground">Gateway</dt>
      <dd class="grid gap-1">
        <template v-if="network.gateways.length">
          <span v-for="g in network.gateways" :key="`${g.family} ${g.address} ${g.interface} ${g.metric}`">
            <span class="font-mono break-all">{{ g.address }}</span>
            <span class="text-muted-foreground">
              via {{ g.interface }}<template v-if="routeBy(g)">, set by {{ routeBy(g) }}</template><template v-if="network.gateways.length > 1">, metric {{ g.metric }}</template>
            </span>
          </span>
        </template>
        <span v-else class="text-bad">none: this machine cannot reach the internet</span>
      </dd>
      <dt class="text-muted-foreground">DNS</dt>
      <dd class="grid gap-1">
        <span v-for="d in network.dns" :key="d" class="font-mono break-all">{{ d }}</span>
        <span v-if="!network.dns.length" class="text-bad">none</span>
      </dd>
    </dl>

    <NetworkDialog
      v-if="editing"
      :config="editing"
      :candidates="candidates"
      :via="editing.interface === viaPort || !!editing.bond?.ports.includes(viaPort)"
      @saved="saved"
      @close="editing = null"
      @unauthorized="emit('unauthorized')"
    />
  </Card>
</template>
