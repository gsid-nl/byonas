<script setup lang="ts">
import { computed, ref } from 'vue'
import { deleteShare, getDatasets, getShares, setShare, Unauthorized, type NfsClient, type NfsExport, type SharesStatus } from './api'
import { NFS_ACCESS, NFS_SQUASH, NFS_WHO, NFS_WRITES, whoKind } from './choices'
import ChoicePicker from './ChoicePicker.vue'
import HelpForm from './HelpForm.vue'
import HelpSection from './HelpSection.vue'
import Icon from './Icon.vue'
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

function state(e: NfsExport): { text: string; cls: string; title: string } {
  if (e.missing) return { text: 'Folder missing', cls: 'bad', title: `${e.path} is not a folder on this machine` }
  if (!status.value?.running) return { text: 'Not served', cls: 'warn', title: 'The NFS server is not running' }
  if (!e.active) return { text: 'Not active', cls: 'warn', title: 'In the file, but not in the server\'s export table: exportfs -ra loads it' }
  return { text: 'Shared', cls: 'ok', title: 'In the server\'s export table' }
}

const tab = useTab('shares', ['nfs', 'smb', 'passwords'] as const)

useLive(load, 15_000)
</script>

<template>
  <header class="page__head">
    <div>
      <h1>Shares</h1>
      <p>
        Folders other machines open over the network. NFS is what Linux and most media players speak; SMB is how Windows
        shares files, and macOS, phones and TVs speak it too. byonas keeps both in their usual files and changes only the
        shares you change here.
      </p>
    </div>
  </header>

  <SubTabs
    page="shares"
    :current="tab"
    :tabs="[
      { id: 'nfs', label: 'NFS', count: status?.exports.length },
      { id: 'smb', label: 'SMB' },
      { id: 'passwords', label: 'Samba passwords' },
    ]"
  />

  <template v-if="tab === 'nfs'">
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <div v-if="status && !status.installed" class="callout callout--warn">
      <p>The NFS server is not installed.</p>
      <InstallButton name="nfs-kernel-server" @done="load">nfs-kernel-server</InstallButton>
    </div>
    <p v-else-if="status && !status.running" class="callout callout--warn">
      The NFS server is installed but not running, so nothing is shared. On the NAS, as root:
      <code>systemctl enable --now nfs-server</code>
    </p>

    <section v-if="editing" class="card">
      <header class="card__head">
        <h2>{{ editing.isNew ? 'New NFS share' : `NFS share ${editing.path}` }}</h2>
        <div class="actions">
          <button type="button" class="ghost compact" @click="editing = null">Cancel</button>
        </div>
      </header>
      <form class="card__body" @submit.prevent="save">
        <HelpForm>
          <template #intro>
            <p>A share lets other machines mount a folder of the NAS over the network, with NFS. Each client is a machine or network with its own rights.</p>
            <p>On a Linux client: <code>{{ mountCommand }}</code> (the folder in /mnt must exist).</p>
            <p class="muted">byonas writes one line in /etc/exports and runs exportfs, which checks it; when it refuses, the old file is put back.</p>
          </template>
          <HelpSection v-if="editing.isNew" title="Folder">
            <label class="field">
              Folder
              <input v-model.trim="editing.path" class="mono" list="share-folders" required pattern="/.+" placeholder="for example: /tank/media" spellcheck="false" />
            </label>
            <template #help>
              <p>The folder on the NAS to share; the suggestions are your datasets.</p>
              <p class="muted">A dataset of its own is best: it gets its own snapshots, quota and compression, and a share cannot reach past it into other datasets.</p>
            </template>
          </HelpSection>
          <datalist id="share-folders">
            <option v-for="f in suggestions" :key="f" :value="f" />
          </datalist>

          <section v-for="(r, i) in editing.rows" :key="i" class="svc">
            <header class="svc__head">
              <strong>Client {{ i + 1 }}</strong>
              <button v-if="editing.rows.length > 1" type="button" class="ghost compact" @click="editing.rows.splice(i, 1)">Remove client</button>
            </header>
            <ChoicePicker :model-value="r.kind" :topic="NFS_WHO" label="Who" :name="`who-${i}`" @update:model-value="(k: string) => setKind(r, k)" />
            <HelpSection v-if="r.kind !== 'everyone'" :title="r.kind === 'network' ? 'Network' : 'Address'">
              <label class="field">
                {{ r.kind === 'network' ? 'Network' : 'Address or host name' }}
                <input
                  v-model.trim="r.client.host"
                  class="mono"
                  spellcheck="false"
                  :placeholder="r.kind === 'network' ? '192.168.1.0/24' : '192.168.1.20 or tv.lan'"
                />
                <span v-if="hostProblem(r, i)" class="small bad-text">{{ hostProblem(r, i) }}</span>
              </label>
              <template #help>
                <p v-if="r.kind === 'network'">A network as address/prefix: 192.168.1.0/24 is every address from 192.168.1.0 to 192.168.1.255. A wildcard such as *.lan also works, for names the NAS can look up.</p>
                <p v-else>One address, or a host name the NAS can look up. Give the machine a fixed address in your router, or a changed address locks it out.</p>
              </template>
            </HelpSection>
            <ChoicePicker v-model="r.client.access" :topic="NFS_ACCESS" label="Access" :name="`access-${i}`" />
            <ChoicePicker v-model="r.client.squash" :topic="NFS_SQUASH" label="Users" :name="`squash-${i}`" />
            <p v-if="r.client.squash === 'no_root_squash' && r.kind !== 'host'" class="callout callout--warn">
              Root stays root for {{ r.kind === 'everyone' ? 'every machine' : 'every machine in this network' }}: anyone with
              root on one of them owns this share.
            </p>
            <ChoicePicker v-model="r.client.writes" :topic="NFS_WRITES" label="Writes" :name="`writes-${i}`" />
            <p v-if="r.client.other.length" class="muted small">Also kept for this client: {{ r.client.other.join(', ') }}.</p>
          </section>

          <div>
            <button type="button" class="compact" @click="addClient"><Icon name="plus" />Add client</button>
          </div>

          <pre v-if="formError" class="error console">{{ formError }}</pre>
          <div class="form-row">
            <button type="submit" class="primary" :disabled="busy === 'save'">{{ busy === 'save' ? 'Saving…' : editing.isNew ? 'Share' : 'Save' }}</button>
          </div>
        </HelpForm>
      </form>
    </section>

    <section v-if="status" class="card">
      <header class="card__head">
        <div>
          <h2>NFS</h2>
          <p class="muted small">For Linux, macOS and media players. Kept in /etc/exports.</p>
        </div>
        <div class="actions">
          <button type="button" :disabled="!status.installed || !!editing?.isNew" @click="startNew"><Icon name="plus" />New share</button>
        </div>
      </header>
      <div v-if="status.exports.length" class="table-wrap">
        <table class="shares">
          <thead>
            <tr>
              <th scope="col">Folder</th>
              <th scope="col">Who</th>
              <th scope="col">Status</th>
              <th scope="col"><span class="sr-only">Actions</span></th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="e in status.exports" :key="e.file + e.line">
              <th scope="row">
                <span class="mono">{{ e.path }}</span>
                <span v-if="!e.editable" class="sub">{{ e.why }}{{ e.file === '/etc/exports' ? `: line ${e.line}` : '' }}</span>
              </th>
              <td>
                <ul class="clients">
                  <li v-for="c in e.clients" :key="c.host">
                    <span class="mono">{{ c.host }}</span>
                    <span class="muted small">
                      {{ ACCESS_WORDS[c.access] }}<template v-if="c.squash !== 'root_squash'">, {{ c.squash === 'all_squash' ? 'everyone one user' : 'root stays root' }}</template><template v-if="c.writes === 'async'">, async</template>
                    </span>
                  </li>
                </ul>
              </td>
              <td>
                <span :class="['badge', state(e).cls]" :title="state(e).title">{{ state(e).text }}</span>
              </td>
              <td class="row-actions">
                <template v-if="e.editable">
                  <button type="button" class="ghost compact" :disabled="!!busy" @click="startEdit(e)">Edit</button>
                  <button type="button" class="ghost compact" :disabled="!!busy" @click="remove(e)">Remove</button>
                </template>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
      <p v-else class="empty">Nothing is shared over NFS yet{{ status.installed ? ': New share picks a folder and who may mount it.' : '.' }}</p>
    </section>
  </template>

  <SmbShares v-else :part="tab === 'smb' ? 'shares' : 'passwords'" @unauthorized="emit('unauthorized')" />
</template>
