<script setup lang="ts">
import { computed, ref } from 'vue'
import { bootWireguard, deleteWireguard, getWireguard, keepWireguard, turnWireguard, Unauthorized, type WgStatus, type WgTunnel } from './api'
import { ago, bytes } from './format'
import { Download, Play, Plus, Square } from '@lucide/vue'
import { Button } from '@/components/ui/button'
import { Card, CardAction, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Switch } from '@/components/ui/switch'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { cn } from '@/lib/utils'
import Notice from './components/Notice.vue'
import StateBadge, { type StateKind } from './components/StateBadge.vue'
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
function state(t: WgTunnel): { label: string; kind: StateKind; note: string } {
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

const sub = 'block text-xs font-normal text-muted-foreground'
// On a phone every row is a block of its own: name and state on top.
const row = 'max-md:grid max-md:grid-cols-[minmax(0,1fr)_auto] max-md:gap-x-3 max-md:gap-y-1.5 max-md:p-4 max-md:[&>td]:p-0!'
const numName = 'text-muted-foreground md:hidden'
</script>

<template>
  <Card class="gap-0 pb-0">
    <CardHeader class="border-b">
      <CardTitle class="font-semibold">WireGuard</CardTitle>
      <CardAction v-if="status?.installed" class="flex flex-wrap justify-end gap-2">
        <Button variant="outline" size="sm" @click="open = { mode: 'import', tunnel: null }"><Download />Import file</Button>
        <Button variant="outline" size="sm" @click="open = { mode: 'new', tunnel: null }"><Plus />New tunnel</Button>
      </CardAction>
    </CardHeader>

    <CardContent v-if="error || (status && !status.installed)" class="grid gap-3 py-4">
      <Notice v-if="error" kind="bad"><pre class="font-mono text-xs whitespace-pre-wrap">{{ error }}</pre></Notice>
      <Notice v-if="status && !status.installed">
        <p>WireGuard is not installed. byonas needs its tools to make and run tunnels.</p>
        <InstallButton name="wireguard-tools" @done="load">wireguard-tools</InstallButton>
      </Notice>
    </CardContent>

    <p v-if="status?.installed && !status.tunnels.length" class="p-4 text-muted-foreground">
      No tunnels yet. Import the file a VPN provider or the other end gave you, or fill one in: this NAS then connects to that server as a client.
    </p>

    <Table v-if="status?.tunnels.length" class="max-md:block">
      <TableHeader class="max-md:hidden">
        <TableRow>
          <TableHead class="w-full">Tunnel</TableHead>
          <TableHead>State</TableHead>
          <TableHead>Last handshake</TableHead>
          <TableHead class="text-right">Received</TableHead>
          <TableHead class="text-right">Sent</TableHead>
          <TableHead>At boot</TableHead>
          <TableHead><span class="sr-only">Actions</span></TableHead>
        </TableRow>
      </TableHeader>
      <TableBody class="max-md:block">
        <TableRow v-for="t in status.tunnels" :key="t.name" :class="row">
          <TableCell>
            <Button v-if="t.file" variant="link" class="h-auto p-0 font-mono font-semibold" @click="open = { mode: 'edit', tunnel: t }">{{ t.name }}</Button>
            <span v-else class="font-mono font-semibold">{{ t.name }}</span>
            <span :class="cn(sub, 'break-all')">
              <template v-if="t.peer">{{ t.peer.endpoint }}, {{ routes(t) }}</template>
              <template v-else-if="t.why">{{ t.why }}</template>
            </span>
          </TableCell>
          <TableCell class="whitespace-nowrap max-md:col-start-2 max-md:row-start-1">
            <StateBadge :kind="state(t).kind" :title="state(t).note || undefined">{{ state(t).label }}</StateBadge>
            <span v-if="t.pending" :class="cn(sub, 'mt-0.5')">waiting for this page</span>
          </TableCell>
          <TableCell class="whitespace-nowrap max-md:col-span-2 max-md:text-sm">
            <span :class="numName">Last handshake </span>{{ t.handshake ? ago(t.handshake) : t.active ? 'never' : '–' }}
          </TableCell>
          <TableCell class="text-right whitespace-nowrap tabular-nums max-md:text-left max-md:text-sm"><span :class="numName">Received </span>{{ t.active ? bytes(t.rx) : '–' }}</TableCell>
          <TableCell class="text-right whitespace-nowrap tabular-nums max-md:text-left max-md:text-sm"><span :class="numName">Sent </span>{{ t.active ? bytes(t.tx) : '–' }}</TableCell>
          <TableCell class="max-md:col-span-2">
            <label v-if="t.file" class="flex items-center gap-2 text-sm">
              <Switch :model-value="t.boot" :disabled="!!busy" :aria-label="`Start ${t.name} at boot`" @update:model-value="(v: boolean) => boot(t, v)" />
              <span class="md:hidden">Start at boot</span>
            </label>
          </TableCell>
          <TableCell class="max-md:col-span-2">
            <div v-if="t.file" class="flex justify-end gap-1 max-md:justify-start">
              <Button v-if="!t.active" variant="outline" size="sm" :disabled="!!busy" @click="turn(t, true)"><Play />Turn on</Button>
              <Button v-else variant="outline" size="sm" :disabled="!!busy" @click="turn(t, false)"><Square />Turn off</Button>
              <Button variant="ghost" size="sm" @click="open = { mode: 'edit', tunnel: t }">Edit</Button>
              <Button v-if="!t.active" variant="ghost" size="sm" class="text-bad" :disabled="!!busy" @click="remove(t)">Delete</Button>
            </div>
          </TableCell>
        </TableRow>
      </TableBody>
    </Table>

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
  </Card>
</template>
