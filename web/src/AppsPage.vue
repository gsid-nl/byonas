<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref } from 'vue'
import {
  createStack,
  getCompose,
  getStackLogs,
  getStacks,
  saveCompose,
  stackAction,
  Unauthorized,
  type Stack,
  type StackAction,
} from './api'
import { ago } from './format'
import Icon from './Icon.vue'

// Apps are Docker Compose stacks: one folder per app in /opt/stacks, as
// Dockge keeps them. Starting, stopping and updating run in the background
// on the NAS; the card shows how it went.

const emit = defineEmits<{ unauthorized: [] }>()

const NEW_APP = `services:
  app:
    image:
    restart: unless-stopped
    ports:
      - "8080:80"
    volumes:
      - ./data:/data
`

const stacks = ref<Stack[] | null>(null)
const error = ref('')
const busy = ref('')

// One panel at a time: the logs of a stack, its compose file, or a new app.
type Panel = { kind: 'logs'; stack: string; output: string; lines: number } | { kind: 'edit'; stack: string; file: string; content: string; saved: boolean } | { kind: 'new'; name: string; content: string }
const panel = ref<Panel | null>(null)
const panelError = ref('')
const panelEl = ref<HTMLElement | null>(null)

let timer: number | undefined

const running = computed(() => stacks.value?.some((s) => s.job && !s.job.ended) ?? false)

function fail(e: unknown, target = error) {
  if (e instanceof Unauthorized) emit('unauthorized')
  else target.value = (e as Error).message
}

async function load() {
  try {
    stacks.value = await getStacks()
    error.value = ''
  } catch (e) {
    fail(e)
  }
  // Every 2 seconds while a job runs, else every 15.
  window.clearTimeout(timer)
  timer = window.setTimeout(load, running.value ? 2000 : 15000)
}

async function act(s: Stack, action: StackAction) {
  busy.value = s.name
  error.value = ''
  try {
    await stackAction(s.name, action)
    await load()
  } catch (e) {
    fail(e)
  } finally {
    busy.value = ''
  }
}

async function open(p: Panel) {
  panel.value = p
  panelError.value = ''
  await nextTick()
  panelEl.value?.scrollIntoView({ behavior: 'smooth', block: 'start' })
}

async function showLogs(s: Stack, lines = 300) {
  try {
    const { output } = await getStackLogs(s.name, lines)
    await open({ kind: 'logs', stack: s.name, output: output || '(no output yet)', lines })
  } catch (e) {
    fail(e)
  }
}

async function edit(s: Stack) {
  try {
    const { file, content } = await getCompose(s.name)
    await open({ kind: 'edit', stack: s.name, file, content, saved: false })
  } catch (e) {
    fail(e)
  }
}

async function save() {
  const p = panel.value
  if (!p || p.kind === 'logs') return
  busy.value = 'panel'
  panelError.value = ''
  try {
    if (p.kind === 'edit') {
      await saveCompose(p.stack, p.content)
      p.saved = true
    } else {
      await createStack(p.name.trim(), p.content)
      panel.value = null
    }
    await load()
  } catch (e) {
    fail(e, panelError)
  } finally {
    busy.value = ''
  }
}

function stateBadge(s: Stack): { text: string; cls: string } {
  if (s.problems.length) return { text: 'Problem', cls: 'warn' }
  switch (s.state) {
    case 'running':
      return { text: 'Running', cls: 'ok' }
    case 'partial':
      return { text: 'Partly running', cls: 'warn' }
    case 'stopped':
      return { text: 'Stopped', cls: '' }
    default:
      return { text: 'Not started', cls: '' }
  }
}

const JOB_WORDS: Record<string, [string, string]> = {
  up: ['Starting', 'Started'],
  stop: ['Stopping', 'Stopped'],
  restart: ['Restarting', 'Restarted'],
  down: ['Removing the containers', 'Removed the containers'],
  update: ['Updating: pulling images, then restarting what changed', 'Updated'],
}

// A published port, as a link to the app on this NAS.
function portLink(p: string): { href: string; text: string } {
  const port = p.split('->')[0]
  return { href: `http://${window.location.hostname}:${port}/`, text: `:${port}` }
}

onMounted(load)
onBeforeUnmount(() => window.clearTimeout(timer))
</script>

<template>
  <header class="page__head">
    <div>
      <h1>Apps</h1>
      <p>Docker Compose stacks, one folder per app in /opt/stacks. byonas adds no files of its own: each folder also works with plain docker compose.</p>
    </div>
    <div class="actions">
      <button type="button" @click="open({ kind: 'new', name: '', content: NEW_APP })"><Icon name="plus" />New app</button>
    </div>
  </header>

  <p v-if="error" class="error" role="alert">{{ error }}</p>

  <section v-if="panel" ref="panelEl" class="card">
    <header class="card__head">
      <h2 v-if="panel.kind === 'logs'">Logs of {{ panel.stack }}</h2>
      <h2 v-else-if="panel.kind === 'edit'">
        <span class="mono">{{ panel.stack }}/{{ panel.file }}</span>
      </h2>
      <h2 v-else>New app</h2>
      <div class="actions">
        <template v-if="panel.kind === 'logs'">
          <select v-model.number="panel.lines" aria-label="Lines" @change="showLogs({ name: panel.stack } as Stack, panel.lines)">
            <option :value="100">last 100 lines</option>
            <option :value="300">last 300 lines</option>
            <option :value="1000">last 1000 lines</option>
          </select>
          <button type="button" class="compact" @click="showLogs({ name: panel.stack } as Stack, panel.lines)"><Icon name="refresh" />Refresh</button>
        </template>
        <button type="button" class="ghost compact" @click="panel = null">Close</button>
      </div>
    </header>

    <div class="card__body">
      <pre v-if="panel.kind === 'logs'" class="console">{{ panel.output }}</pre>

      <template v-else>
        <label v-if="panel.kind === 'new'" class="field">
          Name (also the folder in /opt/stacks)
          <input v-model="panel.name" required pattern="[a-z0-9][a-z0-9_\-]*" maxlength="63" placeholder="for example: jellyfin" spellcheck="false" />
        </label>
        <textarea v-model="panel.content" class="code" spellcheck="false" aria-label="Compose file" @input="panel.kind === 'edit' && (panel.saved = false)" />
        <pre v-if="panelError" class="error console">{{ panelError }}</pre>
        <div class="form-row">
          <button type="button" class="primary" :disabled="busy === 'panel'" @click="save">
            {{ panel.kind === 'new' ? 'Create' : busy === 'panel' ? 'Checking…' : 'Save' }}
          </button>
          <span class="muted small">docker compose checks the file first; a file it rejects is not saved.</span>
        </div>
        <p v-if="panel.kind === 'edit' && panel.saved" class="callout callout--ok">
          Saved. Running containers keep the old settings until the app is started again:
          <button type="button" class="compact" @click="act({ name: panel.stack } as Stack, 'up')">Apply now</button>
        </p>
      </template>
    </div>
  </section>

  <p v-if="stacks && !stacks.length" class="card empty">No apps yet. A folder in /opt/stacks with a compose.yaml is an app.</p>
  <p v-else-if="!stacks && !error" class="muted">Reading the apps…</p>

  <div v-if="stacks?.length" class="grid grid--pools">
    <article v-for="s in stacks" :key="s.name + s.dir" class="card">
      <header class="card__head">
        <h2>{{ s.name }}</h2>
        <span :class="['badge', stateBadge(s).cls]">{{ stateBadge(s).text }}</span>
        <span class="actions small">
          <template v-for="c in s.containers" :key="c.name">
            <a v-for="p in c.ports" :key="p" :href="portLink(p).href" target="_blank" rel="noopener">{{ portLink(p).text }}</a>
          </template>
        </span>
      </header>
      <div class="card__body">
        <div v-if="s.containers.length" class="mini">
          <table>
            <tbody>
              <tr v-for="c in s.containers" :key="c.name">
                <th scope="row" class="mono">{{ c.service || c.name }}</th>
                <td class="muted small">{{ c.image }}</td>
                <td :class="['small', { 'bad-text': c.state === 'restarting' || c.health === 'unhealthy' }]">{{ c.status }}</td>
              </tr>
            </tbody>
          </table>
        </div>
        <p v-else-if="s.file" class="muted">Not started yet.</p>
        <p v-else class="muted">No compose file in {{ s.dir }} yet.</p>

        <ul v-if="s.problems.length" class="callout callout--warn problems">
          <li v-for="p in s.problems" :key="p">{{ p }}</li>
        </ul>

        <template v-if="s.job">
          <details v-if="s.job.ended" :class="['job', { 'job--failed': !s.job.ok }]" :open="!s.job.ok">
            <summary>
              <span v-if="s.job.ok">{{ JOB_WORDS[s.job.action]?.[1] ?? s.job.action }} {{ ago(s.job.ended) }}.</span>
              <span v-else>{{ JOB_WORDS[s.job.action]?.[0] ?? s.job.action }} failed {{ ago(s.job.ended) }}.</span>
            </summary>
            <pre class="console">{{ s.job.output }}</pre>
          </details>
          <div v-else class="job">
            <p>{{ JOB_WORDS[s.job.action]?.[0] ?? s.job.action }}…</p>
            <pre class="console">{{ s.job.output }}</pre>
          </div>
        </template>

        <div v-if="s.managed" class="form-row">
          <template v-if="!(s.job && !s.job.ended)">
            <button v-if="s.state !== 'running'" type="button" class="compact" :disabled="busy === s.name || !s.file" @click="act(s, 'up')">Start</button>
            <button v-if="s.state === 'running' || s.state === 'partial'" type="button" class="compact" :disabled="busy === s.name" @click="act(s, 'restart')">Restart</button>
            <button v-if="s.state === 'running' || s.state === 'partial'" type="button" class="compact" :disabled="busy === s.name" @click="act(s, 'stop')">Stop</button>
            <button v-if="s.file" type="button" class="compact" :disabled="busy === s.name" @click="act(s, 'update')">Update</button>
            <button v-if="s.state === 'stopped'" type="button" class="compact danger" :disabled="busy === s.name" @click="act(s, 'down')">Remove containers</button>
          </template>
          <span class="actions">
            <button v-if="s.containers.length" type="button" class="ghost compact" @click="showLogs(s)">Logs</button>
            <button type="button" class="ghost compact" @click="edit(s)">Edit</button>
          </span>
        </div>
        <p v-else class="muted small">Runs from <span class="mono">{{ s.dir }}</span>, outside /opt/stacks: byonas shows it but leaves it alone.</p>
      </div>
    </article>
  </div>
</template>
