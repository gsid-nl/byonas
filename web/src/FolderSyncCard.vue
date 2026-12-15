<script setup lang="ts">
import { computed, ref } from 'vue'
import { Plus } from '@lucide/vue'
import {
  addFolderSync,
  allowFolderSync,
  getDatasets,
  getFolderSyncs,
  pauseFolderSync,
  removeFolderSync,
  Unauthorized,
  type AgentInfo,
  type FolderSync,
  type SyncState,
} from './api'
import { Button } from '@/components/ui/button'
import { Card, CardAction, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { NativeSelect } from '@/components/ui/native-select'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { cn } from '@/lib/utils'
import FormField from './components/FormField.vue'
import LogView from './components/LogView.vue'
import Notice from './components/Notice.vue'
import StateBadge, { type StateKind } from './components/StateBadge.vue'
import EditDialog from './EditDialog.vue'
import FolderPicker from './FolderPicker.vue'
import HelpForm from './HelpForm.vue'
import HelpSection from './HelpSection.vue'
import { ago } from './format'
import { useLive } from './live'

// Folders on a machine that its agent keeps the same as a folder on the
// NAS, within seconds of a change on either side. The Backups page passes
// its agents, which carry how each sync goes.

const props = defineProps<{ agents: Record<string, AgentInfo> }>()
const emit = defineEmits<{ unauthorized: [] }>()

const syncs = ref<FolderSync[] | null>(null)
const error = ref('')
const busy = ref('')
const nasFolders = ref<string[]>([])
const adding = ref<{ machine: string; local: string[]; typed: string; tree: boolean; folder: string; error: string } | null>(null)
const removing = ref<{ sync: FolderSync; error: string } | null>(null)

function fail(e: unknown, set: (m: string) => void = (m) => (error.value = m)) {
  if (e instanceof Unauthorized) emit('unauthorized')
  else set((e as Error).message)
}

async function load() {
  try {
    syncs.value = await getFolderSyncs()
    error.value = ''
  } catch (e) {
    fail(e)
  }
}

// Agents that sync folders: Linux agents of this version and newer.
const syncAgents = computed(() =>
  Object.entries(props.agents)
    .filter(([, a]) => a.features.includes('sync'))
    .map(([name]) => name)
    .sort(),
)

const online = (a: AgentInfo | undefined) => !!a?.seen && Date.now() - Date.parse(a.seen) < 120_000

function state(s: FolderSync): SyncState | undefined {
  return props.agents[s.machine]?.syncs?.find((x) => x.id === s.id)
}

function badge(s: FolderSync): { text: string; cls: StateKind } {
  const st = state(s)
  const a = props.agents[s.machine]
  if (s.paused) return { text: 'Paused', cls: '' }
  if (!a) return { text: 'No agent', cls: 'bad' }
  if (!online(a)) return { text: 'Agent away', cls: 'warn' }
  if (!a.features.includes('sync')) return { text: 'Agent too old', cls: 'warn' }
  if (!st || (!st.last && !st.running)) return { text: 'Starting', cls: 'info' }
  if (st.deletes) return { text: 'Waits for you', cls: 'warn' }
  if (st.error) return { text: 'Failed', cls: 'bad' }
  if (st.running) return { text: 'Syncing', cls: 'info' }
  if (st.skipped) return { text: 'Partly', cls: 'warn' }
  return { text: 'In sync', cls: 'ok' }
}

const plural = (n: number, word: string) => `${n} ${word}${n === 1 ? '' : 's'}`
const unix = (t: string) => Date.parse(t) / 1000

// done is what the rounds did since the agent started, in words.
function done(st: SyncState): string {
  const parts: string[] = []
  if (st.uploaded) parts.push(`${st.uploaded} to the NAS`)
  if (st.downloaded) parts.push(`${st.downloaded} from the NAS`)
  if (st.deleted_there) parts.push(`${st.deleted_there} deleted on the NAS`)
  if (st.deleted_here) parts.push(`${st.deleted_here} deleted here`)
  if (st.conflicts) parts.push(plural(st.conflicts, 'conflict'))
  return parts.join(', ')
}

// How quickly changes are seen.
function pace(s: FolderSync, st: SyncState | undefined): string {
  if (!st) return ''
  if (st.watching && s.watched) return 'Changes on both sides sync within seconds.'
  if (!st.watching && !s.watched) return 'Checks both sides every minute: neither can be watched.'
  return st.watching ? 'Checks the NAS folder every minute: it cannot be watched.' : 'Checks the folder on the machine every minute: it cannot be watched.'
}

async function act(id: string, what: string, f: () => Promise<void>) {
  busy.value = what + id
  try {
    await f()
    await load()
  } catch (e) {
    fail(e)
  } finally {
    busy.value = ''
  }
}

const canBrowse = (name: string) => !!props.agents[name]?.features.includes('browse') && online(props.agents[name])

async function startAdd() {
  const machine = syncAgents.value[0] ?? ''
  adding.value = { machine, local: [], typed: '', tree: canBrowse(machine), folder: '', error: '' }
  if (!nasFolders.value.length) {
    try {
      nasFolders.value = (await getDatasets())
        .filter((d) => d.type === 'filesystem' && d.mounted && d.mountpoint?.startsWith('/') && d.mountpoint.split('/').length > 2)
        .map((d) => d.mountpoint!)
        .sort()
    } catch {
      // no ZFS: the folder is typed in
    }
  }
}

function pickMachine(machine: string) {
  const a = adding.value!
  a.machine = machine
  a.local = []
  a.tree = canBrowse(machine)
}

const localPath = computed(() => (adding.value ? (adding.value.tree ? (adding.value.local[0] ?? '') : adding.value.typed) : ''))

async function add() {
  const a = adding.value!
  a.error = ''
  if (!localPath.value) {
    a.error = 'Pick the folder on the machine.'
    return
  }
  busy.value = 'add'
  try {
    await addFolderSync({ machine: a.machine, local: localPath.value, folder: a.folder })
    adding.value = null
    await load()
  } catch (e) {
    fail(e, (m) => (a.error = m))
  } finally {
    busy.value = ''
  }
}

async function remove() {
  const r = removing.value!
  r.error = ''
  busy.value = 'remove'
  try {
    await removeFolderSync(r.sync.id)
    removing.value = null
    await load()
  } catch (e) {
    fail(e, (m) => (r.error = m))
  } finally {
    busy.value = ''
  }
}

// A line under a cell's main text; cn lets a colour replace the grey.
const sub = 'block text-xs font-normal text-muted-foreground'

useLive(load, 30_000)
</script>

<template>
  <Card v-if="syncs && (syncs.length || Object.keys(agents).length)" class="gap-0 pb-0">
    <CardHeader class="border-b">
      <CardTitle class="font-semibold">Folder sync</CardTitle>
      <CardDescription>
        Folders on a machine that its agent keeps the same as a folder on the NAS. What is deleted on one side goes to the trash on the other
        (<span class="font-mono">.byonas-trash</span> in the folder) for 30 days; when both sides changed a file, both versions stay.
      </CardDescription>
      <CardAction>
        <Button variant="outline" :disabled="!syncAgents.length || !!busy" @click="startAdd"><Plus />Add folder</Button>
      </CardAction>
    </CardHeader>
    <Notice v-if="error" kind="bad" class="m-4">{{ error }}</Notice>
    <Notice v-if="!syncAgents.length" kind="info" class="m-4">
      No agent here can sync folders yet: that needs the agent of this byonas on a Linux machine. Use Update agent at the machine above.
    </Notice>

    <!-- On a phone every sync is a block of its own instead of a row. -->
    <Table v-if="syncs.length" class="max-xl:block">
      <TableHeader class="max-xl:hidden">
        <TableRow>
          <TableHead>Folder</TableHead>
          <TableHead class="w-72">Last change</TableHead>
          <TableHead class="w-36">Status</TableHead>
          <TableHead class="w-72"><span class="sr-only">Actions</span></TableHead>
        </TableRow>
      </TableHeader>
      <TableBody class="max-xl:block">
        <TableRow
          v-for="s in syncs"
          :key="s.id"
          class="align-top max-xl:grid max-xl:grid-cols-[minmax(0,1fr)_auto] max-xl:gap-x-3 max-xl:gap-y-2 max-xl:p-4 [&>td]:align-top max-xl:[&>td]:p-0!"
        >
          <TableCell class="whitespace-normal">
            <span class="block font-semibold">{{ s.machine }}</span>
            <span class="block font-mono text-sm break-all">{{ s.local }}</span>
            <span :class="sub">on the NAS: <span class="font-mono break-all">{{ s.folder }}</span></span>
            <span v-if="!s.paused && pace(s, state(s))" :class="sub">{{ pace(s, state(s)) }}</span>
          </TableCell>
          <TableCell class="whitespace-normal max-xl:col-span-2">
            <div class="grid gap-1">
              <template v-if="state(s)">
                <span v-if="state(s)!.changed" :title="new Date(state(s)!.changed!).toLocaleString()">{{ ago(unix(state(s)!.changed!)) }}</span>
                <span v-else-if="state(s)!.last" class="text-muted-foreground">Nothing changed since the agent started</span>
                <span v-if="done(state(s)!)" :class="sub">Since the agent started: {{ done(state(s)!) }}</span>
                <span v-if="state(s)!.last" :class="sub">Last checked {{ ago(unix(state(s)!.last!)) }}</span>
                <span v-if="state(s)!.error" :class="cn(sub, state(s)!.deletes ? 'text-warn' : 'text-bad')">{{ state(s)!.error }}</span>
                <span v-if="state(s)!.skipped" :class="cn(sub, 'text-warn')" :title="state(s)!.problems?.join('\n')">
                  {{ plural(state(s)!.skipped!, 'file') }} left for the next round<template v-if="state(s)!.problems?.length">: {{ state(s)!.problems![0] }}</template>
                </span>
              </template>
              <span v-else-if="!s.paused" class="text-muted-foreground">The agent has not reported on it yet</span>
            </div>
          </TableCell>
          <TableCell class="max-xl:col-start-2 max-xl:row-start-1 max-xl:justify-self-end">
            <StateBadge :kind="badge(s).cls">{{ badge(s).text }}</StateBadge>
          </TableCell>
          <TableCell class="max-xl:col-span-2">
            <div class="flex flex-wrap justify-end gap-1 xl:flex-nowrap max-xl:justify-start">
              <Button
                v-if="state(s)?.deletes && !s.paused"
                variant="outline"
                size="sm"
                :disabled="!!busy"
                @click="act(s.id, 'allow', () => allowFolderSync(s.id))"
              >
                Allow {{ state(s)!.deletes }} deletes
              </Button>
              <Button variant="ghost" size="sm" :disabled="!!busy" @click="act(s.id, 'pause', () => pauseFolderSync(s.id, !s.paused))">
                {{ s.paused ? 'Resume' : 'Pause' }}
              </Button>
              <Button variant="ghost" size="sm" :disabled="!!busy" @click="removing = { sync: s, error: '' }">Remove</Button>
            </div>
          </TableCell>
        </TableRow>
      </TableBody>
    </Table>
    <CardContent v-else class="p-8 text-center text-muted-foreground">
      No folder is synced yet: Add folder keeps a folder on a machine the same as one on the NAS.
    </CardContent>
  </Card>

  <EditDialog v-if="adding" title="Sync a folder" subtitle="The agent starts within seconds" @close="adding = null">
    <form class="p-5" @submit.prevent="add">
      <HelpForm>
        <HelpSection title="Machine">
          <FormField label="Machine">
            <NativeSelect :model-value="adding.machine" required class="w-full" @update:model-value="pickMachine(String($event))">
              <option v-for="m in syncAgents" :key="m" :value="m">{{ m }}</option>
            </NativeSelect>
          </FormField>
          <template #help>
            <p>A machine with the byonas agent, on Linux. An agent older than this byonas does not sync folders: install the new one on the machine first.</p>
          </template>
        </HelpSection>
        <HelpSection title="On the machine">
          <template v-if="adding.tree">
            <FolderPicker
              :key="adding.machine"
              v-model:paths="adding.local"
              :excludes="[]"
              single
              :machine="adding.machine"
              :os="agents[adding.machine]?.os ?? 'linux'"
              @unauthorized="emit('unauthorized')"
            />
            <p class="text-sm text-muted-foreground">
              {{ adding.local.length ? `Syncs ${adding.local[0]}` : 'Pick a folder.' }}
            </p>
            <div>
              <Button type="button" variant="ghost" size="sm" @click="adding.tree = false">Type the folder instead</Button>
            </div>
          </template>
          <template v-else>
            <FormField label="Folder on the machine">
              <Input v-model.trim="adding.typed" class="font-mono" required pattern="/.+" placeholder="for example: /home/you/Documents" spellcheck="false" />
            </FormField>
            <div v-if="canBrowse(adding.machine)">
              <Button type="button" variant="ghost" size="sm" @click="adding.tree = true">Pick from the folders of {{ adding.machine }}</Button>
            </div>
          </template>
          <template #help>
            <p>
              The folder must be there. Everything in it is synced, with the folders inside it; symbolic links are skipped. The first round copies what
              is missing on either side and deletes nothing.
            </p>
          </template>
        </HelpSection>
        <HelpSection title="On the NAS">
          <FormField label="Folder on the NAS">
            <Input v-model.trim="adding.folder" class="font-mono" list="sync-folders" required pattern="/.+/.+" placeholder="for example: /tank/sync/laptop" spellcheck="false" />
            <datalist id="sync-folders">
              <option v-for="f in nasFolders" :key="f" :value="f" />
            </datalist>
          </FormField>
          <template #help>
            <p>
              byonas makes the folder when it is not there yet, inside one that is; new files get the owner of the folder. The suggestions are your
              datasets. Two syncs cannot share a folder, nor one inside the other.
            </p>
          </template>
        </HelpSection>
      </HelpForm>
      <LogView v-if="adding.error" class="mt-4 text-bad">{{ adding.error }}</LogView>
      <div class="mt-4 flex flex-wrap gap-2">
        <Button type="submit" :disabled="busy === 'add'">{{ busy === 'add' ? 'Adding…' : 'Sync this folder' }}</Button>
        <Button type="button" variant="ghost" @click="adding = null">Cancel</Button>
      </div>
    </form>
  </EditDialog>

  <EditDialog v-if="removing" :title="`Stop syncing ${removing.sync.local}`" @close="removing = null">
    <form class="grid gap-4 p-5" @submit.prevent="remove">
      <p class="text-sm">
        The files stay on {{ removing.sync.machine }} and in <span class="font-mono break-all">{{ removing.sync.folder }}</span> on the NAS; they are just no longer
        kept the same. Pause instead to stop for a while and go on later.
      </p>
      <LogView v-if="removing.error" class="text-bad">{{ removing.error }}</LogView>
      <div class="flex flex-wrap gap-2">
        <Button type="submit" :disabled="busy === 'remove'">{{ busy === 'remove' ? 'Removing…' : 'Stop syncing' }}</Button>
        <Button type="button" variant="ghost" @click="removing = null">Cancel</Button>
      </div>
    </form>
  </EditDialog>
</template>
