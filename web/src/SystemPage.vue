<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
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
  type NetInterface,
  type NetworkStatus,
  type ServiceUnit,
  type UpdatesStatus,
} from './api'
import { AUTO_UPDATES, UPDATE_SCOPE } from './choices'
import { ago, bytes } from './format'
import ChoicePicker from './ChoicePicker.vue'
import HelpForm from './HelpForm.vue'
import Icon from './Icon.vue'
import NetworkSetup from './NetworkSetup.vue'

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
const showDocker = ref(false)
let timer: number | undefined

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
  window.clearTimeout(timer)
  // While apt runs, follow it.
  if (updates.value?.job?.running) timer = window.setTimeout(loadUpdates, 2000)
}

async function load() {
  error.value = ''
  try {
    const [s, n] = await Promise.all([getServices(), getNetwork()])
    services.value = s
    network.value = n
  } catch (e) {
    fail(e)
  }
  await loadUpdates()
}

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

const refresh = () => step('refresh', refreshUpdates, loadUpdates)
const install = () => step('install', () => installUpdates(scope.value), loadUpdates)
const setAuto = (v: string) => step('auto', () => setAutoUpdates(v === 'on'), loadUpdates)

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

const job = computed(() => updates.value?.job)
const security = computed(() => updates.value?.packages.filter((p) => p.security) ?? [])
const JOB: Record<string, string[]> = {
  refresh: ['Checking for updates', 'Checked for updates'],
  security: ['Installing the security updates', 'Installed the security updates'],
  all: ['Installing all updates', 'Installed all updates'],
}

function state(s: ServiceUnit): { text: string; cls: string } {
  if (s.active === 'failed') return { text: 'Failed', cls: 'bad' }
  if (s.active === 'active') return { text: s.sub === 'running' || s.sub === 'waiting' ? (s.sub === 'waiting' ? 'Waiting' : 'Running') : 'Active', cls: 'ok' }
  if (s.active === 'activating' || s.active === 'reloading') return { text: 'Starting', cls: 'info' }
  return { text: 'Stopped', cls: '' }
}

const ACTION_WORDS: Record<string, string> = { start: 'Start', restart: 'Restart', stop: 'Stop' }

const shownInterfaces = computed(() => network.value?.interfaces.filter((i) => showDocker.value || !i.docker) ?? [])
const dockerCount = computed(() => network.value?.interfaces.filter((i) => i.docker).length ?? 0)

// Global addresses first; link-local ones (fe80::) last.
const addresses = (i: NetInterface) => [...i.addresses].sort((a, b) => Number(a.scope === 'link') - Number(b.scope === 'link'))

const speed = (mbps?: number) => (!mbps ? '' : mbps >= 1000 ? `${mbps / 1000} Gb/s` : `${mbps} Mb/s`)

onMounted(load)
onBeforeUnmount(() => window.clearTimeout(timer))
</script>

<template>
  <header class="page__head">
    <div>
      <h1>System</h1>
      <p>Updates, the services a NAS depends on, and the network of this machine.</p>
    </div>
  </header>

  <p v-if="error" class="error" role="alert">{{ error }}</p>

  <section v-if="updates" class="card">
    <header class="card__head">
      <h2>Updates</h2>
      <div class="actions">
        <span class="muted small">{{ updates.checked ? `Checked ${ago(updates.checked)}` : 'Never checked' }}</span>
        <button type="button" class="compact" :disabled="!!busy || job?.running" @click="refresh"><Icon name="refresh" />Check for updates</button>
      </div>
    </header>
    <div class="card__body form-stack">
      <div v-if="job?.running" class="job">
        <p>{{ JOB[job.what]?.[0] ?? job.what }}…</p>
        <pre class="console">{{ job.output }}</pre>
      </div>
      <details v-else-if="job" :class="['job', { 'job--failed': !job.ok }]" :open="!job.ok">
        <summary>{{ job.ok ? JOB[job.what]?.[1] : `${JOB[job.what]?.[0] ?? job.what} failed` }} {{ ago(job.started) }}.</summary>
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
      <p v-else class="muted small">
        For automatic security updates, install unattended-upgrades. On the NAS, as root:
        <code>apt install unattended-upgrades</code>
      </p>
    </div>
  </section>

  <section v-if="services" class="card">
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

  <section v-if="network" class="card">
    <header class="card__head">
      <h2>Network</h2>
      <div class="actions">
        <label v-if="dockerCount" class="check small"><input v-model="showDocker" type="checkbox" /> Docker networks ({{ dockerCount }})</label>
      </div>
    </header>
    <div class="table-wrap">
      <table class="apps">
        <thead>
          <tr>
            <th scope="col">Interface</th>
            <th scope="col">State</th>
            <th scope="col">Addresses</th>
            <th scope="col" class="num">Speed</th>
            <th scope="col" class="num">Received</th>
            <th scope="col" class="num">Sent</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="i in shownInterfaces" :key="i.name">
            <th scope="row">
              <span class="mono">{{ i.name }}</span>
              <span class="sub">{{ i.docker ? 'Docker network' : i.kind }}{{ i.master ? `, in ${i.master}` : '' }}</span>
            </th>
            <td><span :class="['badge', i.state === 'up' ? 'ok' : i.state === 'down' ? '' : 'info']">{{ i.state === 'up' ? 'Up' : i.state === 'down' ? 'Down' : i.state }}</span></td>
            <td>
              <span v-for="a in addresses(i)" :key="a.address" :class="['net-addr', 'mono', 'small', { muted: a.scope === 'link' }]">
                {{ a.address }}/{{ a.prefix }}<span v-if="a.dynamic" class="muted" title="From DHCP or the router"> (auto)</span>
              </span>
              <span v-if="!i.addresses.length" class="muted">–</span>
            </td>
            <td class="num">{{ speed(i.speed) || '–' }}</td>
            <td class="num">{{ bytes(i.rx) }}</td>
            <td class="num">{{ bytes(i.tx) }}</td>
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
    <NetworkSetup :interfaces="network.interfaces" @unauthorized="emit('unauthorized')" @changed="load" />
  </section>
</template>
