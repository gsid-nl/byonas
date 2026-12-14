<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import {
  getBackupSnapshots,
  listSnapshot,
  restoreToMachine,
  snapshotDownloadURL,
  Unauthorized,
  type AgentInfo,
  type BackupSnapshot,
  type SnapshotEntry,
  type SnapshotListing,
} from './api'
import EditDialog from './EditDialog.vue'
import Icon from './Icon.vue'
import { bytes } from './format'

// Getting files back from a machine's backups. byonasd reads the backups on
// the NAS with byonas's own key, so browsing and downloading work while the
// machine is off. Restoring on the machine itself goes through its agent,
// always into a new folder, so nothing that is there now is overwritten.

const props = defineProps<{ machine: string; agent?: AgentInfo }>()
const emit = defineEmits<{ close: []; started: []; unauthorized: [] }>()

const snaps = ref<BackupSnapshot[]>([])
const snap = ref('')
const path = ref('/')
const listing = ref<SnapshotListing | null>(null)
const loading = ref(false)
const error = ref('')
const restoring = ref<{ path: string; target: string; error: string; busy: boolean } | null>(null)

function fail(e: unknown) {
  if (e instanceof Unauthorized) emit('unauthorized')
  else error.value = (e as Error).message
}

const current = computed(() => snaps.value.find((s) => s.id === snap.value))

// The folder a backup starts in: where all its folders meet.
function commonDir(paths: string[]): string {
  if (!paths.length) return '/'
  const split = paths.map((p) => p.split('/').filter(Boolean))
  const out: string[] = []
  for (let i = 0; i < split[0].length && split.every((s) => s[i] === split[0][i]); i++) out.push(split[0][i])
  return '/' + out.join('/')
}

async function open(p: string) {
  loading.value = true
  error.value = ''
  restoring.value = null
  try {
    listing.value = await listSnapshot(props.machine, snap.value, p)
    path.value = p
  } catch (e) {
    fail(e)
  } finally {
    loading.value = false
  }
}

onMounted(async () => {
  loading.value = true
  try {
    snaps.value = await getBackupSnapshots(props.machine)
    if (!snaps.value.length) {
      error.value = `${props.machine} has no backups yet.`
      return
    }
    snap.value = snaps.value[0].id
  } catch (e) {
    fail(e)
  } finally {
    loading.value = false
  }
})

// Another backup: the same folder if it has it, else where it starts.
watch(snap, async (_, old) => {
  const start = commonDir(current.value?.paths ?? [])
  if (!old) return open(start)
  await open(path.value)
  if (error.value) await open(start)
})

const crumbs = computed(() => {
  const parts = path.value.split('/').filter(Boolean)
  return [{ name: '/', path: '/' }, ...parts.map((name, i) => ({ name, path: '/' + parts.slice(0, i + 1).join('/') }))]
})

const parent = (p: string) => (p === '/' ? '/' : p.slice(0, p.lastIndexOf('/')) || '/')
const base = (p: string) => (p === '/' ? '' : p.slice(p.lastIndexOf('/') + 1))

function download(p: string, zip: boolean) {
  const a = document.createElement('a')
  a.href = snapshotDownloadURL(props.machine, snap.value, p, zip)
  a.download = ''
  a.click()
}

const online = computed(() => !!props.agent?.seen && Date.now() - Date.parse(props.agent.seen) < 60_000)
const canRestore = computed(() => !!props.agent?.features.includes('restore'))
const restoreNote = computed(() => {
  if (!props.agent) return `${props.machine} has no byonas agent: download the files instead.`
  if (!canRestore.value) return `The agent on ${props.machine} is too old to restore: install the new one, or download the files instead.`
  if (!online.value) return `${props.machine} does not answer now, so restoring on it waits until it is on. Downloading works now.`
  return ''
})

// The agent works with the machine's own paths: on Windows, restic keeps
// C:\Users as /C/Users.
function local(p: string): string {
  if (props.agent?.os !== 'windows') return p
  const m = p.match(/^\/([A-Za-z])(\/.*)?$/)
  return m ? `${m[1]}:\\${(m[2] ?? '').slice(1).replaceAll('/', '\\')}` : p
}

function startRestore(p: string) {
  const d = new Date()
  const pad = (n: number) => String(n).padStart(2, '0')
  const stamp = `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}-${pad(d.getHours())}${pad(d.getMinutes())}`
  const dir = parent(p)
  const sep = props.agent?.os === 'windows' ? '\\' : '/'
  const where = local(dir)
  restoring.value = { path: p, target: `${where.endsWith(sep) ? where : where + sep}restored-${stamp}`, error: '', busy: false }
}

const landsIn = computed(() => {
  const r = restoring.value
  if (!r) return ''
  const sep = props.agent?.os === 'windows' ? '\\' : '/'
  return r.path === '/' ? r.target : `${r.target}${sep}${base(r.path)}`
})

async function doRestore() {
  const r = restoring.value
  if (!r) return
  r.busy = true
  r.error = ''
  try {
    await restoreToMachine(props.machine, { snapshot: snap.value, path: r.path, target: r.target })
    emit('started')
  } catch (e) {
    if (e instanceof Unauthorized) emit('unauthorized')
    else r.error = (e as Error).message
  } finally {
    r.busy = false
  }
}

const when = (s: BackupSnapshot) => new Date(s.time).toLocaleString()
const restorable = (e: SnapshotEntry) => e.type === 'dir' || e.type === 'file'
</script>

<template>
  <EditDialog :title="`Get files back from ${machine}`" subtitle="From its backups on the NAS, also while the machine is off" @close="emit('close')">
    <div class="modal__body">
      <label v-if="snaps.length" class="field">
        Backup
        <select v-model="snap">
          <option v-for="s in snaps" :key="s.id" :value="s.id">
            {{ when(s) }}<template v-if="s.summary">, {{ s.summary.files.toLocaleString() }} files, {{ bytes(s.summary.bytes) }}</template>
          </option>
        </select>
      </label>

      <nav v-if="listing" class="crumbs" aria-label="Folder">
        <template v-for="(c, i) in crumbs" :key="c.path">
          <span v-if="i > 1" class="muted" aria-hidden="true">/</span>
          <button type="button" class="linklike mono" :disabled="c.path === path || loading" @click="open(c.path)">{{ c.name }}</button>
        </template>
        <span class="crumbs__actions">
          <button type="button" class="ghost compact" :disabled="loading" @click="download(path, true)"><Icon name="download" />This folder as zip</button>
          <button v-if="canRestore" type="button" class="ghost compact" :disabled="loading" @click="startRestore(path)">Restore this folder…</button>
        </span>
      </nav>

      <p v-if="error" class="error">{{ error }}</p>

      <form v-if="restoring" class="restore callout stack" @submit.prevent="doRestore">
        <p>
          Put <span class="mono">{{ restoring.path }}</span> back on {{ machine }}, as it was in the backup of
          {{ current ? when(current) : '' }}.
        </p>
        <label class="field">
          Into the new folder
          <input v-model.trim="restoring.target" class="mono" required spellcheck="false" />
        </label>
        <p class="muted small">
          It lands in <span class="mono">{{ landsIn }}</span>. The folder must not exist yet, so nothing on {{ machine }} is
          overwritten: move the files where you want them afterwards.
        </p>
        <p v-if="restoreNote" class="callout callout--warn small">{{ restoreNote }}</p>
        <pre v-if="restoring.error" class="error console">{{ restoring.error }}</pre>
        <div class="form-row">
          <button type="submit" class="primary" :disabled="restoring.busy || !restoring.target">
            {{ restoring.busy ? 'Asking the agent…' : `Restore on ${machine}` }}
          </button>
          <button type="button" class="ghost" @click="restoring = null">Cancel</button>
        </div>
      </form>

      <div v-if="listing" class="table-wrap files">
        <table>
          <thead>
            <tr>
              <th scope="col">Name</th>
              <th scope="col">Size</th>
              <th scope="col">Changed</th>
              <th scope="col"><span class="sr-only">Actions</span></th>
            </tr>
          </thead>
          <tbody>
            <tr v-if="path !== '/'">
              <th scope="row" colspan="4">
                <button type="button" class="linklike" :disabled="loading" @click="open(parent(path))"><Icon name="folder" />..</button>
              </th>
            </tr>
            <tr v-for="e in listing.entries" :key="e.path">
              <th scope="row">
                <button v-if="e.type === 'dir'" type="button" class="linklike" :disabled="loading" @click="open(e.path)">
                  <Icon name="folder" />{{ e.name }}
                </button>
                <span v-else :class="{ muted: !restorable(e) }"><Icon name="file" />{{ e.name }}</span>
              </th>
              <td class="nowrap">{{ e.type === 'file' ? bytes(e.size) : '' }}</td>
              <td class="nowrap muted">{{ new Date(e.mtime).toLocaleString() }}</td>
              <td class="row-actions nowrap">
                <template v-if="restorable(e)">
                  <button type="button" class="ghost compact" :title="e.type === 'dir' ? 'Download as a zip file' : 'Download'" @click="download(e.path, e.type === 'dir')">
                    <Icon name="download" />{{ e.type === 'dir' ? 'Zip' : 'Download' }}
                  </button>
                  <button v-if="canRestore" type="button" class="ghost compact" @click="startRestore(e.path)">Restore…</button>
                </template>
              </td>
            </tr>
            <tr v-if="!listing.entries.length">
              <td colspan="4" class="muted">This folder is empty in this backup.</td>
            </tr>
          </tbody>
        </table>
        <p v-if="listing.more" class="muted small">This folder has more entries than byonas shows: download it as zip to get all of them.</p>
      </div>
      <p v-else-if="loading" class="muted">Reading the backup…</p>
      <p v-if="!canRestore && restoreNote" class="muted small">{{ restoreNote }}</p>
    </div>
  </EditDialog>
</template>

<style scoped>
.crumbs {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.35rem;
}

.crumbs__actions {
  display: flex;
  gap: 0.25rem;
  margin-left: auto;
}

.files {
  max-height: 55vh;
  overflow: auto;
}

.files th[scope='row'] {
  font-weight: 400;
}

.files .icon {
  margin-right: 0.4rem;
  vertical-align: -0.15em;
}

.nowrap {
  white-space: nowrap;
}
</style>
