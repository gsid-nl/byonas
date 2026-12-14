<script setup lang="ts">
import { computed, ref } from 'vue'
import {
  getNextcloud,
  getStackLogs,
  getStacks,
  stackAction,
  stepNextcloudMajor,
  Unauthorized,
  type NextcloudStatus,
  type Stack,
  type StackAction,
} from './api'
import { ago, moment } from './format'
import Icon from './Icon.vue'
import { useLive } from './live'
import NextcloudDialog from './NextcloudDialog.vue'
import NextcloudFolders from './NextcloudFolders.vue'

// Nextcloud as byonas sets it up: its own cloud on the NAS. Under the hood
// it is the compose stack /opt/stacks/nextcloud, but it lives here rather
// than among the apps: install, address, certificate, health, updates and
// the NAS folders it shows.
const emit = defineEmits<{ unauthorized: [] }>()

const stacks = ref<Stack[] | null>(null)
const cloud = ref<NextcloudStatus | null>(null)
const error = ref('')
const busy = ref(false)
const adding = ref(false)
const folders = ref(false)
const logs = ref({ open: false, output: '', lines: 300, loading: false })

const stack = computed(() => stacks.value?.find((s) => s.name === 'nextcloud' && s.managed))
const jobRunning = computed(() => !!stack.value?.job && !stack.value.job.ended)
const running = computed(() => stack.value?.state === 'running')
const url = computed(() => (cloud.value?.host ? `https://${cloud.value.host}${cloud.value.port ? ':' + cloud.value.port : ''}` : ''))

const JOB_WORDS: Record<string, [string, string]> = {
  up: ['Starting', 'Started'],
  stop: ['Stopping', 'Stopped'],
  restart: ['Restarting', 'Restarted'],
  down: ['Removing the containers', 'Removed the containers'],
  update: ['Updating', 'Updated'],
}

const state = computed(() => {
  const s = stack.value
  if (!s) return { text: '', cls: '' }
  if (jobRunning.value) return { text: `${JOB_WORDS[s.job!.action]?.[0] ?? 'Working'}…`, cls: 'info' }
  if (s.problems.length) return { text: 'Problem', cls: 'warn' }
  if (s.state === 'running') return { text: 'Running', cls: 'ok' }
  if (s.state === 'partial') return { text: 'Partly running', cls: 'warn' }
  return { text: 'Stopped', cls: '' }
})

// The ports apps publish, so the install does not pick one of them.
function usedPorts(): Record<string, string> {
  const out: Record<string, string> = {}
  for (const s of stacks.value ?? []) for (const c of s.containers) for (const p of c.ports) out[p.split('->')[0]] = s.name
  return out
}

function fail(e: unknown) {
  if (e instanceof Unauthorized) emit('unauthorized')
  else error.value = (e as Error).message
}

async function load() {
  try {
    stacks.value = await getStacks()
    cloud.value = stack.value ? await getNextcloud() : null
    error.value = ''
  } catch (e) {
    fail(e)
  }
}
// Every 2 seconds while a job runs, else every 5.
useLive(load, () => (jobRunning.value ? 2_000 : 5_000))

async function act(action: StackAction) {
  busy.value = true
  error.value = ''
  try {
    await stackAction('nextcloud', action)
    await load()
  } catch (e) {
    fail(e)
  } finally {
    busy.value = false
  }
}

// The step to the next major version runs as an update job.
async function stepMajor() {
  busy.value = true
  error.value = ''
  try {
    await stepNextcloudMajor()
    await load()
  } catch (e) {
    fail(e)
  } finally {
    busy.value = false
  }
}

async function loadLogs() {
  logs.value.loading = true
  try {
    const { output } = await getStackLogs('nextcloud', logs.value.lines)
    logs.value.output = output || '(no output yet)'
  } catch (e) {
    fail(e)
  } finally {
    logs.value.loading = false
  }
}

function toggleLogs(e: Event) {
  logs.value.open = (e.target as HTMLDetailsElement).open
  if (logs.value.open) loadLogs()
}

async function installed() {
  adding.value = false
  await load()
}

// Background jobs that stayed away an hour: cron runs them every 5 minutes.
const cronLate = (h: NonNullable<NextcloudStatus['health']>) => !h.last_cron || Date.now() / 1000 - h.last_cron > 3600
</script>

<template>
  <p v-if="error" class="error" role="alert">{{ error }}</p>

  <section v-if="stacks && !stack" class="card">
    <header class="card__head">
      <div>
        <h2>Your own cloud</h2>
        <p class="muted small">
          Nextcloud on the NAS: your files, photos, calendars and contacts in the browser and in its apps for phones and
          computers, without someone else's cloud. byonas sets it up in a few questions and keeps its certificate, updates and
          backups going.
        </p>
      </div>
      <div class="actions">
        <button type="button" @click="adding = true"><Icon name="plus" />Add Nextcloud</button>
      </div>
    </header>
  </section>

  <section v-else-if="stack && cloud && !cloud.set" class="card">
    <header class="card__head">
      <div>
        <h2>Nextcloud</h2>
        <p class="muted small">
          There is an app <span class="mono">nextcloud</span> in /opt/stacks that byonas did not set up. It stays on the Apps page,
          as it is.
        </p>
      </div>
    </header>
  </section>

  <section v-else-if="stack && cloud" class="card">
    <header class="card__head">
      <div>
        <h2>
          Nextcloud <span :class="['badge', state.cls]">{{ state.text }}</span>
        </h2>
        <p class="muted small">
          At <a :href="url" target="_blank" rel="noopener">{{ url }}</a
          ><template v-if="cloud.health?.version">, version {{ cloud.health.version }}</template>. The compose stack is in
          <span class="mono">/opt/stacks/nextcloud</span>.
        </p>
      </div>
      <div class="actions">
        <button v-if="stack.state !== 'running'" type="button" :disabled="busy || jobRunning" @click="act('up')"><Icon name="play" />Start</button>
        <button v-else type="button" :disabled="busy || jobRunning" @click="act('stop')"><Icon name="stop" />Stop</button>
        <button type="button" :disabled="busy || jobRunning" @click="act('update')"><Icon name="download" />Update</button>
      </div>
    </header>

    <div class="card__body cloud-info">
      <p v-if="!cloud.installed && stack.state !== 'down'">Nextcloud is installing itself: that takes a few minutes after the first start.</p>
      <p v-else-if="!cloud.installed">Start it: Nextcloud installs itself at its first start.</p>

      <p v-if="cloud.cert?.cert && !cloud.cert.cert.self_signed">
        Its certificate is from {{ cloud.cert.cert.issuer }}, until {{ moment(cloud.cert.cert.not_after) }}; byonas renews it.
      </p>
      <p v-else-if="cloud.cert?.running">byonas is asking Let's Encrypt for its certificate; until then it has a self-signed one.</p>
      <p v-else-if="cloud.cert?.last && !cloud.cert.last.ok">
        Its certificate is self-signed: Let's Encrypt said "{{ cloud.cert.last.message }}"<template v-if="cloud.cert.next"
          >; byonas tries again {{ moment(cloud.cert.next) }}</template
        >.
      </p>
      <p v-else-if="cloud.cert">
        Its certificate is self-signed: browsers and the Nextcloud apps warn about it. With Let's Encrypt set up (System), byonas
        certifies its name too.
      </p>
      <p v-else>
        Its certificate is self-signed: Let's Encrypt only certifies names in a public domain, so browsers and the Nextcloud apps
        warn about it.
      </p>

      <template v-if="cloud.installed && cloud.health?.running">
        <p v-if="cloud.health.error" class="bad-text">Nextcloud does not answer: {{ cloud.health.error }}</p>
        <template v-else>
          <p v-if="cloud.health.last_cron && !cronLate(cloud.health)">Its background jobs ran {{ ago(cloud.health.last_cron) }}.</p>
          <p v-else class="bad-text">
            Its background jobs {{ cloud.health.last_cron ? `last ran ${ago(cloud.health.last_cron)}` : 'have never run' }}: look
            at the cron container in the logs below.
          </p>
          <p v-if="cloud.health.maintenance" class="bad-text">
            It is in maintenance mode: nobody can use it until it is switched off, unless an update is still busy.
          </p>
          <p v-if="cloud.health.needs_upgrade" class="bad-text">
            It waits for its database upgrade: the update did not finish. The logs below say why.
          </p>
        </template>
      </template>

      <p>
        Update pulls the newest Nextcloud {{ cloud.major }}. Before every update byonas dumps the database and takes a snapshot
        of the Nextcloud datasets; the last 3 of each stay.
      </p>
      <p v-if="cloud.next_major">
        Nextcloud {{ cloud.next_major }} is out. Updating to it goes one version at a time: first the dump and the snapshot, then
        Nextcloud upgrades itself as it starts, which takes a few minutes. Apps you added inside Nextcloud may not support it yet.
      </p>

      <div class="cloud-actions">
        <button v-if="cloud.installed && running" type="button" class="compact" @click="folders = true">NAS folders in Nextcloud</button>
        <button
          v-if="cloud.next_major && cloud.installed && running"
          type="button"
          class="compact"
          :disabled="busy || jobRunning"
          @click="stepMajor"
        >
          Update to Nextcloud {{ cloud.next_major }}
        </button>
      </div>

      <template v-if="stack.job">
        <details v-if="stack.job.ended" :class="['job', { 'job--failed': !stack.job.ok }]" :open="!stack.job.ok">
          <summary>
            <span v-if="stack.job.ok">{{ JOB_WORDS[stack.job.action]?.[1] ?? stack.job.action }} {{ ago(stack.job.ended) }}.</span>
            <span v-else>{{ JOB_WORDS[stack.job.action]?.[0] ?? stack.job.action }} failed {{ ago(stack.job.ended) }}.</span>
          </summary>
          <pre class="console">{{ stack.job.output }}</pre>
        </details>
        <div v-else class="job">
          <p>{{ JOB_WORDS[stack.job.action]?.[0] ?? stack.job.action }}…</p>
          <pre class="console">{{ stack.job.output }}</pre>
        </div>
      </template>

      <details v-if="stack.containers.length" class="job" @toggle="toggleLogs">
        <summary>Logs</summary>
        <div class="form-row">
          <select v-model.number="logs.lines" aria-label="Lines" @change="loadLogs">
            <option :value="100">last 100 lines</option>
            <option :value="300">last 300 lines</option>
            <option :value="1000">last 1000 lines</option>
          </select>
          <button type="button" class="compact" :disabled="logs.loading" @click="loadLogs"><Icon name="refresh" />Refresh</button>
        </div>
        <pre class="console">{{ logs.output }}</pre>
      </details>
    </div>
  </section>

  <NextcloudFolders v-if="folders" @close="folders = false" @changed="load" @unauthorized="emit('unauthorized')" />
  <NextcloudDialog v-if="adding" :used-ports="usedPorts()" @close="adding = false" @installed="installed" @unauthorized="emit('unauthorized')" />
</template>
