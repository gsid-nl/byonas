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
import { ago } from './format'
import ChoicePicker from './ChoicePicker.vue'
import HelpForm from './HelpForm.vue'
import Icon from './Icon.vue'
import InstallButton from './InstallButton.vue'
import NetworkCard from './NetworkCard.vue'
import VpnCard from './VpnCard.vue'
import OpenVpnCard from './OpenVpnCard.vue'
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
const JOB: Record<string, string[]> = {
  refresh: ['Checking for updates', 'Checked for updates'],
  security: ['Installing the security updates', 'Installed the security updates'],
  all: ['Installing all updates', 'Installed all updates'],
}
const jobWords = (what: string) => {
  const name = what.startsWith('install:') ? what.slice(8) : ''
  return JOB[what] ?? (name ? [`Installing ${name}`, `Installed ${name}`] : [what, what])
}

function state(s: ServiceUnit): { text: string; cls: string } {
  if (s.active === 'failed') return { text: 'Failed', cls: 'bad' }
  if (s.active === 'active') return { text: s.sub === 'running' || s.sub === 'waiting' ? (s.sub === 'waiting' ? 'Waiting' : 'Running') : 'Active', cls: 'ok' }
  if (s.active === 'activating' || s.active === 'reloading') return { text: 'Starting', cls: 'info' }
  return { text: 'Stopped', cls: '' }
}

const ACTION_WORDS: Record<string, string> = { start: 'Start', restart: 'Restart', stop: 'Stop' }

</script>

<template>
  <header class="page__head">
    <div>
      <h1>System</h1>
      <p>Updates, the services a NAS depends on, the network of this machine and its VPN tunnels, its graphics chips and its power button.</p>
    </div>
  </header>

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

  <p v-if="error" class="error" role="alert">{{ error }}</p>

  <section v-if="tab === 'updates' && updates" class="card">
    <header class="card__head">
      <h2>Updates</h2>
      <div class="actions">
        <span class="muted small">{{ updates.checked ? `Checked ${ago(updates.checked)}` : 'Never checked' }}</span>
        <button type="button" class="compact" :disabled="!!busy || job?.running" @click="refresh"><Icon name="refresh" />Check for updates</button>
      </div>
    </header>
    <div class="card__body form-stack">
      <div v-if="job?.running" class="job">
        <p>{{ jobWords(job.what)[0] }}…</p>
        <pre class="console">{{ job.output }}</pre>
      </div>
      <details v-else-if="job" :class="['job', { 'job--failed': !job.ok }]" :open="!job.ok">
        <summary>{{ job.ok ? jobWords(job.what)[1] : `${jobWords(job.what)[0]} failed` }} {{ ago(job.started) }}.</summary>
        <pre class="console">{{ job.output }}</pre>
      </details>

      <div v-if="updates.reboot.needed" :class="['callout', 'callout--stack', updates.reboot.zfs_ready ? 'callout--warn' : 'callout--bad']">
        <p>A reboot is needed: {{ updates.reboot.why }}.</p>
        <p v-if="!updates.reboot.zfs_ready">
          The ZFS module for kernel {{ updates.reboot.newest }} is not built yet. After a reboot now the pools would not
          import: wait for the update to finish, or run <code>dkms autoinstall -k {{ updates.reboot.newest }}</code> as root.
        </p>
        <button type="button" class="compact" :disabled="!!busy || job?.running || !updates.reboot.zfs_ready" @click="reboot">Reboot now</button>
      </div>

      <p v-if="!updates.packages.length" class="muted">Everything is up to date.</p>
      <template v-else>
        <div class="table-wrap">
          <table class="apps">
            <thead>
              <tr>
                <th scope="col">Package</th>
                <th scope="col">Installed</th>
                <th scope="col">New</th>
                <th scope="col">From</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="p in updates.packages" :key="p.name">
                <th scope="row" class="mono">{{ p.name }}</th>
                <td class="mono small">{{ p.from || 'new' }}</td>
                <td class="mono small">{{ p.to }}</td>
                <td>
                  <span v-if="p.security" class="badge warn">Security</span>
                  <span v-else class="muted small">{{ p.origin.split(',')[0] }}</span>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
        <p v-if="updates.removals.length" class="callout callout--warn">
          All updates also removes {{ updates.removals.join(', ') }}: usually an old kernel that a new one replaces.
        </p>
        <form @submit.prevent="install">
          <HelpForm>
            <ChoicePicker
              v-model="scope"
              :topic="UPDATE_SCOPE"
              label="Install"
              name="update-scope"
              :disabled="security.length ? undefined : { security: 'No security updates are waiting.' }"
            />
            <div class="form-row">
              <button type="submit" class="primary" :disabled="!!busy || job?.running">
                Install {{ scope === 'security' ? `${security.length} security` : `all ${updates.packages.length}` }}
                {{ (scope === 'security' ? security.length : updates.packages.length) === 1 ? 'update' : 'updates' }}
              </button>
              <span class="muted small">A configuration file you changed keeps your version.</span>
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
      <div v-else class="form-stack">
        <p class="muted small">For automatic security updates, install unattended-upgrades. Debian switches them on when it installs it; the switch that then shows here turns them off.</p>
        <InstallButton name="unattended-upgrades" @done="loadUpdates">unattended-upgrades</InstallButton>
      </div>
    </div>
  </section>

  <section v-else-if="tab === 'services' && services" class="card">
    <header class="card__head">
      <h2>Services</h2>
    </header>
    <div class="table-wrap">
      <table class="apps">
        <thead>
          <tr>
            <th scope="col">Service</th>
            <th scope="col">Status</th>
            <th scope="col">At boot</th>
            <th scope="col"><span class="sr-only">Actions</span></th>
          </tr>
        </thead>
        <tbody>
          <template v-for="s in services" :key="s.unit">
            <tr>
              <th scope="row">
                <span>{{ s.role ?? s.description }}</span>
                <span class="sub mono">{{ s.unit }}</span>
              </th>
              <td>
                <span :class="['badge', state(s).cls]" :title="s.result ? `Result: ${s.result}` : s.sub">{{ state(s).text }}</span>
                <span v-if="s.since" class="sub">since {{ ago(s.since) }}</span>
                <span v-else-if="s.result" class="sub bad-text">{{ s.result }}</span>
              </td>
              <td class="small">{{ s.enabled === 'enabled' ? 'Starts' : s.enabled === 'static' ? 'When needed' : s.enabled || '–' }}</td>
              <td class="row-actions">
                <template v-for="a in s.actions" :key="a">
                  <button
                    v-if="(a === 'start') === (s.active !== 'active') || a === 'restart' && s.active === 'active'"
                    type="button"
                    class="ghost compact"
                    :disabled="!!busy"
                    @click="act(s, a)"
                  >
                    {{ busy === s.unit ? '…' : ACTION_WORDS[a] }}
                  </button>
                </template>
                <button type="button" class="ghost compact" :aria-expanded="openLogs === s.unit" @click="showLogs(s)">Log</button>
              </td>
            </tr>
            <tr v-if="openLogs === s.unit" class="row--child">
              <td colspan="4"><pre class="console">{{ logs }}</pre></td>
            </tr>
          </template>
        </tbody>
      </table>
    </div>
  </section>

  <NetworkCard v-else-if="tab === 'network' && network" :network="network" @unauthorized="emit('unauthorized')" @changed="load" />
  <template v-else-if="tab === 'vpn'">
    <VpnCard @unauthorized="emit('unauthorized')" />
    <OpenVpnCard @unauthorized="emit('unauthorized')" />
  </template>
  <CertCard v-else-if="tab === 'https'" @unauthorized="emit('unauthorized')" />
  <GraphicsCard v-else-if="tab === 'graphics'" @unauthorized="emit('unauthorized')" />
  <PowerCard v-else-if="tab === 'power'" @unauthorized="emit('unauthorized')" />
</template>
