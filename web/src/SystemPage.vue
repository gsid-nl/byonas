<script setup lang="ts">
import { computed, ref } from 'vue'
import {
  getNetwork,
  getServiceLogs,
  getServices,
  getUpdates,
  installUpdates,
  rebootNow,
  refreshUpdates,
  serviceAction,
  setAutoUpdates,
  Unauthorized,
  type NetworkStatus,
  type ServiceUnit,
  type UpdatesStatus,
} from './api'
import { AUTO_UPDATES, UPDATE_SCOPE } from './choices'
import { RotateCw } from '@lucide/vue'
import { Button } from '@/components/ui/button'
import { Card, CardAction, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { cn } from '@/lib/utils'
import LogView from './components/LogView.vue'
import Notice from './components/Notice.vue'
import PageHead from './components/PageHead.vue'
import StateBadge, { type StateKind } from './components/StateBadge.vue'
import { ago } from './format'
import ChoicePicker from './ChoicePicker.vue'
import HelpForm from './HelpForm.vue'
import InstallButton from './InstallButton.vue'
import NetworkCard from './NetworkCard.vue'
import VpnCard from './VpnCard.vue'
import VpnServerCard from './VpnServerCard.vue'
import OpenVpnCard from './OpenVpnCard.vue'
import ByonasCard from './ByonasCard.vue'
import CertCard from './CertCard.vue'
import GraphicsCard from './GraphicsCard.vue'
import PowerCard from './PowerCard.vue'
import { useLive } from './live'
import SubTabs from './SubTabs.vue'
import { useTab } from './nav'

// The machine itself: apt updates, the services a NAS depends on, and the
// network. apt runs in a systemd unit of its own, so the page follows it
// while it runs.

const emit = defineEmits<{ unauthorized: [] }>()

const updates = ref<UpdatesStatus | null>(null)
const services = ref<ServiceUnit[] | null>(null)
const network = ref<NetworkStatus | null>(null)
const error = ref('')
const busy = ref('')
const scope = ref('security')
const openLogs = ref('')
const logs = ref('')

function fail(e: unknown) {
  if (e instanceof Unauthorized) emit('unauthorized')
  else error.value = (e as Error).message
}

async function loadUpdates() {
  try {
    updates.value = await getUpdates()
    if (!updates.value.packages.some((p) => p.security && p.from)) scope.value = 'all'
  } catch (e) {
    fail(e)
  }
}
// While apt runs, follow it.
const tab = useTab('system', ['updates', 'services', 'network', 'vpn', 'https', 'graphics', 'power'] as const)
const failed = computed(() => services.value?.filter((s) => s.active === 'failed').length ?? 0)

const updatesLive = useLive(loadUpdates, () => (updates.value?.job?.running ? 2_000 : 60_000))

async function load() {
  try {
    const [s, n] = await Promise.all([getServices(), getNetwork()])
    services.value = s
    network.value = n
    error.value = ''
  } catch (e) {
    fail(e)
  }
}
useLive(load, 10_000)

async function step(name: string, fn: () => Promise<void>, after: () => Promise<void>) {
  busy.value = name
  error.value = ''
  try {
    await fn()
  } catch (e) {
    fail(e)
  } finally {
    busy.value = ''
  }
  await after()
}

const refresh = () => step('refresh', refreshUpdates, updatesLive.now)
const install = () => step('install', () => installUpdates(scope.value), updatesLive.now)
const setAuto = (v: string) => step('auto', () => setAutoUpdates(v === 'on'), updatesLive.now)

async function reboot() {
  if (!window.confirm('Reboot the NAS now? Shares, apps and this page are gone until it is back, usually a minute or two.')) return
  await step('reboot', rebootNow, async () => {})
  if (!error.value) error.value = 'The NAS is rebooting. Reload this page in a minute or two.'
}

async function act(s: ServiceUnit, action: string) {
  if (action === 'stop' && !window.confirm(`Stop ${s.description}? It starts again at the next boot${s.enabled === 'enabled' ? '' : ', or not at all as it is not enabled'}.`)) return
  await step(s.unit, () => serviceAction(s.unit, action), async () => {
    services.value = await getServices().catch(() => services.value)
    if (openLogs.value === s.unit) await showLogs(s, true)
  })
}

async function showLogs(s: ServiceUnit, keep = false) {
  if (openLogs.value === s.unit && !keep) {
    openLogs.value = ''
    return
  }
  openLogs.value = s.unit
  logs.value = 'Reading…'
  try {
    logs.value = (await getServiceLogs(s.unit)).text || 'No log lines.'
  } catch (e) {
    fail(e)
    logs.value = ''
  }
}

// The open log follows along, quietly.
async function liveLogs() {
  const unit = openLogs.value
  if (!unit || logs.value === 'Reading…') return
  try {
    const text = (await getServiceLogs(unit)).text || 'No log lines.'
    if (openLogs.value === unit) logs.value = text
  } catch {
    // The next run tries again.
  }
}
useLive(liveLogs, 5_000)

const job = computed(() => updates.value?.job)
const security = computed(() => updates.value?.packages.filter((p) => p.security) ?? [])
// The update of byonas itself shows in its own card.
const ownJob = computed(() => !!job.value?.what.startsWith('byonas:'))
const JOB: Record<string, string[]> = {
  refresh: ['Checking for updates', 'Checked for updates'],
  security: ['Installing the security updates', 'Installed the security updates'],
  all: ['Installing all updates', 'Installed all updates'],
}
const jobWords = (what: string) => {
  const name = what.startsWith('install:') ? what.slice(8) : ''
  return JOB[what] ?? (name ? [`Installing ${name}`, `Installed ${name}`] : [what, what])
}

function state(s: ServiceUnit): { text: string; cls: StateKind } {
  if (s.active === 'failed') return { text: 'Failed', cls: 'bad' }
  if (s.active === 'active') return { text: s.sub === 'running' || s.sub === 'waiting' ? (s.sub === 'waiting' ? 'Waiting' : 'Running') : 'Active', cls: 'ok' }
  if (s.active === 'activating' || s.active === 'reloading') return { text: 'Starting', cls: 'info' }
  return { text: 'Stopped', cls: '' }
}

const ACTION_WORDS: Record<string, string> = { start: 'Start', restart: 'Restart', stop: 'Stop' }


const sub = 'block text-xs font-normal text-muted-foreground'
</script>

<template>
  <PageHead title="System">
    <p class="text-muted-foreground">Updates, the services a NAS depends on, the network of this machine and its VPN tunnels, its graphics chips and its power button.</p>
  </PageHead>

  <SubTabs
    page="system"
    :current="tab"
    :tabs="[
      { id: 'updates', label: 'Updates', count: updates?.packages.length, warn: security.length > 0 },
      { id: 'services', label: 'Services', count: failed, warn: true },
      { id: 'network', label: 'Network' },
      { id: 'vpn', label: 'VPN' },
      { id: 'https', label: 'HTTPS' },
      { id: 'graphics', label: 'Graphics' },
      { id: 'power', label: 'Power' },
    ]"
  />

  <Notice v-if="error" kind="bad">{{ error }}</Notice>

  <ByonasCard v-if="tab === 'updates'" @unauthorized="emit('unauthorized')" />
  <Card v-if="tab === 'updates' && updates">
    <CardHeader class="border-b">
      <CardTitle class="font-semibold">Debian</CardTitle>
      <CardAction class="flex flex-wrap items-center justify-end gap-3">
        <span class="text-xs text-muted-foreground">{{ updates.checked ? `Checked ${ago(updates.checked)}` : 'Never checked' }}</span>
        <Button variant="outline" size="sm" :disabled="!!busy || job?.running" @click="refresh"><RotateCw />Check for updates</Button>
      </CardAction>
    </CardHeader>
    <CardContent class="grid gap-5">
      <p v-if="ownJob && job?.running" class="text-sm font-medium">byonas is being updated; Debian's updates wait until that is done.</p>
      <div v-else-if="job?.running" class="grid gap-2">
        <p class="text-sm font-medium">{{ jobWords(job.what)[0] }}…</p>
        <LogView>{{ job.output }}</LogView>
      </div>
      <details v-else-if="job && !ownJob" :open="!job.ok">
        <summary :class="['cursor-pointer text-sm font-medium', { 'text-bad': !job.ok }]">
          {{ job.ok ? jobWords(job.what)[1] : `${jobWords(job.what)[0]} failed` }} {{ ago(job.started) }}.
        </summary>
        <LogView class="mt-2">{{ job.output }}</LogView>
      </details>

      <Notice v-if="updates.reboot.needed" :kind="updates.reboot.zfs_ready ? 'warn' : 'bad'" :title="`A reboot is needed: ${updates.reboot.why}.`">
        <p v-if="!updates.reboot.zfs_ready">
          The ZFS module for kernel {{ updates.reboot.newest }} is not built yet. After a reboot now the pools would not import: wait for the update to finish,
          or run <code class="font-mono text-xs">dkms autoinstall -k {{ updates.reboot.newest }}</code> as root.
        </p>
        <div>
          <Button variant="outline" size="sm" :disabled="!!busy || job?.running || !updates.reboot.zfs_ready" @click="reboot">Reboot now</Button>
        </div>
      </Notice>

      <p v-if="!updates.packages.length" class="text-muted-foreground">Everything is up to date.</p>
      <template v-else>
        <div class="overflow-hidden rounded-lg border">
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>Package</TableHead>
                <TableHead class="w-64 max-md:hidden">Installed</TableHead>
                <TableHead class="w-64">New</TableHead>
                <TableHead class="w-32">From</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              <TableRow v-for="p in updates.packages" :key="p.name">
                <TableCell class="font-mono font-semibold break-all">{{ p.name }}</TableCell>
                <TableCell class="font-mono text-xs break-all max-md:hidden">{{ p.from || 'new' }}</TableCell>
                <TableCell class="font-mono text-xs break-all">{{ p.to }}</TableCell>
                <TableCell>
                  <StateBadge v-if="p.security" kind="warn">Security</StateBadge>
                  <span v-else class="text-xs text-muted-foreground">{{ p.origin.split(',')[0] }}</span>
                </TableCell>
              </TableRow>
            </TableBody>
          </Table>
        </div>
        <Notice v-if="updates.removals.length" kind="warn">
          All updates also removes {{ updates.removals.join(', ') }}: usually an old kernel that a new one replaces.
        </Notice>
        <form @submit.prevent="install">
          <HelpForm>
            <ChoicePicker
              v-model="scope"
              :topic="UPDATE_SCOPE"
              label="Install"
              name="update-scope"
              :disabled="security.length ? undefined : { security: 'No security updates are waiting.' }"
            />
            <div class="flex flex-wrap items-center gap-3">
              <Button type="submit" :disabled="!!busy || job?.running">
                Install {{ scope === 'security' ? `${security.length} security` : `all ${updates.packages.length}` }}
                {{ (scope === 'security' ? security.length : updates.packages.length) === 1 ? 'update' : 'updates' }}
              </Button>
              <span class="text-xs text-muted-foreground">A configuration file you changed keeps your version.</span>
            </div>
          </HelpForm>
        </form>
      </template>

      <ChoicePicker
        v-if="updates.auto.installed"
        :model-value="updates.auto.enabled ? 'on' : 'off'"
        :topic="AUTO_UPDATES"
        label="Automatic security updates"
        name="auto-updates"
        :disabled="busy === 'auto' ? { on: 'Saving…', off: 'Saving…' } : undefined"
        @update:model-value="setAuto"
      />
      <div v-else class="grid gap-3">
        <p class="text-sm text-muted-foreground">
          For automatic security updates, install unattended-upgrades. Debian switches them on when it installs it; the switch that then shows here turns them
          off.
        </p>
        <InstallButton name="unattended-upgrades" @done="loadUpdates">unattended-upgrades</InstallButton>
      </div>
    </CardContent>
  </Card>

  <Card v-else-if="tab === 'services' && services" class="gap-0 pb-0">
    <CardHeader class="border-b">
      <CardTitle class="font-semibold">Services</CardTitle>
    </CardHeader>
    <!-- On a phone every service is a block of its own instead of a row. -->
    <Table class="max-md:block">
      <TableHeader class="max-md:hidden">
        <TableRow>
          <TableHead>Service</TableHead>
          <TableHead class="w-40">Status</TableHead>
          <TableHead class="w-28">At boot</TableHead>
          <TableHead class="w-52"><span class="sr-only">Actions</span></TableHead>
        </TableRow>
      </TableHeader>
      <TableBody class="max-md:block">
        <template v-for="s in services" :key="s.unit">
          <TableRow class="max-md:grid max-md:grid-cols-[minmax(0,1fr)_auto] max-md:gap-x-3 max-md:gap-y-1.5 max-md:p-4 max-md:[&>td]:p-0!">
            <TableCell>
              <span class="font-semibold">{{ s.role ?? s.description }}</span>
              <span :class="cn(sub, 'font-mono break-all')">{{ s.unit }}</span>
            </TableCell>
            <TableCell class="whitespace-nowrap max-md:col-start-2 max-md:row-start-1 max-md:justify-self-end">
              <StateBadge :kind="state(s).cls" :title="s.result ? `Result: ${s.result}` : s.sub">{{ state(s).text }}</StateBadge>
              <span v-if="s.since" :class="cn(sub, 'mt-0.5')">since {{ ago(s.since) }}</span>
              <span v-else-if="s.result" :class="cn(sub, 'mt-0.5 text-bad')">{{ s.result }}</span>
            </TableCell>
            <TableCell class="text-sm whitespace-nowrap max-md:col-span-2 max-md:text-xs max-md:text-muted-foreground">
              <span class="md:hidden">At boot: </span>{{ s.enabled === 'enabled' ? 'Starts' : s.enabled === 'static' ? 'When needed' : s.enabled || '–' }}
            </TableCell>
            <TableCell class="max-md:col-span-2">
              <div class="flex justify-end gap-1 max-md:justify-start">
                <template v-for="a in s.actions" :key="a">
                  <Button
                    v-if="(a === 'start') === (s.active !== 'active') || (a === 'restart' && s.active === 'active')"
                    variant="ghost"
                    size="sm"
                    :disabled="!!busy"
                    @click="act(s, a)"
                  >
                    {{ busy === s.unit ? '…' : ACTION_WORDS[a] }}
                  </Button>
                </template>
                <Button variant="ghost" size="sm" :aria-expanded="openLogs === s.unit" @click="showLogs(s)">Log</Button>
              </div>
            </TableCell>
          </TableRow>
          <TableRow v-if="openLogs === s.unit" class="hover:bg-transparent max-md:block">
            <TableCell colspan="4" class="bg-muted/30 p-4! max-md:block"><LogView>{{ logs }}</LogView></TableCell>
          </TableRow>
        </template>
      </TableBody>
    </Table>
  </Card>

  <NetworkCard v-else-if="tab === 'network' && network" :network="network" @unauthorized="emit('unauthorized')" @changed="load" />
  <template v-else-if="tab === 'vpn'">
    <VpnServerCard @unauthorized="emit('unauthorized')" />
    <VpnCard @unauthorized="emit('unauthorized')" />
    <OpenVpnCard @unauthorized="emit('unauthorized')" />
  </template>
  <CertCard v-else-if="tab === 'https'" @unauthorized="emit('unauthorized')" />
  <GraphicsCard v-else-if="tab === 'graphics'" @unauthorized="emit('unauthorized')" />
  <PowerCard v-else-if="tab === 'power'" @unauthorized="emit('unauthorized')" />
</template>
