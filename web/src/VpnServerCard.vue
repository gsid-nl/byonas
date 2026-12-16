<script setup lang="ts">
import { computed, ref } from 'vue'
import { Play, Plus, Settings2, Square } from '@lucide/vue'
import { Button } from '@/components/ui/button'
import { Card, CardAction, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { cn } from '@/lib/utils'
import Notice from './components/Notice.vue'
import StateBadge, { type StateKind } from './components/StateBadge.vue'
import { getVpnServer, removeVpnDevice, turnVpnServer, Unauthorized, type VpnDevice, type VpnServer } from './api'
import { ago, bytes } from './format'
import InstallButton from './InstallButton.vue'
import { useLive } from './live'
import VpnDeviceDialog from './VpnDeviceDialog.vue'
import VpnServerDialog from './VpnServerDialog.vue'

// The NAS as the end that phones and laptops connect to from outside.

const emit = defineEmits<{ unauthorized: [] }>()

const status = ref<VpnServer | null>(null)
const error = ref('')
const busy = ref(false)
const settings = ref(false)
// A device to add (null) or to give a new code.
const device = ref<{ renew: VpnDevice | null } | null>(null)

function fail(e: unknown) {
  if (e instanceof Unauthorized) emit('unauthorized')
  else error.value = (e as Error).message
}

async function load() {
  try {
    status.value = await getVpnServer()
  } catch (e) {
    fail(e)
  }
}
const live = useLive(load, 5_000)

// The first time, the QR code is what comes next: ask for the device.
async function saved() {
  const first = !status.value?.set_up
  await live.now()
  if (first && status.value?.active) device.value = { renew: null }
}

async function step(fn: () => Promise<void>) {
  busy.value = true
  error.value = ''
  try {
    await fn()
  } catch (e) {
    fail(e)
  } finally {
    busy.value = false
  }
  await live.now()
}

function turnOff() {
  if (window.confirm('Turn the VPN off? Devices outside lose the connection to home at once. Are you connected through it yourself now, then this page goes too.')) step(() => turnVpnServer(false))
}

function remove(d: VpnDevice) {
  if (window.confirm(`Remove ${d.name}? It can no longer connect, starting now.`)) step(() => removeVpnDevice(d.name))
}

// WireGuard says nothing while there is no traffic; with traffic there is a
// handshake every two minutes.
function state(d: VpnDevice): { label: string; kind: StateKind } {
  if (agentOf(d)?.error) return { label: 'Error', kind: 'bad' }
  if (d.waiting) return { label: 'Waiting', kind: 'warn' }
  if (d.handshake && Date.now() / 1000 - d.handshake < 180) return { label: 'Connected', kind: 'ok' }
  if (d.agent && agentOf(d)?.off) return { label: 'Switched off', kind: '' }
  if (d.agent) return { label: agentOf(d)?.home ? 'At home' : 'Away', kind: '' }
  return d.handshake ? { label: 'Away', kind: '' } : { label: 'Never seen', kind: 'warn' }
}

// How the VPN goes on a machine with the byonas agent, which it says itself.
// What it said last counts for a few minutes: then it is asleep, or away.
function agentOf(d: VpnDevice) {
  const a = d.agent ? status.value?.agents[d.agent] : undefined
  return a?.seen && Date.now() - Date.parse(a.seen) < 180_000 ? a.state : undefined
}

const server = computed<{ label: string; kind: StateKind }>(() => {
  if (status.value?.active) return { label: 'On', kind: 'ok' }
  return status.value?.failed ? { label: 'Failed', kind: 'bad' } : { label: 'Off', kind: '' }
})
// Nobody ever came in: most likely the router does not send the port on.
const unseen = computed(() => !!status.value?.active && !status.value.devices.some((d) => d.handshake))

const url = computed(() => `https://${status.value?.address}${window.location.port ? `:${window.location.port}` : ''}/`)
const GUIDE = 'https://github.com/gsid-nl/byonas/blob/main/docs/vpn.md'

const code = 'font-mono text-[0.9em] break-all'
const sub = 'block text-xs font-normal text-muted-foreground'
const row = 'max-md:grid max-md:grid-cols-[minmax(0,1fr)_auto] max-md:gap-x-3 max-md:gap-y-1.5 max-md:p-4 max-md:[&>td]:p-0!'
</script>

<template>
  <Card class="gap-0 pb-0">
    <CardHeader class="border-b">
      <CardTitle class="flex flex-wrap items-center gap-2 font-semibold">
        From outside to this NAS
        <StateBadge v-if="status?.set_up" :kind="server.kind">{{ server.label }}</StateBadge>
      </CardTitle>
      <CardDescription>Your phone and laptop reach home from anywhere, through WireGuard.</CardDescription>
      <CardAction v-if="status?.installed && status.set_up" class="flex flex-wrap justify-end gap-2">
        <Button variant="outline" size="sm" :disabled="busy" @click="settings = true"><Settings2 />Settings</Button>
        <Button v-if="status.active" variant="outline" size="sm" :disabled="busy" @click="turnOff"><Square />Turn off</Button>
        <Button v-else variant="outline" size="sm" :disabled="busy" @click="step(() => turnVpnServer(true))"><Play />Turn on</Button>
        <Button size="sm" :disabled="busy" @click="device = { renew: null }"><Plus />Add device</Button>
      </CardAction>
    </CardHeader>

    <CardContent v-if="status" class="grid gap-3 py-4">
      <Notice v-if="error" kind="bad"><pre class="font-mono text-xs whitespace-pre-wrap">{{ error }}</pre></Notice>
      <Notice v-if="!status.installed">
        <p>This needs WireGuard's tools and iptables, both from Debian.</p>
        <InstallButton name="wireguard-server" label="what it needs" @done="load">wireguard-tools iptables</InstallButton>
      </Notice>
      <template v-else-if="!status.set_up">
        <p>
          Each device gets a code to scan in the WireGuard app, and is then at home wherever it is. You need a name or address your house can be reached at
          from the internet, and one port opened in the router.
        </p>
        <div><Button @click="settings = true">Set up</Button></div>
      </template>
      <template v-else>
        <p class="text-sm text-muted-foreground">
          Devices connect to <span :class="code">{{ status.endpoint }}</span>, UDP port {{ status.port }}, and reach
          {{ status.reach === 'lan' ? `this NAS and ${status.lan.join(', ')}` : 'only this NAS' }}. With the VPN on, this page is at
          <a class="font-medium text-primary underline-offset-4 hover:underline" :href="url">{{ url }}</a
          >. Trouble connecting? The <a class="font-medium text-primary underline-offset-4 hover:underline" :href="GUIDE" target="_blank" rel="noopener">guide</a> says what to
          check.
        </p>
        <p v-if="status.name.host && !status.name.error" class="text-sm text-muted-foreground">
          byonas keeps <span :class="code">{{ status.name.host }}</span> on your address on the internet, {{ status.name.address }}<template v-if="status.name.checked">
            (checked {{ ago(status.name.checked) }}<template v-if="status.name.changed">, changed {{ ago(status.name.changed) }}</template>)</template
          >.
        </p>
        <Notice v-if="status.name.host && status.name.error" kind="warn" :title="`${status.name.host} does not follow your address now`">
          <p>
            {{ status.name.error }} (first seen {{ ago(status.name.since!) }}). byonas tries again every five minutes. Devices still get in as long as your address
            is {{ status.name.address }}.
            <template v-if="/authentication/i.test(status.name.error)">
              ClouDNS refused the login: check the password under <a class="text-primary underline" href="#system/https">System, HTTPS</a>, and in ClouDNS that
              the user may come from any IP address.
            </template>
          </p>
        </Notice>
        <Notice v-if="status.name.host && status.name.ipv6?.length" kind="warn" title="The name has an IPv6 address too">
          <p>
            Devices may go to <span :class="code">{{ status.name.ipv6.join(', ') }}</span
            >, which byonas does not keep up to date. Remove the AAAA record of <span :class="code">{{ status.name.host }}</span> when that is not this NAS.
          </p>
        </Notice>
        <Notice v-if="status.inside && !(status.name.host === status.endpoint && !status.name.error)" kind="warn" title="Does this name work outside?">
          <p>
            At home <span :class="code">{{ status.endpoint }}</span> points to {{ status.inside }}, an address inside the house. Devices outside need a name
            that points to your address on the internet. Look it up on a phone with its Wi-Fi off, or change it under Settings; devices then need a new code.
          </p>
        </Notice>
        <Notice v-if="unseen" title="Open the port in your router">
          <p>
            Send UDP port {{ status.port }} on to <span :class="code">{{ status.local || 'this NAS' }}</span
            >, port {{ status.port }}. Routers call it port forwarding. This message goes away once a device has connected.
          </p>
          <p>
            Try it with the phone's Wi-Fi off. Does it stay "Never seen", then check the forwarded port, whether
            <span :class="code">{{ status.endpoint }}</span> is your address on the internet, and a firewall on this NAS if you set one up. Some providers
            share one address among houses (CGNAT): then no port can be opened, ask them for an address of your own.
          </p>
        </Notice>
      </template>
    </CardContent>
    <CardContent v-else-if="error" class="py-4"><Notice kind="bad">{{ error }}</Notice></CardContent>

    <div v-if="status?.installed && status.set_up && !status.devices.length" class="grid justify-items-start gap-3 border-t p-4">
      <p class="text-muted-foreground">
        No devices yet. Every phone and laptop gets a QR code of its own: add one, and the code shows. A machine with the byonas agent does not even need that.
      </p>
      <Button :disabled="busy" @click="device = { renew: null }"><Plus />Add your first device</Button>
    </div>
    <Table v-if="status?.devices.length" class="border-t max-md:block">
      <TableHeader class="max-md:hidden">
        <TableRow>
          <TableHead>Device</TableHead>
          <TableHead class="w-32">State</TableHead>
          <TableHead class="w-40">Last seen</TableHead>
          <TableHead class="w-44">Traffic</TableHead>
          <TableHead class="w-48"><span class="sr-only">Actions</span></TableHead>
        </TableRow>
      </TableHeader>
      <TableBody class="max-md:block">
        <TableRow v-for="d in status.devices" :key="d.name" :class="row">
          <TableCell>
            <strong>{{ d.name }}</strong>
            <span :class="cn(sub, 'font-mono')">{{ d.address }}</span>
            <span v-if="d.agent" :class="sub">{{ d.waiting ? 'The byonas agent there sets it up within a minute, once the machine is on and at home' : 'By the byonas agent: on when away, off at home' }}</span>
            <span v-if="agentOf(d)?.error" :class="cn(sub, 'text-bad')">{{ agentOf(d)!.error }}</span>
          </TableCell>
          <TableCell class="max-md:col-start-2 max-md:row-start-1 max-md:justify-self-end">
            <StateBadge :kind="state(d).kind">{{ state(d).label }}</StateBadge>
          </TableCell>
          <TableCell class="max-md:col-span-2 max-md:text-sm">
            <template v-if="d.handshake"><span class="text-muted-foreground md:hidden">Last seen </span>{{ ago(d.handshake) }}</template>
            <span v-else class="text-muted-foreground">added {{ ago(d.added) }}</span>
          </TableCell>
          <TableCell class="tabular-nums max-md:col-span-2 max-md:text-sm">{{ bytes(d.tx) }} to it, {{ bytes(d.rx) }} from it</TableCell>
          <TableCell class="max-md:col-span-2">
            <div class="flex justify-end gap-1 max-md:justify-start">
              <Button v-if="!d.agent" variant="ghost" size="sm" :disabled="busy" @click="device = { renew: d }">New code</Button>
              <Button variant="ghost" size="sm" class="text-bad" :disabled="busy" @click="remove(d)">Remove</Button>
            </div>
          </TableCell>
        </TableRow>
      </TableBody>
    </Table>

    <VpnServerDialog v-if="settings && status" :server="status" @close="settings = false" @saved="saved" @unauthorized="emit('unauthorized')" />
    <VpnDeviceDialog v-if="device && status" :renew="device.renew" :server="status" @close="device = null" @saved="live.now()" @unauthorized="emit('unauthorized')" />
  </Card>
</template>
