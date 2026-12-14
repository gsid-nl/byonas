<script setup lang="ts">
import { computed, ref } from 'vue'
import { deleteShare, getDatasets, getShares, setShare, Unauthorized, type NfsClient, type NfsExport, type SharesStatus } from './api'
import { NFS_ACCESS, NFS_SQUASH, NFS_WHO, NFS_WRITES, whoKind } from './choices'
import ChoicePicker from './ChoicePicker.vue'
import EditDialog from './EditDialog.vue'
import HelpForm from './HelpForm.vue'
import HelpSection from './HelpSection.vue'
import { Plus } from '@lucide/vue'
import { Button } from '@/components/ui/button'
import { Card, CardAction, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import FormField from './components/FormField.vue'
import LogView from './components/LogView.vue'
import Notice from './components/Notice.vue'
import PageHead from './components/PageHead.vue'
import StateBadge, { type StateKind } from './components/StateBadge.vue'
import InstallButton from './InstallButton.vue'
import SmbShares from './SmbShares.vue'
import { useLive } from './live'
import SubTabs from './SubTabs.vue'
import { useTab } from './nav'

// NFS shares: the exports in /etc/exports. byonas changes only the lines of
// the shares changed here; comments and lines it does not know stay as they
// are, and shares written elsewhere are shown but left alone.

const emit = defineEmits<{ unauthorized: [] }>()

const status = ref<SharesStatus | null>(null)
const error = ref('')
const busy = ref('')
const folders = ref<string[]>([])

// One client in the form: kind is how Who was picked.
interface Row {
  kind: string
  client: NfsClient
}
const editing = ref<{ path: string; isNew: boolean; rows: Row[] } | null>(null)
const formError = ref('')

function fail(e: unknown) {
  if (e instanceof Unauthorized) emit('unauthorized')
  else error.value = (e as Error).message
}

async function load() {
  try {
    status.value = await getShares()
    error.value = ''
  } catch (e) {
    fail(e)
  }
}

async function loadFolders() {
  try {
    folders.value = (await getDatasets())
      .filter((d) => d.type === 'filesystem' && d.mounted && d.mountpoint?.startsWith('/'))
      .map((d) => d.mountpoint!)
  } catch (e) {
    fail(e)
  }
}

// The network the browser reaches the NAS on, as a guess for Who.
const host = window.location.hostname
const network = /^(\d+\.\d+\.\d+)\.\d+$/.exec(host)?.[1]
const guess = network && !host.startsWith('127.') ? `${network}.0/24` : ''

const newClient = (h = guess): NfsClient => ({ host: h, access: 'rw', writes: 'sync', squash: 'root_squash', other: [] })

function setKind(r: Row, kind: string) {
  r.kind = kind
  if (kind === 'everyone') r.client.host = '*'
  else if (kind === 'network') r.client.host = guess
  else r.client.host = ''
}

function startNew() {
  editing.value = { path: '', isNew: true, rows: [{ kind: whoKind(guess || '*'), client: newClient(guess || '*') }] }
  formError.value = ''
  loadFolders()
}

function startEdit(e: NfsExport) {
  editing.value = {
    path: e.path,
    isNew: false,
    rows: e.clients.map((c) => ({ kind: whoKind(c.host), client: { ...c, other: [...c.other] } })),
  }
  formError.value = ''
}

function addClient() {
  editing.value!.rows.push({ kind: 'host', client: newClient('') })
}

const shared = computed(() => new Set(status.value?.exports.map((e) => e.path)))
const suggestions = computed(() => folders.value.filter((f) => !shared.value.has(f)))

function hostProblem(r: Row, i: number): string {
  const h = r.client.host
  if (!h) return r.kind === 'network' ? 'Name a network, such as 192.168.1.0/24.' : 'Name an address or host name.'
  if (h.startsWith('-') || /[\s(),#"]/.test(h)) return 'Not a host, network or *.'
  if (editing.value!.rows.some((x, j) => j !== i && x.client.host === h)) return `${h} is named twice.`
  return ''
}

const mountCommand = computed(() => {
  const p = editing.value?.path || '/folder'
  const name = p.split('/').filter(Boolean).pop() ?? 'share'
  return `sudo mount -t nfs ${host}:${p} /mnt/${name}`
})

async function save() {
  const ed = editing.value!
  formError.value = ''
  if (ed.rows.some((r, i) => hostProblem(r, i))) {
    formError.value = 'Fix the clients marked above first.'
    return
  }
  busy.value = 'save'
  try {
    await setShare(
      ed.path,
      ed.rows.map((r) => r.client),
    )
    editing.value = null
    await load()
  } catch (e) {
    if (e instanceof Unauthorized) emit('unauthorized')
    else formError.value = (e as Error).message
  } finally {
    busy.value = ''
  }
}

async function remove(e: NfsExport) {
  if (!window.confirm(`Stop sharing ${e.path}? Machines that have it mounted lose it; the files stay.`)) return
  busy.value = e.path
  error.value = ''
  try {
    await deleteShare(e.path)
    if (editing.value?.path === e.path) editing.value = null
    await load()
  } catch (err) {
    fail(err)
  } finally {
    busy.value = ''
  }
}

const ACCESS_WORDS: Record<string, string> = { rw: 'read and write', ro: 'read only' }

function state(e: NfsExport): { text: string; cls: StateKind; title: string } {
  if (e.missing) return { text: 'Folder missing', cls: 'bad', title: `${e.path} is not a folder on this machine` }
  if (!status.value?.running) return { text: 'Not served', cls: 'warn', title: 'The NFS server is not running' }
  if (!e.active) return { text: 'Not active', cls: 'warn', title: 'In the file, but not in the server\'s export table: exportfs -ra loads it' }
  return { text: 'Shared', cls: 'ok', title: 'In the server\'s export table' }
}

const tab = useTab('shares', ['nfs', 'smb', 'passwords'] as const)

useLive(load, 15_000)

// On a phone every share is a block of its own: folder and state on top.
const row = 'max-md:grid max-md:grid-cols-[minmax(0,1fr)_auto] max-md:gap-x-3 max-md:gap-y-1.5 max-md:p-4 max-md:[&>td]:p-0!'
</script>

<template>
  <PageHead title="Shares">
    <p class="text-muted-foreground">
      Folders other machines open over the network. NFS is what Linux and most media players speak; SMB is how Windows shares files, and macOS, phones and TVs
      speak it too. byonas keeps both in their usual files and changes only the shares you change here.
    </p>
  </PageHead>

  <SubTabs
    page="shares"
    :current="tab"
    :tabs="[
      { id: 'nfs', label: 'NFS', count: status?.exports.length },
      { id: 'smb', label: 'SMB' },
      { id: 'passwords', label: 'Accounts' },
    ]"
  />

  <template v-if="tab === 'nfs'">
    <Notice v-if="error" kind="bad">{{ error }}</Notice>
    <Notice v-if="status && !status.installed" kind="warn">
      <p>The NFS server is not installed.</p>
      <InstallButton name="nfs-kernel-server" @done="load">nfs-kernel-server</InstallButton>
    </Notice>
    <Notice v-else-if="status && !status.running" kind="warn">
      The NFS server is installed but not running, so nothing is shared. On the NAS, as root:
      <code class="font-mono text-xs">systemctl enable --now nfs-server</code>
    </Notice>

    <EditDialog v-if="editing" :title="editing.isNew ? 'New NFS share' : `NFS share ${editing.path}`" subtitle="/etc/exports" @close="editing = null">
      <form class="p-5" @submit.prevent="save">
        <HelpForm>
          <template #intro>
            <p>A share lets other machines mount a folder of the NAS over the network, with NFS. Each client is a machine or network with its own rights.</p>
            <p>On a Linux client: <code class="font-mono text-xs break-all">{{ mountCommand }}</code> (the folder in /mnt must exist).</p>
            <p class="text-muted-foreground">byonas writes one line in /etc/exports and runs exportfs, which checks it; when it refuses, the old file is put back.</p>
          </template>
          <HelpSection v-if="editing.isNew" title="Folder">
            <FormField label="Folder">
              <Input
                v-model.trim="editing.path"
                class="font-mono"
                list="share-folders"
                required
                pattern="/.+"
                placeholder="for example: /tank/media"
                spellcheck="false"
              />
            </FormField>
            <template #help>
              <p>The folder on the NAS to share; the suggestions are your datasets.</p>
              <p class="text-muted-foreground">
                A dataset of its own is best: it gets its own snapshots, quota and compression, and a share cannot reach past it into other datasets.
              </p>
            </template>
          </HelpSection>
          <datalist id="share-folders">
            <option v-for="f in suggestions" :key="f" :value="f" />
          </datalist>

          <section v-for="(r, i) in editing.rows" :key="i" class="grid gap-5 rounded-lg border p-4">
            <header class="flex items-center justify-between gap-3">
              <strong>Client {{ i + 1 }}</strong>
              <Button v-if="editing.rows.length > 1" type="button" variant="ghost" size="sm" @click="editing.rows.splice(i, 1)">Remove client</Button>
            </header>
            <ChoicePicker :model-value="r.kind" :topic="NFS_WHO" label="Who" :name="`who-${i}`" @update:model-value="(k: string) => setKind(r, k)" />
            <HelpSection v-if="r.kind !== 'everyone'" :title="r.kind === 'network' ? 'Network' : 'Address'">
              <FormField :label="r.kind === 'network' ? 'Network' : 'Address or host name'">
                <Input
                  v-model.trim="r.client.host"
                  class="font-mono"
                  spellcheck="false"
                  :aria-invalid="!!hostProblem(r, i) || undefined"
                  :placeholder="r.kind === 'network' ? '192.168.1.0/24' : '192.168.1.20 or tv.lan'"
                />
                <template v-if="hostProblem(r, i)" #hint><span class="text-bad">{{ hostProblem(r, i) }}</span></template>
              </FormField>
              <template #help>
                <p v-if="r.kind === 'network'">
                  A network as address/prefix: 192.168.1.0/24 is every address from 192.168.1.0 to 192.168.1.255. A wildcard such as *.lan also works, for names
                  the NAS can look up.
                </p>
                <p v-else>One address, or a host name the NAS can look up. Give the machine a fixed address in your router, or a changed address locks it out.</p>
              </template>
            </HelpSection>
            <ChoicePicker v-model="r.client.access" :topic="NFS_ACCESS" label="Access" :name="`access-${i}`" />
            <ChoicePicker v-model="r.client.squash" :topic="NFS_SQUASH" label="Users" :name="`squash-${i}`" />
            <Notice v-if="r.client.squash === 'no_root_squash' && r.kind !== 'host'" kind="warn">
              Root stays root for {{ r.kind === 'everyone' ? 'every machine' : 'every machine in this network' }}: anyone with root on one of them owns this share.
            </Notice>
            <ChoicePicker v-model="r.client.writes" :topic="NFS_WRITES" label="Writes" :name="`writes-${i}`" />
            <p v-if="r.client.other.length" class="text-sm text-muted-foreground">Also kept for this client: {{ r.client.other.join(', ') }}.</p>
          </section>

          <div>
            <Button type="button" variant="outline" size="sm" @click="addClient"><Plus />Add client</Button>
          </div>

          <LogView v-if="formError" class="text-bad">{{ formError }}</LogView>
          <div class="flex flex-wrap gap-2">
            <Button type="submit" :disabled="busy === 'save'">{{ busy === 'save' ? 'Saving…' : editing.isNew ? 'Share' : 'Save' }}</Button>
            <Button type="button" variant="ghost" @click="editing = null">Cancel</Button>
          </div>
        </HelpForm>
      </form>
    </EditDialog>

    <Card v-if="status" class="gap-0 pb-0">
      <CardHeader class="border-b">
        <CardTitle class="font-semibold">NFS</CardTitle>
        <CardDescription>For Linux, macOS and media players. Kept in /etc/exports.</CardDescription>
        <CardAction>
          <Button variant="outline" :disabled="!status.installed || !!editing?.isNew" @click="startNew"><Plus />New share</Button>
        </CardAction>
      </CardHeader>
      <Table v-if="status.exports.length" class="max-md:block">
        <TableHeader class="max-md:hidden">
          <TableRow>
            <TableHead>Folder</TableHead>
            <TableHead class="w-1/3">Who</TableHead>
            <TableHead class="w-32">Status</TableHead>
            <TableHead class="w-40"><span class="sr-only">Actions</span></TableHead>
          </TableRow>
        </TableHeader>
        <TableBody class="max-md:block">
          <TableRow v-for="e in status.exports" :key="e.file + e.line" :class="row">
            <TableCell>
              <span class="font-mono font-semibold break-all">{{ e.path }}</span>
              <span v-if="!e.editable" class="block text-xs text-muted-foreground">{{ e.why }}{{ e.file === '/etc/exports' ? `: line ${e.line}` : '' }}</span>
            </TableCell>
            <TableCell class="max-md:col-span-2">
              <ul class="grid gap-1">
                <li v-for="c in e.clients" :key="c.host">
                  <span class="font-mono break-all">{{ c.host }}</span>
                  <span class="text-xs text-muted-foreground">
                    {{ ACCESS_WORDS[c.access] }}<template v-if="c.squash !== 'root_squash'">, {{ c.squash === 'all_squash' ? 'everyone one user' : 'root stays root' }}</template
                    ><template v-if="c.writes === 'async'">, async</template>
                  </span>
                </li>
              </ul>
            </TableCell>
            <TableCell class="max-md:col-start-2 max-md:row-start-1 max-md:justify-self-end">
              <StateBadge :kind="state(e).cls" :title="state(e).title">{{ state(e).text }}</StateBadge>
            </TableCell>
            <TableCell class="max-md:col-span-2">
              <div v-if="e.editable" class="flex justify-end gap-1 max-md:justify-start">
                <Button variant="ghost" size="sm" :disabled="!!busy" @click="startEdit(e)">Edit</Button>
                <Button variant="ghost" size="sm" :disabled="!!busy" @click="remove(e)">Remove</Button>
              </div>
            </TableCell>
          </TableRow>
        </TableBody>
      </Table>
      <p v-else class="p-8 text-center text-muted-foreground">
        Nothing is shared over NFS yet{{ status.installed ? ': New share picks a folder and who may mount it.' : '.' }}
      </p>
    </Card>
  </template>

  <SmbShares v-else :part="tab === 'smb' ? 'shares' : 'passwords'" @unauthorized="emit('unauthorized')" />
</template>
