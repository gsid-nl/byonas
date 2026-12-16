<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import {
  addSmbAccount,
  addSmbGroup,
  deleteSmbAccount,
  deleteSmbGroup,
  deleteSmbShare,
  deleteSmbUser,
  getDatasets,
  getSmb,
  setSmbGroupMembers,
  setSmbPassword,
  setSmbShare,
  Unauthorized,
  type SmbGroup,
  type SmbShare,
  type SmbStatus,
  type SmbUser,
} from './api'
import { NFS_ACCESS, SMB_FILES, SMB_SPOTLIGHT, SMB_TIME_MACHINE, SMB_VISIBLE, SMB_WHO } from './choices'
import ChoicePicker from './ChoicePicker.vue'
import EditDialog from './EditDialog.vue'
import HelpForm from './HelpForm.vue'
import HelpSection from './HelpSection.vue'
import { Plus } from '@lucide/vue'
import { Button } from '@/components/ui/button'
import { Card, CardAction, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { NativeSelect } from '@/components/ui/native-select'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { cn } from '@/lib/utils'
import FormField from './components/FormField.vue'
import ListCheck from './components/ListCheck.vue'
import LogView from './components/LogView.vue'
import Notice from './components/Notice.vue'
import StateBadge, { type StateKind } from './components/StateBadge.vue'
import { ago } from './format'
import InstallButton from './InstallButton.vue'
import { useLive } from './live'

// SMB shares: the sections of /etc/samba/smb.conf, and the Samba passwords
// of the accounts that use them. byonas changes only sections it fully
// understands; [global] and the rest stay as they are.

// part picks the shares or the Samba passwords: the Shares page shows them
// in tabs of their own.
defineProps<{ part: 'shares' | 'passwords' }>()
const emit = defineEmits<{ unauthorized: [] }>()

const status = ref<SmbStatus | null>(null)
const error = ref('')
const busy = ref('')
const folders = ref<string[]>([])

interface Form {
  isNew: boolean
  name: string
  path: string
  comment: string
  who: string // all, some
  picked: string[] // accounts from the list
  extra: string // other accounts and @groups, space separated
  access: string // rw, ro
  listed: string // shown, hidden
  files: string // owner, group
  group: string
  tm: string // off, on
  tmMax: string
  search: string // off, on
}
const editing = ref<Form | null>(null)
const formError = ref('')

// The password form of one account.
const pwFor = ref('')
const pw = ref({ a: '', b: '' })
const pwError = ref('')

function fail(e: unknown) {
  if (e instanceof Unauthorized) emit('unauthorized')
  else error.value = (e as Error).message
}

async function load() {
  try {
    status.value = await getSmb()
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

const accounts = computed(() => status.value?.users ?? [])
const accountNames = computed(() => new Set(accounts.value.map((u) => u.name)))
const withPassword = computed(() => new Set(accounts.value.filter((u) => u.samba && !u.disabled).map((u) => u.name)))

function startNew() {
  editing.value = {
    isNew: true,
    name: '',
    path: '',
    comment: '',
    who: 'all',
    picked: [],
    extra: '',
    access: 'rw',
    listed: 'shown',
    files: 'owner',
    group: '',
    tm: 'off',
    tmMax: '',
    search: 'off',
  }
  formError.value = ''
  loadFolders()
}

function startEdit(s: SmbShare) {
  editing.value = {
    isNew: false,
    name: s.name,
    path: s.path,
    comment: s.comment,
    who: s.users.length ? 'some' : 'all',
    picked: s.users.filter((u) => accountNames.value.has(u)),
    extra: s.users.filter((u) => !accountNames.value.has(u)).join(' '),
    access: s.read_only ? 'ro' : 'rw',
    listed: s.browseable ? 'shown' : 'hidden',
    files: s.group ? 'group' : 'owner',
    group: s.group,
    tm: s.time_machine ? 'on' : 'off',
    tmMax: s.time_machine_max,
    search: s.spotlight ? 'on' : 'off',
  }
  formError.value = ''
  loadFolders()
}

const usersOf = (f: Form) => (f.who === 'all' ? [] : [...f.picked, ...f.extra.split(/[\s,]+/).filter(Boolean)])

// Accounts a share names that cannot log in to Samba yet. A group (@, + or &)
// and one of Samba's variables (%S in [homes]: the folder's own account) are
// no account.
const noPassword = (users: string[]) => users.filter((u) => !/^[@+&]|%/.test(u) && !withPassword.value.has(u))

const shared = computed(() => new Set(status.value?.shares.map((s) => s.path)))
const suggestions = computed(() => folders.value.filter((f) => !shared.value.has(f)))

const host = window.location.hostname
const connect = computed(() => {
  const n = editing.value?.name || 'Name'
  return { windows: `\\\\${host}\\${n}`, mac: `smb://${host}/${n.replace(/ /g, '%20')}`, linux: `sudo mount -t cifs '//${host}/${n}' /mnt/share -o username=you` }
})

async function save() {
  const f = editing.value!
  formError.value = ''
  const users = usersOf(f)
  if (f.who === 'some' && !users.length) {
    formError.value = 'Pick at least one account, or let every Samba account in.'
    return
  }
  if (f.files === 'group' && !f.group) {
    formError.value = 'Pick the group the files go to.'
    return
  }
  busy.value = 'save'
  try {
    await setSmbShare(f.name.trim(), {
      new: f.isNew,
      path: f.path,
      comment: f.comment,
      users,
      read_only: f.tm === 'on' ? false : f.access === 'ro',
      browseable: f.listed === 'shown',
      group: f.files === 'group' ? f.group : '',
      time_machine: f.tm === 'on',
      time_machine_max: f.tm === 'on' ? f.tmMax.trim().toUpperCase() : '',
      spotlight: f.tm !== 'on' && f.search === 'on',
    })
    editing.value = null
    await load()
  } catch (e) {
    if (e instanceof Unauthorized) emit('unauthorized')
    else formError.value = (e as Error).message
  } finally {
    busy.value = ''
  }
}

async function remove(s: SmbShare) {
  if (!window.confirm(`Stop sharing ${s.name}? Computers that have it open lose it; the files stay.`)) return
  busy.value = 'share:' + s.name
  error.value = ''
  try {
    await deleteSmbShare(s.name)
    if (editing.value?.name === s.name) editing.value = null
    await load()
  } catch (e) {
    fail(e)
  } finally {
    busy.value = ''
  }
}

function startPassword(u: SmbUser) {
  pwFor.value = u.name
  pw.value = { a: '', b: '' }
  pwError.value = ''
}

async function savePassword() {
  pwError.value = ''
  if (pw.value.a.length < 8) {
    pwError.value = 'At least 8 characters.'
    return
  }
  if (pw.value.a !== pw.value.b) {
    pwError.value = 'The two passwords differ.'
    return
  }
  busy.value = 'pw'
  try {
    await setSmbPassword(pwFor.value, pw.value.a)
    pwFor.value = ''
    pw.value = { a: '', b: '' }
    await load()
  } catch (e) {
    if (e instanceof Unauthorized) emit('unauthorized')
    else pwError.value = (e as Error).message
  } finally {
    busy.value = ''
  }
}

async function removeUser(u: SmbUser) {
  if (!window.confirm(`Take the Samba password of ${u.name} away? It can no longer open SMB shares; the Linux account stays.`)) return
  busy.value = 'user:' + u.name
  error.value = ''
  try {
    await deleteSmbUser(u.name)
    await load()
  } catch (e) {
    fail(e)
  } finally {
    busy.value = ''
  }
}

function state(s: SmbShare): { text: string; cls: StateKind; title: string } {
  if (s.missing) return { text: 'Folder missing', cls: 'bad', title: `${s.path} is not a folder on this machine` }
  if (!status.value?.running) return { text: 'Not served', cls: 'warn', title: 'Samba (smbd) is not running' }
  return { text: 'Shared', cls: 'ok', title: 'In smb.conf, which smbd reads' }
}

const groups = computed(() => status.value?.groups ?? [])
const tmOff = computed(() => (status.value?.fruit ? undefined : { on: 'Needs Samba\'s fruit module: apt install samba-vfs-modules' }))
const searchOff = computed(() => (status.value?.can_search ? undefined : { on: 'This Samba has no search for Macs' }))
// Time Machine writes: picking it makes the share read and write.
watch(
  () => editing.value?.tm,
  (tm) => {
    if (tm === 'on' && editing.value) editing.value.access = 'rw'
  },
)
const roOff = computed(() => (editing.value?.tm === 'on' ? { ro: 'Time Machine needs to write' } : undefined))

function extras(s: SmbShare): string {
  const parts = [s.read_only ? 'read only' : 'read and write']
  if (!s.browseable) parts.push('not listed')
  if (s.group) parts.push(`files to group ${s.group}`)
  if (s.time_machine) parts.push(`Time Machine${s.time_machine_max ? `, up to ${s.time_machine_max}` : ''}`)
  if (s.spotlight) parts.push('Spotlight search')
  return parts.join(', ')
}

const searching = computed(() => {
  const s = status.value?.search
  if (!s?.on) return ''
  const files = `${s.files.toLocaleString('en')} ${s.files === 1 ? 'file or folder' : 'files and folders'}`
  if (s.indexing) return `Spotlight search: going through the shares, ${files} so far. What is in the list can be found already.`
  const quiet = s.quiet?.length ? ` No news of changes comes from ${s.quiet.join(', ')}, so byonas looks there every 6 hours.` : ''
  return `Spotlight search: ${files}${s.updated ? `, last change ${ago(Date.parse(s.updated) / 1000)}` : ''}.${quiet}`
})

function who(s: SmbShare): string {
  if (s.name.toLowerCase() === 'homes') return 'each account, its own folder'
  return s.users.length ? s.users.join(', ') : 'every Samba account'
}

// A new account for the shares only.
const newAcc = ref<{ name: string; full: string; a: string; b: string; groups: string[] } | null>(null)
const accError = ref('')

function startAccount() {
  newAcc.value = { name: '', full: '', a: '', b: '', groups: [] }
  accError.value = ''
}

async function saveAccount() {
  const n = newAcc.value
  if (!n) return
  accError.value = ''
  if (n.a.length < 8) {
    accError.value = 'The password needs at least 8 characters.'
    return
  }
  if (n.a !== n.b) {
    accError.value = 'The two passwords differ.'
    return
  }
  busy.value = 'account'
  try {
    await addSmbAccount({ name: n.name.trim(), full_name: n.full.trim(), password: n.a, groups: n.groups })
    newAcc.value = null
    await load()
  } catch (e) {
    if (e instanceof Unauthorized) emit('unauthorized')
    else accError.value = (e as Error).message
  } finally {
    busy.value = ''
  }
}

async function removeAccount(u: SmbUser) {
  if (!window.confirm(`Delete the account ${u.name}? It can no longer open any share. Files it owns stay, with its number as their owner.`)) return
  busy.value = 'user:' + u.name
  error.value = ''
  try {
    await deleteSmbAccount(u.name)
    await load()
  } catch (e) {
    fail(e)
  } finally {
    busy.value = ''
  }
}

// The group being made or changed.
const grpEdit = ref<{ isNew: boolean; name: string; members: string[]; primary: string[] } | null>(null)
const grpError = ref('')

function startGroup(g?: SmbGroup) {
  grpEdit.value = g
    ? { isNew: false, name: g.name, members: [...g.members], primary: g.primary ?? [] }
    : { isNew: true, name: '', members: [], primary: [] }
  grpError.value = ''
}

async function saveGroup() {
  const g = grpEdit.value
  if (!g) return
  grpError.value = ''
  busy.value = 'group'
  const members = g.members.filter((m) => !g.primary.includes(m))
  try {
    if (g.isNew) await addSmbGroup(g.name.trim(), members)
    else await setSmbGroupMembers(g.name, members)
    grpEdit.value = null
    await load()
  } catch (e) {
    if (e instanceof Unauthorized) emit('unauthorized')
    else grpError.value = (e as Error).message
  } finally {
    busy.value = ''
  }
}

async function removeGroup(g: SmbGroup) {
  if (!window.confirm(`Delete the group ${g.name}? Its members keep their accounts.`)) return
  busy.value = 'group:' + g.name
  error.value = ''
  try {
    await deleteSmbGroup(g.name)
    if (grpEdit.value?.name === g.name) grpEdit.value = null
    await load()
  } catch (e) {
    fail(e)
  } finally {
    busy.value = ''
  }
}

const groupsOf = (u: SmbUser) => groups.value.filter((g) => g.members.includes(u.name)).map((g) => g.name)

useLive(load, 15_000)
defineExpose({ load })

const sub = 'block text-xs font-normal text-muted-foreground'
const code = 'font-mono text-xs break-all'
const check = 'flex items-center gap-2 text-sm'
// On a phone every row is a block of its own: name and state on top.
const row = 'max-md:grid max-md:grid-cols-[minmax(0,1fr)_auto] max-md:gap-x-3 max-md:gap-y-1.5 max-md:p-4 max-md:[&>td]:p-0!'
const actions = 'flex flex-wrap justify-end gap-1 md:flex-nowrap max-md:justify-start'
</script>

<template>
  <Card v-if="part === 'shares'" class="gap-0 pb-0">
    <CardHeader class="border-b">
      <CardTitle class="font-semibold">SMB</CardTitle>
      <CardDescription>
        For Windows, macOS, phones and TVs. Kept in /etc/samba/smb.conf.
        <span v-if="searching" class="block">{{ searching }}</span>
      </CardDescription>
      <CardAction>
        <Button variant="outline" :disabled="!status?.installed || !!editing?.isNew" @click="startNew"><Plus />New share</Button>
      </CardAction>
    </CardHeader>
    <CardContent v-if="error || status?.search.error || (status && !(status.installed && status.running))" class="grid gap-3 border-b py-4">
      <Notice v-if="error" kind="bad">{{ error }}</Notice>
      <Notice v-if="status?.search.error" kind="warn">Spotlight search does not work: {{ status.search.error }}</Notice>
      <Notice v-if="status && !status.installed" kind="warn">
        <p>Samba is not installed.</p>
        <InstallButton name="samba" @done="load">samba</InstallButton>
      </Notice>
      <Notice v-else-if="status && !status.running" kind="warn">
        Samba is installed but not running, so nothing is shared. On the NAS, as root: <code :class="code">systemctl enable --now smbd</code>
      </Notice>
    </CardContent>
    <Table v-if="status?.shares.length" class="max-md:block">
      <TableHeader class="max-md:hidden">
        <TableRow>
          <TableHead>Share</TableHead>
          <TableHead class="w-1/3">Who</TableHead>
          <TableHead class="w-32">Status</TableHead>
          <TableHead class="w-40"><span class="sr-only">Actions</span></TableHead>
        </TableRow>
      </TableHeader>
      <TableBody class="max-md:block">
        <TableRow v-for="s in status.shares" :key="s.line" :class="row">
          <TableCell>
            <strong>{{ s.name }}</strong> <span v-if="s.path" class="font-mono text-xs break-all">{{ s.path }}</span>
            <span v-if="s.comment" :class="sub">{{ s.comment }}</span>
            <span v-if="!s.editable" :class="sub">{{ s.why }}: line {{ s.line }}</span>
          </TableCell>
          <TableCell class="max-md:col-span-2">
            {{ who(s) }}
            <span :class="sub">{{ extras(s) }}</span>
            <span v-if="noPassword(s.users).length" :class="cn(sub, 'text-warn')">No Samba password yet: {{ noPassword(s.users).join(', ') }}</span>
          </TableCell>
          <TableCell class="max-md:col-start-2 max-md:row-start-1 max-md:justify-self-end">
            <StateBadge v-if="!s.special" :kind="state(s).cls" :title="state(s).title">{{ state(s).text }}</StateBadge>
          </TableCell>
          <TableCell class="max-md:col-span-2">
            <div v-if="s.editable" :class="actions">
              <Button variant="ghost" size="sm" :disabled="!!busy" @click="startEdit(s)">Edit</Button>
              <Button variant="ghost" size="sm" :disabled="!!busy" @click="remove(s)">Remove</Button>
            </div>
          </TableCell>
        </TableRow>
      </TableBody>
    </Table>
    <p v-else-if="status?.installed" class="p-8 text-center text-muted-foreground">No SMB shares yet: New share picks a folder and who may open it.</p>
  </Card>

  <EditDialog
    v-if="part === 'shares' && editing"
    :title="editing.isNew ? 'New SMB share' : `SMB share ${editing.name}`"
    subtitle="/etc/samba/smb.conf"
    @close="editing = null"
  >
    <form class="p-5" @submit.prevent="save">
      <HelpForm>
        <template #intro>
          <p>A share lets other machines open a folder of the NAS over the network, with SMB: the way Windows shares files, and what macOS, phones and TVs speak too.</p>
          <p>
            Windows: <code :class="code">{{ connect.windows }}</code> in Explorer. macOS: Go, Connect to Server, <code :class="code">{{ connect.mac }}</code>. Linux:
            <code :class="code">{{ connect.linux }}</code>
          </p>
          <p class="text-muted-foreground">byonas writes one section in /etc/samba/smb.conf and has testparm check the file first; Samba reads it again right away.</p>
        </template>
        <HelpSection v-if="editing.isNew" title="Name">
          <FormField label="Name">
            <Input v-model="editing.name" required maxlength="63" pattern="[A-Za-z0-9][A-Za-z0-9 ._\-]*" placeholder="for example: Media" spellcheck="false" />
          </FormField>
          <template #help>
            <p>The name other machines see and type. Letters, digits, spaces, dots, dashes and underscores.</p>
            <p class="text-muted-foreground">Short names without spaces are easiest to type in a path, such as {{ connect.windows }}.</p>
          </template>
        </HelpSection>
        <HelpSection title="Folder">
          <FormField label="Folder">
            <Input v-model.trim="editing.path" class="font-mono" list="smb-folders" required pattern="/.+" placeholder="for example: /tank/media" spellcheck="false" />
          </FormField>
          <template #help>
            <p>The folder on the NAS to share; the suggestions are your datasets that no SMB share has yet.</p>
            <p class="text-muted-foreground">
              A folder can be shared over NFS and SMB at the same time. Both then write in the same files, which works, but a file open on both sides at once has
              no lock that both respect.
            </p>
          </template>
        </HelpSection>
        <datalist id="smb-folders">
          <option v-for="f in suggestions" :key="f" :value="f" />
        </datalist>
        <HelpSection title="Description">
          <FormField label="Description (optional)">
            <Input v-model="editing.comment" maxlength="200" placeholder="for example: Films and series" />
          </FormField>
          <template #help>
            <p>Shown next to the name when someone browses the NAS. Leave it empty if the name says enough.</p>
          </template>
        </HelpSection>

        <ChoicePicker v-model="editing.who" :topic="SMB_WHO" label="Who" name="smb-who" />
        <HelpSection v-if="editing.who === 'some'" title="Accounts">
          <fieldset class="grid gap-2">
            <legend class="mb-2 text-sm font-medium">Accounts</legend>
            <label v-for="u in accounts" :key="u.name" :class="check">
              <ListCheck v-model="editing.picked" :value="u.name" />
              {{ u.name }}
              <span v-if="!u.samba" class="text-xs text-muted-foreground">no Samba password yet</span>
              <span v-else-if="u.disabled" class="text-xs text-muted-foreground">switched off</span>
            </label>
          </fieldset>
          <FormField label="Also (groups as @group, separated by spaces)">
            <Input v-model="editing.extra" class="font-mono" placeholder="for example: @family" spellcheck="false" />
          </FormField>
          <template #help>
            <p>Tick the accounts that may open the share. A group (@family) lets in every account in that Linux group, now and later.</p>
            <p class="text-muted-foreground">An account without a Samba password cannot log in yet: give it one under the Accounts tab.</p>
          </template>
        </HelpSection>
        <ChoicePicker v-model="editing.tm" :topic="SMB_TIME_MACHINE" label="Kind" name="smb-tm" :disabled="tmOff" />
        <HelpSection v-if="editing.tm === 'on'" title="Maximum size">
          <FormField label="Maximum size (optional)">
            <Input v-model="editing.tmMax" class="w-40 font-mono" pattern="[1-9][0-9]{0,5}[MGTmgt]" placeholder="for example: 1T" spellcheck="false" />
          </FormField>
          <template #help>
            <p>When the backups reach this size, Time Machine removes the oldest ones. A number with M, G or T: 500G, 2T.</p>
            <p class="text-muted-foreground">
              Empty: Time Machine keeps going until the pool is full, and then nothing else on the pool can grow either. A quota on the dataset is another way to
              cap it.
            </p>
          </template>
        </HelpSection>
        <ChoicePicker v-if="editing.tm !== 'on'" v-model="editing.search" :topic="SMB_SPOTLIGHT" label="Search from a Mac" name="smb-search" :disabled="searchOff" />
        <ChoicePicker v-model="editing.access" :topic="NFS_ACCESS" label="Access" name="smb-access" :disabled="roOff" />
        <ChoicePicker v-model="editing.files" :topic="SMB_FILES" label="Files" name="smb-files" />
        <HelpSection v-if="editing.files === 'group'" title="Group">
          <FormField label="Group">
            <NativeSelect v-model="editing.group" required class="w-full">
              <option value="" disabled>Pick a group</option>
              <option v-for="g in groups" :key="g.name" :value="g.name">
                {{ g.name }}{{ g.members.length ? ` (${g.members.join(', ')})` : '' }}
              </option>
            </NativeSelect>
          </FormField>
          <template #help>
            <p>New files and folders go to this group, and its members may change them. Name the same group under Who (as @group) to let exactly these people in.</p>
            <p class="text-muted-foreground">The list holds users and the groups made for people (gid 1000 and up). Make one under Accounts.</p>
          </template>
        </HelpSection>
        <ChoicePicker v-model="editing.listed" :topic="SMB_VISIBLE" label="Listed" name="smb-listed" />

        <LogView v-if="formError" class="text-bad">{{ formError }}</LogView>
        <div class="flex flex-wrap gap-2">
          <Button type="submit" :disabled="busy === 'save'">{{ busy === 'save' ? 'Saving…' : editing.isNew ? 'Share' : 'Save' }}</Button>
          <Button type="button" variant="ghost" @click="editing = null">Cancel</Button>
        </div>
      </HelpForm>
    </form>
  </EditDialog>

  <Card v-if="part === 'passwords' && status?.installed" class="gap-0 pb-0">
    <CardHeader class="border-b">
      <CardTitle class="font-semibold">Accounts</CardTitle>
      <CardDescription>
        SMB logs in with an account name and a password Samba keeps itself, apart from the Linux login. Only accounts with one can open an SMB share. An
        account for the shares only cannot log in on the NAS itself.
      </CardDescription>
      <CardAction v-if="!newAcc">
        <Button :disabled="!!busy" @click="startAccount"><Plus />New account</Button>
      </CardAction>
    </CardHeader>
    <form v-if="newAcc" class="grid gap-4 border-b bg-muted/30 p-4" @submit.prevent="saveAccount">
      <div class="grid gap-3 sm:grid-cols-2">
        <FormField label="Account name">
          <Input v-model="newAcc.name" required pattern="[a-z][a-z0-9_\-]{0,31}" autocomplete="off" spellcheck="false" placeholder="anna" />
        </FormField>
        <FormField label="Full name (optional)">
          <Input v-model="newAcc.full" maxlength="100" autocomplete="off" placeholder="Anna de Vries" />
        </FormField>
        <FormField label="Samba password">
          <Input v-model="newAcc.a" type="password" autocomplete="new-password" minlength="8" required />
        </FormField>
        <FormField label="Again">
          <Input v-model="newAcc.b" type="password" autocomplete="new-password" minlength="8" required />
        </FormField>
      </div>
      <fieldset v-if="groups.length" class="grid gap-2">
        <legend class="mb-2 text-sm font-medium">Groups</legend>
        <label v-for="g in groups" :key="g.name" :class="check"><ListCheck v-model="newAcc.groups" :value="g.name" /> {{ g.name }}</label>
      </fieldset>
      <p class="text-sm text-muted-foreground">
        Lower-case letters, digits, _ or -, starting with a letter. The account gets no home folder, cannot log in on the NAS and has no admin rights: it only
        opens the shares it is given.
      </p>
      <p v-if="accError" class="text-sm text-bad">{{ accError }}</p>
      <div class="flex flex-wrap gap-2">
        <Button type="submit" :disabled="busy === 'account'">{{ busy === 'account' ? 'Making…' : 'Make account' }}</Button>
        <Button type="button" variant="ghost" @click="newAcc = null">Cancel</Button>
      </div>
    </form>
    <Table v-if="accounts.length" class="max-md:block">
      <TableHeader class="max-md:hidden">
        <TableRow>
          <TableHead>Account</TableHead>
          <TableHead class="w-44">Samba password</TableHead>
          <TableHead class="w-64">Groups</TableHead>
          <TableHead class="w-72"><span class="sr-only">Actions</span></TableHead>
        </TableRow>
      </TableHeader>
      <TableBody class="max-md:block">
        <template v-for="u in accounts" :key="u.name">
          <TableRow :class="row">
            <TableCell>
              <strong>{{ u.name }}</strong>
              <span v-if="u.full_name" :class="sub">{{ u.full_name }}</span>
              <span :class="sub">{{ u.share_only ? 'shares only' : 'can log in on the NAS' }}</span>
            </TableCell>
            <TableCell class="max-md:col-start-2 max-md:row-start-1 max-md:justify-self-end">
              <span v-if="!u.samba" class="text-sm text-muted-foreground">no password</span>
              <StateBadge v-else-if="u.disabled" kind="warn" title="pdbedit shows the account as disabled">Switched off</StateBadge>
              <StateBadge v-else kind="ok">Set</StateBadge>
            </TableCell>
            <TableCell class="max-md:col-span-2 max-md:text-sm">
              <span class="text-muted-foreground md:hidden">Groups: </span>
              <span v-if="groupsOf(u).length">{{ groupsOf(u).join(', ') }}</span>
              <span v-else class="text-muted-foreground">none</span>
            </TableCell>
            <TableCell class="max-md:col-span-2">
              <div :class="actions">
                <Button variant="ghost" size="sm" :disabled="!!busy" @click="startPassword(u)">{{ u.samba ? 'Change password' : 'Set password' }}</Button>
                <Button v-if="u.share_only" variant="ghost" size="sm" :disabled="!!busy" @click="removeAccount(u)">Delete</Button>
                <Button v-else-if="u.samba" variant="ghost" size="sm" :disabled="!!busy" @click="removeUser(u)">Remove password</Button>
              </div>
            </TableCell>
          </TableRow>
          <TableRow v-if="pwFor === u.name" class="hover:bg-transparent max-md:block">
            <TableCell colspan="4" class="bg-muted/30 p-4! max-md:block">
              <form class="flex flex-wrap items-end gap-3" @submit.prevent="savePassword">
                <input :value="u.name" autocomplete="username" class="sr-only" tabindex="-1" aria-hidden="true" />
                <FormField :label="`New Samba password for ${u.name}`" class="min-w-48 flex-1">
                  <Input v-model="pw.a" type="password" autocomplete="new-password" minlength="8" required />
                </FormField>
                <FormField label="Again" class="min-w-48 flex-1">
                  <Input v-model="pw.b" type="password" autocomplete="new-password" minlength="8" required />
                </FormField>
                <Button type="submit" :disabled="busy === 'pw'">{{ busy === 'pw' ? 'Saving…' : 'Save' }}</Button>
                <Button type="button" variant="ghost" @click="pwFor = ''">Cancel</Button>
              </form>
              <p v-if="pwError" class="mt-2 text-sm text-bad">{{ pwError }}</p>
              <p v-if="!u.share_only" class="mt-2 text-sm text-muted-foreground">
                It may be the same as the Linux password, or not: SMB clients often keep it in their own keychain, so a separate one keeps the Linux login out of
                those.
              </p>
            </TableCell>
          </TableRow>
        </template>
      </TableBody>
    </Table>
    <p v-else-if="!newAcc" class="p-8 text-center text-muted-foreground">There are no accounts yet. Make one for each person who opens the shares.</p>
  </Card>

  <Card v-if="part === 'passwords' && status?.installed" class="gap-0 pb-0">
    <CardHeader class="border-b">
      <CardTitle class="font-semibold">Groups</CardTitle>
      <CardDescription>A share can be for a group (@family) instead of naming each account, and can give its files to a group.</CardDescription>
      <CardAction v-if="!grpEdit">
        <Button variant="outline" :disabled="!!busy" @click="startGroup()"><Plus />New group</Button>
      </CardAction>
    </CardHeader>
    <form v-if="grpEdit" class="grid gap-4 border-b bg-muted/30 p-4" @submit.prevent="saveGroup">
      <FormField v-if="grpEdit.isNew" label="Group name">
        <Input v-model="grpEdit.name" required pattern="[a-z][a-z0-9_\-]{0,31}" autocomplete="off" spellcheck="false" placeholder="family" class="sm:w-64" />
      </FormField>
      <fieldset class="grid gap-2">
        <legend class="mb-2 text-sm font-medium">Members of {{ grpEdit.isNew ? 'the new group' : grpEdit.name }}</legend>
        <label
          v-for="u in accounts"
          :key="u.name"
          :class="check"
          :title="grpEdit.primary.includes(u.name) ? `It is the own group of ${u.name}` : undefined"
        >
          <ListCheck v-model="grpEdit.members" :value="u.name" :disabled="grpEdit.primary.includes(u.name)" /> {{ u.name }}
          <span v-if="u.full_name" class="text-muted-foreground">{{ u.full_name }}</span>
        </label>
      </fieldset>
      <p class="text-sm text-muted-foreground">A member who is logged in to a share now gets the change when it connects again.</p>
      <p v-if="grpError" class="text-sm text-bad">{{ grpError }}</p>
      <div class="flex flex-wrap gap-2">
        <Button type="submit" :disabled="busy === 'group'">{{ busy === 'group' ? 'Saving…' : grpEdit.isNew ? 'Make group' : 'Save' }}</Button>
        <Button type="button" variant="ghost" @click="grpEdit = null">Cancel</Button>
      </div>
    </form>
    <Table v-if="groups.length">
      <TableHeader>
        <TableRow>
          <TableHead class="w-48">Group</TableHead>
          <TableHead>Members</TableHead>
          <TableHead class="w-48"><span class="sr-only">Actions</span></TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        <TableRow v-for="g in groups" :key="g.name">
          <TableCell class="font-semibold">{{ g.name }}</TableCell>
          <TableCell>
            <span v-if="g.members.length">{{ g.members.join(', ') }}</span>
            <span v-else class="text-muted-foreground">nobody yet</span>
          </TableCell>
          <TableCell>
            <div :class="actions">
              <Button variant="ghost" size="sm" :disabled="!!busy" @click="startGroup(g)">Members</Button>
              <Button v-if="g.name !== 'users' && !g.primary?.length" variant="ghost" size="sm" :disabled="!!busy" @click="removeGroup(g)">Delete</Button>
            </div>
          </TableCell>
        </TableRow>
      </TableBody>
    </Table>
    <p v-else-if="!grpEdit" class="p-8 text-center text-muted-foreground">No groups for people yet.</p>
  </Card>
</template>
