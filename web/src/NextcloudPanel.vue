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
import { Download, Play, Plus, RotateCw, Square } from '@lucide/vue'
import { Button } from '@/components/ui/button'
import { Card, CardAction, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { NativeSelect } from '@/components/ui/native-select'
import LogView from './components/LogView.vue'
import Notice from './components/Notice.vue'
import StateBadge, { type StateKind } from './components/StateBadge.vue'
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

const state = computed((): { text: string; cls: StateKind } => {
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
  <Notice v-if="error" kind="bad">{{ error }}</Notice>

  <Card v-if="stacks && !stack">
    <CardHeader>
      <CardTitle class="font-semibold">Your own cloud</CardTitle>
      <CardDescription>
        Nextcloud on the NAS: your files, photos, calendars and contacts in the browser and in its apps for phones and computers, without someone else's cloud.
        byonas sets it up in a few questions and keeps its certificate, updates and backups going.
      </CardDescription>
      <CardAction>
        <Button @click="adding = true"><Plus />Add Nextcloud</Button>
      </CardAction>
    </CardHeader>
  </Card>

  <Card v-else-if="stack && cloud && !cloud.set">
    <CardHeader>
      <CardTitle class="font-semibold">Nextcloud</CardTitle>
      <CardDescription>
        There is an app <span class="font-mono">nextcloud</span> in /opt/stacks that byonas did not set up. It stays on the Apps page, as it is.
      </CardDescription>
    </CardHeader>
  </Card>

  <Card v-else-if="stack && cloud">
    <CardHeader class="border-b">
      <CardTitle class="flex flex-wrap items-center gap-2.5 font-semibold">
        Nextcloud <StateBadge v-if="state.text" :kind="state.cls">{{ state.text }}</StateBadge>
      </CardTitle>
      <CardDescription>
        At <a :href="url" target="_blank" rel="noopener" class="break-all text-primary underline">{{ url }}</a
        ><template v-if="cloud.health?.version">, version {{ cloud.health.version }}</template>. The compose stack is in
        <span class="font-mono">/opt/stacks/nextcloud</span>.
      </CardDescription>
      <CardAction class="flex flex-wrap justify-end gap-2">
        <Button v-if="stack.state !== 'running'" variant="outline" size="sm" :disabled="busy || jobRunning" @click="act('up')"><Play />Start</Button>
        <Button v-else variant="outline" size="sm" :disabled="busy || jobRunning" @click="act('stop')"><Square />Stop</Button>
        <Button variant="outline" size="sm" :disabled="busy || jobRunning" @click="act('update')"><Download />Update</Button>
      </CardAction>
    </CardHeader>

    <CardContent class="grid gap-3">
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
        Its certificate is self-signed: browsers and the Nextcloud apps warn about it. With Let's Encrypt set up (System), byonas certifies its name too.
      </p>
      <p v-else>
        Its certificate is self-signed: Let's Encrypt only certifies names in a public domain, so browsers and the Nextcloud apps warn about it.
      </p>

      <template v-if="cloud.installed && cloud.health?.running">
        <Notice v-if="cloud.health.error" kind="bad">Nextcloud does not answer: {{ cloud.health.error }}</Notice>
        <template v-else>
          <p v-if="cloud.health.last_cron && !cronLate(cloud.health)">Its background jobs ran {{ ago(cloud.health.last_cron) }}.</p>
          <Notice v-else kind="bad">
            Its background jobs {{ cloud.health.last_cron ? `last ran ${ago(cloud.health.last_cron)}` : 'have never run' }}: look at the cron container in the
            logs below.
          </Notice>
          <Notice v-if="cloud.health.maintenance" kind="bad">
            It is in maintenance mode: nobody can use it until it is switched off, unless an update is still busy.
          </Notice>
          <Notice v-if="cloud.health.needs_upgrade" kind="bad">It waits for its database upgrade: the update did not finish. The logs below say why.</Notice>
        </template>
      </template>

      <p>
        Update pulls the newest Nextcloud {{ cloud.major }}. Before every update byonas dumps the database and takes a snapshot of the Nextcloud datasets; the
        last 3 of each stay.
      </p>
      <p v-if="cloud.next_major">
        Nextcloud {{ cloud.next_major }} is out. Updating to it goes one version at a time: first the dump and the snapshot, then Nextcloud upgrades itself as it
        starts, which takes a few minutes. Apps you added inside Nextcloud may not support it yet.
      </p>

      <div v-if="(cloud.installed && running) || cloud.next_major" class="flex flex-wrap gap-2">
        <Button v-if="cloud.installed && running" variant="outline" size="sm" @click="folders = true">NAS folders in Nextcloud</Button>
        <Button v-if="cloud.next_major && cloud.installed && running" variant="outline" size="sm" :disabled="busy || jobRunning" @click="stepMajor">
          Update to Nextcloud {{ cloud.next_major }}
        </Button>
      </div>

      <template v-if="stack.job">
        <details v-if="stack.job.ended" :open="!stack.job.ok">
          <summary :class="['cursor-pointer text-sm font-medium', { 'text-bad': !stack.job.ok }]">
            <template v-if="stack.job.ok">{{ JOB_WORDS[stack.job.action]?.[1] ?? stack.job.action }} {{ ago(stack.job.ended) }}.</template>
            <template v-else>{{ JOB_WORDS[stack.job.action]?.[0] ?? stack.job.action }} failed {{ ago(stack.job.ended) }}.</template>
          </summary>
          <LogView class="mt-2">{{ stack.job.output }}</LogView>
        </details>
        <div v-else class="grid gap-2">
          <p class="text-sm font-medium">{{ JOB_WORDS[stack.job.action]?.[0] ?? stack.job.action }}…</p>
          <LogView>{{ stack.job.output }}</LogView>
        </div>
      </template>

      <details v-if="stack.containers.length" @toggle="toggleLogs">
        <summary class="cursor-pointer text-sm font-medium">Logs</summary>
        <div class="mt-2 grid gap-2">
          <div class="flex flex-wrap gap-2">
            <NativeSelect v-model.number="logs.lines" size="sm" aria-label="Lines" @change="loadLogs">
              <option :value="100">last 100 lines</option>
              <option :value="300">last 300 lines</option>
              <option :value="1000">last 1000 lines</option>
            </NativeSelect>
            <Button variant="outline" size="sm" :disabled="logs.loading" @click="loadLogs"><RotateCw />Refresh</Button>
          </div>
          <LogView>{{ logs.output }}</LogView>
        </div>
      </details>
    </CardContent>
  </Card>

  <NextcloudFolders v-if="folders" @close="folders = false" @changed="load" @unauthorized="emit('unauthorized')" />
  <NextcloudDialog v-if="adding" :used-ports="usedPorts()" @close="adding = false" @installed="installed" @unauthorized="emit('unauthorized')" />
</template>
