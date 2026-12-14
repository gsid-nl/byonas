<script setup lang="ts">
import { Download, File as FileIcon, Folder } from '@lucide/vue'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { NativeSelect } from '@/components/ui/native-select'
import FormField from './components/FormField.vue'
import LogView from './components/LogView.vue'
import Notice from './components/Notice.vue'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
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

// On a phone each entry is a block: name and buttons on top, size and date under it.
const ROW = 'max-md:grid max-md:grid-cols-[minmax(0,1fr)_auto] max-md:items-center max-md:gap-x-3 max-md:gap-y-1 max-md:px-3 max-md:py-2.5 max-md:[&>td]:p-0!'
</script>

<template>
  <EditDialog :title="`Get files back from ${machine}`" subtitle="From its backups on the NAS, also while the machine is off" @close="emit('close')">
    <div class="grid gap-4 p-5">
      <FormField v-if="snaps.length" label="Backup">
        <NativeSelect v-model="snap">
          <option v-for="s in snaps" :key="s.id" :value="s.id">
            {{ when(s) }}<template v-if="s.summary">, {{ s.summary.files.toLocaleString() }} files, {{ bytes(s.summary.bytes) }}</template>
          </option>
        </NativeSelect>
      </FormField>

      <nav v-if="listing" class="flex flex-wrap items-center gap-x-1.5 gap-y-2" aria-label="Folder">
        <template v-for="(c, i) in crumbs" :key="c.path">
          <span v-if="i > 1" class="text-muted-foreground" aria-hidden="true">/</span>
          <Button variant="link" class="h-auto p-0 font-mono" type="button" :disabled="c.path === path || loading" @click="open(c.path)">{{ c.name }}</Button>
        </template>
        <span class="ml-auto flex flex-wrap gap-1">
          <Button variant="ghost" size="sm" type="button" :disabled="loading" @click="download(path, true)"><Download />This folder as zip</Button>
          <Button v-if="canRestore" variant="ghost" size="sm" type="button" :disabled="loading" @click="startRestore(path)">Restore this folder…</Button>
        </span>
      </nav>

      <Notice v-if="error" kind="bad">{{ error }}</Notice>

      <form v-if="restoring" class="grid gap-4 rounded-lg border bg-muted/40 p-4" @submit.prevent="doRestore">
        <p>
          Put <span class="font-mono break-all">{{ restoring.path }}</span> back on {{ machine }}, as it was in the backup of
          {{ current ? when(current) : '' }}.
        </p>
        <FormField label="Into the new folder">
          <Input v-model.trim="restoring.target" class="font-mono" required spellcheck="false" />
        </FormField>
        <p class="text-sm text-muted-foreground">
          It lands in <span class="font-mono break-all">{{ landsIn }}</span>. The folder must not exist yet, so nothing on {{ machine }} is overwritten: move
          the files where you want them afterwards.
        </p>
        <Notice v-if="restoreNote" kind="warn">{{ restoreNote }}</Notice>
        <LogView v-if="restoring.error" class="text-bad">{{ restoring.error }}</LogView>
        <div class="flex flex-wrap items-end gap-3">
          <Button type="submit" :disabled="restoring.busy || !restoring.target">
            {{ restoring.busy ? 'Asking the agent…' : `Restore on ${machine}` }}
          </Button>
          <Button variant="ghost" type="button" @click="restoring = null">Cancel</Button>
        </div>
      </form>

      <div v-if="listing" class="grid gap-2">
        <div class="max-h-[55vh] overflow-auto rounded-lg border">
          <Table class="max-md:block">
            <TableHeader class="max-md:hidden">
              <TableRow>
                <TableHead>Name</TableHead>
                <TableHead class="w-24">Size</TableHead>
                <TableHead class="w-48">Changed</TableHead>
                <TableHead class="w-44"><span class="sr-only">Actions</span></TableHead>
              </TableRow>
            </TableHeader>
            <TableBody class="max-md:block">
              <TableRow v-if="path !== '/'" class="max-md:block">
                <TableCell colspan="4" class="max-md:block">
                  <Button variant="link" class="h-auto p-0" type="button" :disabled="loading" @click="open(parent(path))"><Folder />..</Button>
                </TableCell>
              </TableRow>
              <TableRow v-for="e in listing.entries" :key="e.path" :class="ROW">
                <TableCell class="whitespace-normal">
                  <Button v-if="e.type === 'dir'" variant="link" class="h-auto p-0 text-left whitespace-normal" type="button" :disabled="loading" @click="open(e.path)">
                    <Folder />{{ e.name }}
                  </Button>
                  <span v-else :class="['inline-flex items-start gap-2 break-all', { 'text-muted-foreground': !restorable(e) }]"
                    ><FileIcon class="mt-0.5 size-4 shrink-0" />{{ e.name }}</span
                  >
                </TableCell>
                <TableCell class="text-muted-foreground max-md:col-span-2 max-md:text-xs md:whitespace-nowrap md:text-foreground">
                  {{ e.type === 'file' ? bytes(e.size) : '' }}<span class="md:hidden"> {{ new Date(e.mtime).toLocaleString() }}</span>
                </TableCell>
                <TableCell class="whitespace-nowrap text-muted-foreground max-md:hidden">{{ new Date(e.mtime).toLocaleString() }}</TableCell>
                <TableCell class="max-md:col-start-2 max-md:row-start-1 max-md:justify-self-end">
                  <div v-if="restorable(e)" class="flex justify-end gap-1">
                    <Button
                      variant="ghost"
                      size="sm"
                      type="button"
                      :title="e.type === 'dir' ? 'Download as a zip file' : 'Download'"
                      @click="download(e.path, e.type === 'dir')"
                    >
                      <Download /><span class="max-sm:sr-only">{{ e.type === 'dir' ? 'Zip' : 'Download' }}</span>
                    </Button>
                    <Button v-if="canRestore" variant="ghost" size="sm" type="button" @click="startRestore(e.path)">Restore…</Button>
                  </div>
                </TableCell>
              </TableRow>
              <TableRow v-if="!listing.entries.length" class="max-md:block">
                <TableCell colspan="4" class="text-muted-foreground max-md:block">This folder is empty in this backup.</TableCell>
              </TableRow>
            </TableBody>
          </Table>
        </div>
        <p v-if="listing.more" class="text-sm text-muted-foreground">This folder has more entries than byonas shows: download it as zip to get all of them.</p>
      </div>
      <p v-else-if="loading" class="text-muted-foreground">Reading the backup…</p>
      <p v-if="!canRestore && restoreNote" class="text-sm text-muted-foreground">{{ restoreNote }}</p>
    </div>
  </EditDialog>
</template>
