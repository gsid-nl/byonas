<script setup lang="ts">
import { computed, ref } from 'vue'
import { bootOpenvpn, deleteOpenvpn, getOpenvpn, getOpenvpnLogs, keepOpenvpn, turnOpenvpn, Unauthorized, type OvpnClient, type OvpnStatus } from './api'
import { Download, Play, Square } from '@lucide/vue'
import { Button } from '@/components/ui/button'
import { Card, CardAction, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { Switch } from '@/components/ui/switch'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { cn } from '@/lib/utils'
import LogView from './components/LogView.vue'
import Notice from './components/Notice.vue'
import StateBadge, { type StateKind } from './components/StateBadge.vue'
import InstallButton from './InstallButton.vue'
import { useLive } from './live'
import OpenVpnDialog from './OpenVpnDialog.vue'

// The OpenVPN connections of the VPN tab: on or off, at boot or not, and
// the tunnel's address once connected. Turning one on or off waits for
// this page: the NAS undoes it when the answer does not come back.

const emit = defineEmits<{ unauthorized: [] }>()

const status = ref<OvpnStatus | null>(null)
const error = ref('')
const busy = ref('')
const open = ref<{ client: OvpnClient | null } | null>(null)
const logs = ref<Record<string, string>>({})

function fail(e: unknown) {
  if (e instanceof Unauthorized) emit('unauthorized')
  else error.value = (e as Error).message
}

async function load() {
  try {
    status.value = await getOpenvpn()
    for (const name of Object.keys(logs.value)) logs.value[name] = (await getOpenvpnLogs(name)).output
  } catch (e) {
    fail(e)
  }
}
const live = useLive(load, () => (busy.value || status.value?.clients.some((c) => c.pending || c.connecting) ? 2_000 : 5_000))

const names = computed(() => status.value?.clients.map((c) => c.name) ?? [])

function state(c: OvpnClient): { label: string; kind: StateKind } {
  if (c.failed) return { label: 'Failed', kind: 'bad' }
  if (c.active) return { label: 'Connected', kind: 'ok' }
  if (c.connecting) return { label: 'Connecting', kind: 'warn' }
  return { label: 'Off', kind: '' }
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

// The answer came back, so the page still reaches the NAS: keep it.
const turn = (c: OvpnClient, on: boolean) =>
  step(c.name, async () => {
    await turnOpenvpn(c.name, on)
    await keepOpenvpn(c.name)
  })
const boot = (c: OvpnClient, on: boolean) => step(c.name, () => bootOpenvpn(c.name, on))

function remove(c: OvpnClient) {
  if (!window.confirm(`Delete connection ${c.name}? Its file goes, with the login byonas kept for it.`)) return
  step(c.name, () => deleteOpenvpn(c.name))
}

async function toggleLog(c: OvpnClient) {
  if (c.name in logs.value) {
    delete logs.value[c.name]
    return
  }
  try {
    logs.value[c.name] = (await getOpenvpnLogs(c.name)).output
  } catch (e) {
    fail(e)
  }
}

const sub = 'block text-xs font-normal text-muted-foreground'
// On a phone every row is a block of its own: name and state on top.
const row = 'max-md:grid max-md:grid-cols-[minmax(0,1fr)_auto] max-md:gap-x-3 max-md:gap-y-1.5 max-md:p-4 max-md:[&>td]:p-0!'
</script>

<template>
  <Card class="gap-0 pb-0">
    <CardHeader class="border-b">
      <CardTitle class="font-semibold">This NAS to another network: OpenVPN</CardTitle>
      <CardDescription>The same, for a provider or office that uses OpenVPN.</CardDescription>
      <CardAction v-if="status?.installed">
        <Button variant="outline" size="sm" @click="open = { client: null }"><Download />Import file</Button>
      </CardAction>
    </CardHeader>

    <CardContent v-if="error || (status && !status.installed)" class="grid gap-3 py-4">
      <Notice v-if="error" kind="bad"><pre class="font-mono text-xs whitespace-pre-wrap">{{ error }}</pre></Notice>
      <Notice v-if="status && !status.installed">
        <p>OpenVPN is not installed. byonas needs it to connect to an OpenVPN server, such as a VPN provider's or your office's.</p>
        <InstallButton name="openvpn" @done="load">openvpn</InstallButton>
      </Notice>
    </CardContent>

    <p v-if="status?.installed && !status.clients.length" class="p-4 text-muted-foreground">
      No connections yet. Import the .ovpn file a VPN provider or your office gave you: this NAS then connects to that server as a client.
    </p>

    <Table v-if="status?.clients.length" class="max-md:block">
      <TableHeader class="max-md:hidden">
        <TableRow>
          <TableHead>Connection</TableHead>
          <TableHead class="w-28">State</TableHead>
          <TableHead class="w-32">Tunnel</TableHead>
          <TableHead class="w-24">At boot</TableHead>
          <TableHead class="w-80"><span class="sr-only">Actions</span></TableHead>
        </TableRow>
      </TableHeader>
      <TableBody class="max-md:block">
        <template v-for="c in status.clients" :key="c.name">
          <TableRow :class="row">
            <TableCell>
              <span class="font-mono font-semibold">{{ c.name }}</span>
              <span :class="cn(sub, 'break-all')">
                <template v-if="c.why">{{ c.why }}</template>
                <template v-else
                  >{{ c.remotes[0] }}<template v-if="c.remotes.length > 1"> and {{ c.remotes.length - 1 }} more</template>{{ c.full ? ', all traffic' : ''
                  }}{{ c.user ? `, as ${c.user}` : '' }}</template
                >
              </span>
            </TableCell>
            <TableCell class="max-md:col-start-2 max-md:row-start-1 max-md:justify-self-end">
              <StateBadge :kind="state(c).kind">{{ state(c).label }}</StateBadge>
              <span v-if="c.pending" :class="cn(sub, 'mt-0.5')">waiting for this page</span>
              <span v-if="c.connecting && c.problem" :class="cn(sub, 'mt-0.5')" :title="c.problem">Retrying: {{ c.problem }}</span>
            </TableCell>
            <TableCell class="max-md:col-span-2">
              <template v-if="c.active && c.interface">
                <span class="font-mono">{{ c.interface }}</span>
                <span v-for="a in c.addresses" :key="a" :class="cn(sub, 'font-mono')">{{ a }}</span>
              </template>
              <span v-else class="text-muted-foreground max-md:hidden">–</span>
            </TableCell>
            <TableCell class="max-md:col-span-2">
              <label class="flex items-center gap-2 text-sm">
                <Switch
                  :model-value="c.boot"
                  :disabled="!!busy || (!!c.why && !c.boot)"
                  :aria-label="`Start ${c.name} at boot`"
                  @update:model-value="(v: boolean) => boot(c, v)"
                />
                <span class="md:hidden">Start at boot</span>
              </label>
            </TableCell>
            <TableCell class="max-md:col-span-2">
              <div class="flex flex-wrap justify-end gap-1 md:flex-nowrap max-md:justify-start">
                <Button v-if="!c.active && !c.connecting" variant="outline" size="sm" :disabled="!!busy || !!c.why" @click="turn(c, true)"><Play />Turn on</Button>
                <Button v-else variant="outline" size="sm" :disabled="!!busy" @click="turn(c, false)"><Square />Turn off</Button>
                <Button v-if="c.auth" variant="ghost" size="sm" @click="open = { client: c }">Login</Button>
                <Button variant="ghost" size="sm" @click="toggleLog(c)">{{ c.name in logs ? 'Hide log' : 'Log' }}</Button>
                <Button v-if="!c.active && !c.connecting" variant="ghost" size="sm" class="text-bad" :disabled="!!busy" @click="remove(c)">Delete</Button>
              </div>
            </TableCell>
          </TableRow>
          <TableRow v-if="c.name in logs" class="hover:bg-transparent max-md:block">
            <TableCell colspan="5" class="bg-muted/30 p-4! max-md:block"><LogView>{{ logs[c.name] || 'Nothing logged yet.' }}</LogView></TableCell>
          </TableRow>
        </template>
      </TableBody>
    </Table>

    <OpenVpnDialog v-if="open" :client="open.client" :names="names" @close="open = null" @saved="live.now()" @unauthorized="emit('unauthorized')" />
  </Card>
</template>
