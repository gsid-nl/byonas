<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import {
  checkUpdates,
  createStack,
  getCompose,
  getDatasets,
  getStackLogs,
  getStacks,
  saveCompose,
  stackAction,
  Unauthorized,
  type Container,
  type Stack,
  type StackAction,
  type UpdateState,
} from './api'
import { ago, bytes } from './format'
import Icon from './Icon.vue'
import ComposeEditor from './ComposeEditor.vue'
import { useLive } from './live'

// Apps are Docker Compose stacks: one folder per app in /opt/stacks, as
// Dockge keeps them. One row per app, filtered and sorted; a row opens to
// its containers, logs and compose file. Starting, stopping and updating run
// in the background on the NAS; the row shows how it went.

const emit = defineEmits<{ unauthorized: [] }>()

const NEW_APP = `services:
  app:
    restart: unless-stopped
`

const stacks = ref<Stack[] | null>(null)
const error = ref('')
const busy = ref('') // the stack an action is being sent for, or 'check'

// The view, kept between visits.
type Filter = 'all' | 'running' | 'stopped' | 'problems' | 'updates'
type SortKey = 'name' | 'status' | 'memory' | 'cpu' | 'update'
const VIEW_KEY = 'byonas-apps'
const saved = (() => {
  try {
    return JSON.parse(localStorage.getItem(VIEW_KEY) ?? '{}')
  } catch {
    return {}
  }
})()
const filter = ref<Filter>(saved.filter ?? 'all')
const sortKey = ref<SortKey>(saved.sort ?? 'name')
const sortDesc = ref<boolean>(saved.desc ?? false)
const query = ref('')
watch([filter, sortKey, sortDesc], () =>
  localStorage.setItem(VIEW_KEY, JSON.stringify({ filter: filter.value, sort: sortKey.value, desc: sortDesc.value })),
)

// The open row and what its detail shows.
const open = ref('')
const tab = ref<'logs' | 'compose'>('logs')
const logs = ref({ output: '', lines: 300, loading: false })
const compose = ref({ file: '', content: '', saved: false, loaded: false, saving: false })
const detailError = ref('')

// What the compose editor suggests and warns about: the datasets as
// folders, and the ports other apps publish already.
const folders = ref<string[]>([])
function loadFolders() {
  getDatasets()
    .then((ds) => (folders.value = ds.filter((d) => d.mounted && d.mountpoint).map((d) => d.mountpoint!)))
    .catch(() => {})
}
function usedPorts(except = ''): Record<string, string> {
  const out: Record<string, string> = {}
  for (const s of stacks.value ?? [])
    if (s.name !== except) for (const c of s.containers) for (const p of c.ports) out[p.split('->')[0]] = s.name
  return out
}

// The new app form.
const creating = ref<{ name: string; content: string } | null>(null)
const createError = ref('')


const key = (s: Stack) => `${s.name}@${s.dir}`
const jobRunning = (s: Stack) => !!s.job && !s.job.ended
const current = computed(() => stacks.value?.find((s) => key(s) === open.value))

const JOB_WORDS: Record<string, [string, string]> = {
  up: ['Starting', 'Started'],
  stop: ['Stopping', 'Stopped'],
  restart: ['Restarting', 'Restarted'],
  down: ['Removing the containers', 'Removed the containers'],
  update: ['Updating', 'Updated'],
}

function status(s: Stack): { text: string; cls: string; rank: number } {
  if (jobRunning(s)) return { text: `${JOB_WORDS[s.job!.action]?.[0] ?? 'Working'}…`, cls: 'info', rank: 0 }
  if (s.problems.length) return { text: 'Problem', cls: 'warn', rank: 1 }
  switch (s.state) {
    case 'running':
      return { text: 'Running', cls: 'ok', rank: 3 }
    case 'partial':
      return { text: 'Partly running', cls: 'warn', rank: 2 }
    case 'stopped':
      return { text: 'Stopped', cls: '', rank: 4 }
    default:
      return { text: 'Not started', cls: '', rank: 5 }
  }
}

// Updates, most pressing first.
const UPDATE_ORDER: UpdateState[] = ['available', 'restart', 'error', 'unchecked', 'current', 'local', 'pinned']
const UPDATE_WORDS: Record<UpdateState, string> = {
  available: 'Update',
  restart: 'Restart to apply',
  error: 'Check failed',
  unchecked: 'Not checked',
  current: 'Up to date',
  local: 'Built here',
  pinned: 'Pinned',
}
const UPDATE_HELP: Record<UpdateState, string> = {
  available: 'The registry has a newer image. Update pulls it and restarts the app.',
  restart: 'A newer image is downloaded but the app still runs the old one. Update or Restart applies it.',
  error: 'The registry could not be asked',
  unchecked: 'The registry has not been asked yet',
  current: 'The image is the newest the registry has',
  local: 'Built on this machine: there is no registry to ask',
  pinned: 'The compose file names the image by digest, so it never changes',
}

function stackUpdate(s: Stack): UpdateState | undefined {
  return s.containers.map((c) => c.update).sort((a, b) => UPDATE_ORDER.indexOf(a) - UPDATE_ORDER.indexOf(b))[0]
}

function updateTitle(u: UpdateState, cs: Container[]): string {
  const errs = cs.filter((c) => c.update_error).map((c) => c.update_error)
  const checked = Math.max(0, ...cs.map((c) => c.checked ?? 0))
  return [UPDATE_HELP[u] + (errs.length ? `: ${errs[0]}` : '.'), checked ? `Checked ${ago(checked)}.` : ''].filter(Boolean).join(' ')
}

// The container a row stands for: the one people reach, else the first.
function main(s: Stack): Container | undefined {
  return s.containers.find((c) => c.endpoints.length || c.ports.length) ?? s.containers[0]
}

const memory = (cs: Container[]) => cs.reduce((n, c) => n + (c.memory ?? 0), 0)
function cpu(cs: Container[]): number | undefined {
  const read = cs.filter((c) => c.cpu !== undefined)
  return read.length ? read.reduce((n, c) => n + c.cpu!, 0) : undefined
}
const percent = (n: number) => `${n < 10 ? n.toFixed(1) : Math.round(n)}%`

// Where an app is reached: names a reverse proxy serves first, then
// published TCP ports on this NAS.
function links(cs: Container[]): { href: string; text: string }[] {
  const out: { href: string; text: string }[] = []
  const add = (href: string, text: string) => out.some((l) => l.href === href) || out.push({ href, text })
  for (const c of cs) for (const e of c.endpoints) add(e, e.replace(/^https:\/\//, ''))
  for (const c of cs)
    for (const p of c.ports) {
      if (!p.endsWith('/tcp')) continue
      const port = p.split('->')[0]
      add(`http://${window.location.hostname}:${port}/`, `:${port}`)
    }
  return out
}

const shortImage = (ref: string) => ref.replace(/^docker\.io\//, '').replace(/^library\//, '')

function matches(s: Stack, f: Filter): boolean {
  switch (f) {
    case 'running':
      return s.state === 'running' || s.state === 'partial'
    case 'stopped':
      return s.state === 'stopped' || s.state === 'down'
    case 'problems':
      return s.problems.length > 0 || (!!s.job && !!s.job.ended && !s.job.ok)
    case 'updates':
      return s.containers.some((c) => c.update === 'available' || c.update === 'restart')
    default:
      return true
  }
}

const FILTERS: { id: Filter; label: string }[] = [
  { id: 'all', label: 'All' },
  { id: 'running', label: 'Running' },
  { id: 'stopped', label: 'Stopped' },
  { id: 'problems', label: 'Problems' },
  { id: 'updates', label: 'Updates' },
]
const counts = computed(() =>
  Object.fromEntries(FILTERS.map((f) => [f.id, stacks.value?.filter((s) => matches(s, f.id)).length ?? 0])),
)

function searchText(s: Stack): string {
  return [s.name, s.dir, ...s.containers.flatMap((c) => [c.name, c.image, c.version ?? '', ...c.endpoints, ...c.ports])]
    .join(' ')
    .toLowerCase()
}

const rows = computed(() => {
  const q = query.value.trim().toLowerCase()
  const list = (stacks.value ?? []).filter((s) => matches(s, filter.value) && (!q || searchText(s).includes(q)))
  const dir = sortDesc.value ? -1 : 1
  const by: Record<SortKey, (a: Stack, b: Stack) => number> = {
    name: (a, b) => a.name.localeCompare(b.name),
    status: (a, b) => status(a).rank - status(b).rank,
    memory: (a, b) => memory(a.containers) - memory(b.containers),
    cpu: (a, b) => (cpu(a.containers) ?? -1) - (cpu(b.containers) ?? -1),
    update: (a, b) =>
      UPDATE_ORDER.indexOf(stackUpdate(a) ?? 'pinned') - UPDATE_ORDER.indexOf(stackUpdate(b) ?? 'pinned'),
  }
  return list.sort((a, b) => by[sortKey.value](a, b) * dir || a.name.localeCompare(b.name))
})

function sortBy(k: SortKey) {
  if (sortKey.value === k) sortDesc.value = !sortDesc.value
  else {
    sortKey.value = k
    sortDesc.value = k === 'memory' || k === 'cpu' // biggest first
  }
}
const ariaSort = (k: SortKey) => (sortKey.value !== k ? 'none' : sortDesc.value ? 'descending' : 'ascending')

const lastChecked = computed(() =>
  Math.max(0, ...(stacks.value ?? []).flatMap((s) => s.containers.map((c) => c.checked ?? 0))),
)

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
}
// Every 2 seconds while a job runs, else every 5.
useLive(load, () => (stacks.value?.some(jobRunning) ? 2_000 : 5_000))

async function act(s: Stack, action: StackAction) {
  busy.value = key(s)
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

async function check() {
  busy.value = 'check'
  error.value = ''
  try {
    await checkUpdates()
    await load()
  } catch (e) {
    fail(e)
  } finally {
    busy.value = ''
  }
}

async function toggle(s: Stack) {
  if (open.value === key(s)) {
    open.value = ''
    return
  }
  open.value = key(s)
  detailError.value = ''
  logs.value = { output: '', lines: 300, loading: false }
  compose.value = { file: '', content: '', saved: false, loaded: false, saving: false }
  const t = s.containers.length ? 'logs' : 'compose'
  if (tab.value === t) loadTab()
  else tab.value = t
}

async function loadTab() {
  const s = current.value
  if (!s?.managed) return
  detailError.value = ''
  try {
    if (tab.value === 'logs') {
      logs.value.loading = true
      const { output } = await getStackLogs(s.name, logs.value.lines)
      logs.value.output = output || '(no output yet)'
    } else if (!compose.value.loaded) {
      loadFolders()
      const { file, content } = await getCompose(s.name)
      compose.value = { file, content, saved: false, loaded: true, saving: false }
    }
  } catch (e) {
    fail(e, detailError)
  } finally {
    logs.value.loading = false
  }
}
watch(tab, loadTab)

// The open logs follow along, quietly.
async function liveLogs() {
  const s = current.value
  if (!s?.managed || tab.value !== 'logs' || logs.value.loading) return
  try {
    const { output } = await getStackLogs(s.name, logs.value.lines)
    if (current.value && key(current.value) === key(s) && tab.value === 'logs') logs.value.output = output || '(no output yet)'
  } catch {
    // The next run tries again; Refresh shows what is wrong.
  }
}
useLive(liveLogs, 5_000)

async function saveFile(s: Stack) {
  compose.value.saving = true
  detailError.value = ''
  try {
    await saveCompose(s.name, compose.value.content)
    compose.value.saved = true
    await load()
  } catch (e) {
    fail(e, detailError)
  } finally {
    compose.value.saving = false
  }
}

async function create() {
  const c = creating.value
  if (!c) return
  busy.value = 'create'
  createError.value = ''
  try {
    await createStack(c.name.trim(), c.content)
    creating.value = null
    await load()
  } catch (e) {
    fail(e, createError)
  } finally {
    busy.value = ''
  }
}

</script>

<template>
  <header class="page__head">
    <div>
      <h1>Apps</h1>
      <p>Docker Compose stacks, one folder per app in /opt/stacks. byonas adds no files of its own: each folder also works with plain docker compose.</p>
    </div>
    <div class="actions">
      <button type="button" @click="(creating = creating ? null : { name: '', content: NEW_APP }), loadFolders()"><Icon name="plus" />New app</button>
    </div>
  </header>

  <p v-if="error" class="error" role="alert">{{ error }}</p>

  <section v-if="creating" class="card">
    <header class="card__head">
      <h2>New app</h2>
      <div class="actions">
        <button type="button" class="ghost compact" @click="creating = null">Cancel</button>
      </div>
    </header>
    <form class="card__body" @submit.prevent="create">
      <label class="field">
        Name (also the folder in /opt/stacks)
        <input v-model="creating.name" required pattern="[a-z0-9][a-z0-9_\-]*" maxlength="63" placeholder="for example: jellyfin" spellcheck="false" />
      </label>
      <ComposeEditor v-model="creating.content" :used-ports="usedPorts()" :folders="folders" />
      <pre v-if="createError" class="error console">{{ createError }}</pre>
      <div class="form-row">
        <button type="submit" class="primary" :disabled="busy === 'create'">{{ busy === 'create' ? 'Checking…' : 'Create' }}</button>
        <span class="muted small">docker compose checks the file first; a file it rejects is not saved.</span>
      </div>
    </form>
  </section>

  <section class="card">
    <div class="toolbar">
      <label class="search">
        <Icon name="search" />
        <input v-model="query" type="search" placeholder="Filter by name, image or address" aria-label="Filter apps" />
      </label>
      <div class="segmented" role="group" aria-label="Show">
        <button v-for="f in FILTERS" :key="f.id" type="button" :aria-pressed="filter === f.id" @click="filter = f.id">
          {{ f.label }}<span class="count">{{ counts[f.id] }}</span>
        </button>
      </div>
      <span class="toolbar__end">
        <span v-if="lastChecked" class="muted small">Updates checked {{ ago(lastChecked) }}</span>
        <button type="button" class="compact" :disabled="busy === 'check'" @click="check">
          <Icon name="refresh" />{{ busy === 'check' ? 'Checking…' : 'Check for updates' }}
        </button>
      </span>
    </div>

    <div v-if="stacks?.length" class="table-wrap">
      <table class="apps">
        <thead>
          <tr>
            <th scope="col" :aria-sort="ariaSort('name')"><button type="button" class="sort" @click="sortBy('name')">App</button></th>
            <th scope="col" :aria-sort="ariaSort('status')"><button type="button" class="sort" @click="sortBy('status')">Status</button></th>
            <th scope="col">Image</th>
            <th scope="col">Version</th>
            <th scope="col">Endpoint</th>
            <th scope="col" class="num" :aria-sort="ariaSort('memory')"><button type="button" class="sort" @click="sortBy('memory')">Memory</button></th>
            <th scope="col" class="num" :aria-sort="ariaSort('cpu')"><button type="button" class="sort" @click="sortBy('cpu')">CPU</button></th>
            <th scope="col" :aria-sort="ariaSort('update')"><button type="button" class="sort" @click="sortBy('update')">Updates</button></th>
            <th scope="col"><span class="sr-only">Actions</span></th>
          </tr>
        </thead>
        <tbody>
          <template v-for="s in rows" :key="key(s)">
            <tr :class="['row', { 'row--open': open === key(s) }]" @click="toggle(s)">
              <th scope="row">
                <button type="button" class="tree" :aria-expanded="open === key(s)">
                  <Icon name="chevron" />
                  <span>{{ s.name }}</span>
                </button>
                <span v-if="s.job?.ended && !s.job.ok" class="sub bad-text">{{ JOB_WORDS[s.job.action]?.[0] ?? s.job.action }} failed {{ ago(s.job.ended) }}</span>
                <span v-else-if="!s.managed" class="sub">outside /opt/stacks</span>
                <span v-else-if="!s.file" class="sub">no compose file yet</span>
              </th>
              <td>
                <span :class="['badge', status(s).cls]" :title="s.problems.join('\n') || main(s)?.status">{{ status(s).text }}</span>
              </td>
              <td>
                <template v-if="main(s)">
                  <span class="mono small">{{ shortImage(main(s)!.image) }}</span>
                  <span v-if="s.containers.length > 1" class="more" :title="s.containers.map((c) => shortImage(c.image)).join('\n')">+{{ s.containers.length - 1 }}</span>
                </template>
                <span v-else class="muted">–</span>
              </td>
              <td class="mono small">{{ main(s)?.version || '–' }}</td>
              <td class="links">
                <template v-for="(l, i) in links(s.containers)" :key="l.href">
                  <a v-if="i < 2" :href="l.href" target="_blank" rel="noopener" @click.stop>{{ l.text }}</a>
                </template>
                <span v-if="links(s.containers).length > 2" class="more" :title="links(s.containers).slice(2).map((l) => l.text).join('\n')">+{{ links(s.containers).length - 2 }}</span>
                <span v-if="!links(s.containers).length" class="muted">–</span>
              </td>
              <td class="num">
                <template v-if="memory(s.containers)">{{ bytes(memory(s.containers)) }}</template>
                <span v-else class="muted">–</span>
                <span v-if="s.containers.length === 1 && s.containers[0].memory_limit" class="sub">of {{ bytes(s.containers[0].memory_limit) }}</span>
              </td>
              <td class="num">
                <template v-if="cpu(s.containers) !== undefined">{{ percent(cpu(s.containers)!) }}</template>
                <span v-else class="muted">–</span>
              </td>
              <td>
                <template v-if="stackUpdate(s)">
                  <span v-if="stackUpdate(s) === 'available' || stackUpdate(s) === 'restart'" class="badge info" :title="updateTitle(stackUpdate(s)!, s.containers)">{{ UPDATE_WORDS[stackUpdate(s)!] }}</span>
                  <span v-else :class="['small', stackUpdate(s) === 'error' ? 'bad-text' : 'muted']" :title="updateTitle(stackUpdate(s)!, s.containers)">{{ UPDATE_WORDS[stackUpdate(s)!] }}</span>
                </template>
                <span v-else class="muted">–</span>
              </td>
              <td class="row-actions" @click.stop>
                <template v-if="s.managed && !jobRunning(s)">
                  <button v-if="s.state === 'running' || s.state === 'partial'" type="button" class="icon-btn" title="Stop" aria-label="Stop" :disabled="busy === key(s)" @click="act(s, 'stop')"><Icon name="stop" /></button>
                  <button v-else type="button" class="icon-btn" title="Start" aria-label="Start" :disabled="busy === key(s) || !s.file" @click="act(s, 'up')"><Icon name="play" /></button>
                  <button type="button" class="icon-btn" title="Restart" aria-label="Restart" :disabled="busy === key(s) || s.state === 'down'" @click="act(s, 'restart')"><Icon name="refresh" /></button>
                  <button
                    type="button"
                    :class="['icon-btn', { 'icon-btn--accent': stackUpdate(s) === 'available' || stackUpdate(s) === 'restart' }]"
                    title="Update: pull the images, then restart what changed"
                    aria-label="Update"
                    :disabled="busy === key(s) || !s.file"
                    @click="act(s, 'update')"
                  >
                    <Icon name="download" />
                  </button>
                </template>
              </td>
            </tr>

            <template v-if="open === key(s)">
              <tr v-for="c in s.containers" :key="c.name" class="row--child">
                <th scope="row" class="mono">{{ c.service || c.name }}</th>
                <td :class="['small', { 'bad-text': c.state === 'restarting' || c.health === 'unhealthy' }]">{{ c.status }}</td>
                <td class="mono small">{{ shortImage(c.image) }}</td>
                <td class="mono small">{{ c.version || '–' }}</td>
                <td class="links">
                  <a v-for="l in links([c])" :key="l.href" :href="l.href" target="_blank" rel="noopener">{{ l.text }}</a>
                </td>
                <td class="num">
                  <template v-if="c.memory">{{ bytes(c.memory) }}</template>
                  <span v-if="c.memory_limit" class="sub">of {{ bytes(c.memory_limit) }}</span>
                </td>
                <td class="num">{{ c.cpu !== undefined ? percent(c.cpu) : '' }}</td>
                <td :class="['small', c.update === 'available' || c.update === 'restart' ? 'accent-text' : c.update === 'error' ? 'bad-text' : 'muted']" :title="updateTitle(c.update, [c])">
                  {{ UPDATE_WORDS[c.update] }}
                </td>
                <td />
              </tr>

              <tr class="detail">
                <td colspan="9">
                  <div class="stack">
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

                    <p v-if="!s.managed" class="muted">
                      Runs from <span class="mono">{{ s.dir }}</span>, outside /opt/stacks: byonas shows it but leaves it alone.
                    </p>

                    <template v-else>
                      <div class="form-row">
                        <div class="segmented" role="group" aria-label="Show">
                          <button v-if="s.containers.length" type="button" :aria-pressed="tab === 'logs'" @click="tab = 'logs'">Logs</button>
                          <button type="button" :aria-pressed="tab === 'compose'" @click="tab = 'compose'">Compose file</button>
                        </div>
                        <template v-if="tab === 'logs'">
                          <select v-model.number="logs.lines" aria-label="Lines" @change="loadTab">
                            <option :value="100">last 100 lines</option>
                            <option :value="300">last 300 lines</option>
                            <option :value="1000">last 1000 lines</option>
                          </select>
                          <button type="button" class="compact" :disabled="logs.loading" @click="loadTab"><Icon name="refresh" />Refresh</button>
                        </template>
                        <span class="actions">
                          <button v-if="s.state === 'stopped'" type="button" class="compact danger" :disabled="busy === key(s) || jobRunning(s)" @click="act(s, 'down')">
                            Remove containers
                          </button>
                        </span>
                      </div>

                      <pre v-if="detailError" class="error console">{{ detailError }}</pre>

                      <pre v-if="tab === 'logs'" class="console">{{ logs.output || (logs.loading ? 'Reading…' : '') }}</pre>

                      <template v-else-if="compose.loaded">
                        <label class="small muted mono">{{ s.dir }}/{{ compose.file }}</label>
                        <ComposeEditor v-model="compose.content" :used-ports="usedPorts(s.name)" :folders="folders" @update:model-value="compose.saved = false" />
                        <div class="form-row">
                          <button type="button" class="primary" :disabled="compose.saving" @click="saveFile(s)">{{ compose.saving ? 'Checking…' : 'Save' }}</button>
                          <span class="muted small">docker compose checks the file first; a file it rejects is not saved.</span>
                        </div>
                        <p v-if="compose.saved" class="callout callout--ok">
                          Saved. Running containers keep the old settings until the app is started again:
                          <button type="button" class="compact" :disabled="jobRunning(s)" @click="act(s, 'up')">Apply now</button>
                        </p>
                      </template>
                    </template>
                  </div>
                </td>
              </tr>
            </template>
          </template>

          <tr v-if="!rows.length">
            <td colspan="9" class="empty">
              No apps match.
              <button type="button" class="ghost compact" @click="(filter = 'all'), (query = '')">Show all</button>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
    <p v-else-if="stacks" class="empty">No apps yet. A folder in /opt/stacks with a compose.yaml is an app.</p>
    <p v-else-if="!error" class="empty">Reading the apps…</p>
  </section>
</template>
