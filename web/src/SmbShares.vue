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
import { NFS_ACCESS, SMB_FILES, SMB_TIME_MACHINE, SMB_VISIBLE, SMB_WHO } from './choices'
import ChoicePicker from './ChoicePicker.vue'
import EditDialog from './EditDialog.vue'
import HelpForm from './HelpForm.vue'
import HelpSection from './HelpSection.vue'
import Icon from './Icon.vue'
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
  }
  formError.value = ''
  loadFolders()
}

const usersOf = (f: Form) => (f.who === 'all' ? [] : [...f.picked, ...f.extra.split(/[\s,]+/).filter(Boolean)])

// Accounts a share names that cannot log in to Samba yet.
const noPassword = (users: string[]) => users.filter((u) => !u.startsWith('@') && !withPassword.value.has(u))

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

function state(s: SmbShare): { text: string; cls: string; title: string } {
  if (s.missing) return { text: 'Folder missing', cls: 'bad', title: `${s.path} is not a folder on this machine` }
  if (!status.value?.running) return { text: 'Not served', cls: 'warn', title: 'Samba (smbd) is not running' }
  return { text: 'Shared', cls: 'ok', title: 'In smb.conf, which smbd reads' }
}

const groups = computed(() => status.value?.groups ?? [])
const tmOff = computed(() => (status.value?.fruit ? undefined : { on: 'Needs Samba\'s fruit module: apt install samba-vfs-modules' }))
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
  return parts.join(', ')
}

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
</script>

<template>
  <section v-if="part === 'shares'" class="card">
    <header class="card__head">
      <div>
        <h2>SMB</h2>
        <p class="muted small">For Windows, macOS, phones and TVs. Kept in /etc/samba/smb.conf.</p>
      </div>
      <div class="actions">
        <button type="button" :disabled="!status?.installed || !!editing?.isNew" @click="startNew"><Icon name="plus" />New share</button>
      </div>
    </header>
    <div v-if="error || (status && !(status.installed && status.running))" class="card__body">
      <p v-if="error" class="error" role="alert">{{ error }}</p>
      <div v-if="status && !status.installed" class="callout callout--warn">
        <p>Samba is not installed.</p>
        <InstallButton name="samba" @done="load">samba</InstallButton>
      </div>
      <p v-else-if="status && !status.running" class="callout callout--warn">
        Samba is installed but not running, so nothing is shared. On the NAS, as root: <code>systemctl enable --now smbd</code>
      </p>
    </div>
    <div v-if="status?.shares.length" class="table-wrap">
      <table class="shares">
        <thead>
          <tr>
            <th scope="col">Share</th>
            <th scope="col">Who</th>
            <th scope="col">Status</th>
            <th scope="col"><span class="sr-only">Actions</span></th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="s in status.shares" :key="s.line">
            <th scope="row">
              <strong>{{ s.name }}</strong> <span v-if="s.path" class="mono small">{{ s.path }}</span>
              <span v-if="s.comment" class="sub">{{ s.comment }}</span>
              <span v-if="!s.editable" class="sub">{{ s.why }}: line {{ s.line }}</span>
            </th>
            <td>
              {{ who(s) }}
              <span class="sub">{{ extras(s) }}</span>
              <span v-if="noPassword(s.users).length" class="sub warn-text">No Samba password yet: {{ noPassword(s.users).join(', ') }}</span>
            </td>
            <td>
              <span v-if="!s.special" :class="['badge', state(s).cls]" :title="state(s).title">{{ state(s).text }}</span>
            </td>
            <td class="row-actions">
              <template v-if="s.editable">
                <button type="button" class="ghost compact" :disabled="!!busy" @click="startEdit(s)">Edit</button>
                <button type="button" class="ghost compact" :disabled="!!busy" @click="remove(s)">Remove</button>
              </template>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
    <p v-else-if="status?.installed" class="empty">No SMB shares yet: New share picks a folder and who may open it.</p>
  </section>

  <EditDialog
    v-if="part === 'shares' && editing"
    :title="editing.isNew ? 'New SMB share' : `SMB share ${editing.name}`"
    subtitle="/etc/samba/smb.conf"
    @close="editing = null"
  >
    <form class="modal__body" @submit.prevent="save">
      <HelpForm>
        <template #intro>
          <p>A share lets other machines open a folder of the NAS over the network, with SMB: the way Windows shares files, and what macOS, phones and TVs speak too.</p>
          <p>
            Windows: <code>{{ connect.windows }}</code> in Explorer. macOS: Go, Connect to Server, <code>{{ connect.mac }}</code>. Linux:
            <code>{{ connect.linux }}</code>
          </p>
          <p class="muted">byonas writes one section in /etc/samba/smb.conf and has testparm check the file first; Samba reads it again right away.</p>
        </template>
        <HelpSection v-if="editing.isNew" title="Name">
          <label class="field">
            Name
            <input v-model="editing.name" required maxlength="63" pattern="[A-Za-z0-9][A-Za-z0-9 ._\-]*" placeholder="for example: Media" spellcheck="false" />
          </label>
          <template #help>
            <p>The name other machines see and type. Letters, digits, spaces, dots, dashes and underscores.</p>
            <p class="muted">Short names without spaces are easiest to type in a path, such as {{ connect.windows }}.</p>
          </template>
        </HelpSection>
        <HelpSection title="Folder">
          <label class="field">
            Folder
            <input v-model.trim="editing.path" class="mono" list="smb-folders" required pattern="/.+" placeholder="for example: /tank/media" spellcheck="false" />
          </label>
          <template #help>
            <p>The folder on the NAS to share; the suggestions are your datasets that no SMB share has yet.</p>
            <p class="muted">A folder can be shared over NFS and SMB at the same time. Both then write in the same files, which works, but a file open on both sides at once has no lock that both respect.</p>
          </template>
        </HelpSection>
        <datalist id="smb-folders">
          <option v-for="f in suggestions" :key="f" :value="f" />
        </datalist>
        <HelpSection title="Description">
          <label class="field">
            Description <span class="muted">(optional)</span>
            <input v-model="editing.comment" maxlength="200" placeholder="for example: Films and series" />
          </label>
          <template #help>
            <p>Shown next to the name when someone browses the NAS. Leave it empty if the name says enough.</p>
          </template>
        </HelpSection>

        <ChoicePicker v-model="editing.who" :topic="SMB_WHO" label="Who" name="smb-who" />
        <HelpSection v-if="editing.who === 'some'" title="Accounts">
          <fieldset class="picker">
            <legend>Accounts</legend>
            <div class="checks">
              <label v-for="u in accounts" :key="u.name" class="check">
                <input v-model="editing.picked" type="checkbox" :value="u.name" />
                {{ u.name }}
                <span v-if="!u.samba" class="muted small">no Samba password yet</span>
                <span v-else-if="u.disabled" class="muted small">switched off</span>
              </label>
            </div>
          </fieldset>
          <label class="field">
            Also <span class="muted">(groups as @group, separated by spaces)</span>
            <input v-model="editing.extra" class="mono" placeholder="for example: @family" spellcheck="false" />
          </label>
          <template #help>
            <p>Tick the accounts that may open the share. A group (@family) lets in every account in that Linux group, now and later.</p>
            <p class="muted">An account without a Samba password cannot log in yet: give it one under the Accounts tab.</p>
          </template>
        </HelpSection>
        <ChoicePicker v-model="editing.tm" :topic="SMB_TIME_MACHINE" label="Kind" name="smb-tm" :disabled="tmOff" />
        <HelpSection v-if="editing.tm === 'on'" title="Maximum size">
          <label class="field">
            Maximum size <span class="muted">(optional)</span>
            <input v-model="editing.tmMax" class="mono" pattern="[1-9][0-9]{0,5}[MGTmgt]" placeholder="for example: 1T" spellcheck="false" />
          </label>
          <template #help>
            <p>When the backups reach this size, Time Machine removes the oldest ones. A number with M, G or T: 500G, 2T.</p>
            <p class="muted">Empty: Time Machine keeps going until the pool is full, and then nothing else on the pool can grow either. A quota on the dataset is another way to cap it.</p>
          </template>
        </HelpSection>
        <ChoicePicker v-model="editing.access" :topic="NFS_ACCESS" label="Access" name="smb-access" :disabled="roOff" />
        <ChoicePicker v-model="editing.files" :topic="SMB_FILES" label="Files" name="smb-files" />
        <HelpSection v-if="editing.files === 'group'" title="Group">
          <label class="field">
            Group
            <select v-model="editing.group" required>
              <option value="" disabled>Pick a group</option>
              <option v-for="g in groups" :key="g.name" :value="g.name">
                {{ g.name }}{{ g.members.length ? ` (${g.members.join(', ')})` : '' }}
              </option>
            </select>
          </label>
          <template #help>
            <p>New files and folders go to this group, and its members may change them. Name the same group under Who (as @group) to let exactly these people in.</p>
            <p class="muted">The list holds users and the groups made for people (gid 1000 and up). Make one under Accounts.</p>
          </template>
        </HelpSection>
        <ChoicePicker v-model="editing.listed" :topic="SMB_VISIBLE" label="Listed" name="smb-listed" />

        <pre v-if="formError" class="error console">{{ formError }}</pre>
        <div class="form-row">
          <button type="submit" class="primary" :disabled="busy === 'save'">{{ busy === 'save' ? 'Saving…' : editing.isNew ? 'Share' : 'Save' }}</button>
          <button type="button" class="ghost" @click="editing = null">Cancel</button>
        </div>
      </HelpForm>
    </form>
  </EditDialog>

  <section v-if="part === 'passwords' && status?.installed" class="card">
    <header class="card__head">
      <div>
        <h2>Accounts</h2>
        <p class="muted small">
          SMB logs in with an account name and a password Samba keeps itself, apart from the Linux login. Only accounts with one can open an SMB share.
          An account for the shares only cannot log in on the NAS itself.
        </p>
      </div>
      <button v-if="!newAcc" type="button" class="primary" :disabled="!!busy" @click="startAccount"><Icon name="plus" />New account</button>
    </header>
    <form v-if="newAcc" class="card__body form-stack" @submit.prevent="saveAccount">
      <div class="form-row">
        <label class="field">
          Account name
          <input v-model="newAcc.name" required pattern="[a-z][a-z0-9_\-]{0,31}" autocomplete="off" spellcheck="false" placeholder="anna" />
        </label>
        <label class="field">
          Full name <span class="muted">(optional)</span>
          <input v-model="newAcc.full" maxlength="100" autocomplete="off" placeholder="Anna de Vries" />
        </label>
      </div>
      <div class="form-row">
        <label class="field">
          Samba password
          <input v-model="newAcc.a" type="password" autocomplete="new-password" minlength="8" required />
        </label>
        <label class="field">
          Again
          <input v-model="newAcc.b" type="password" autocomplete="new-password" minlength="8" required />
        </label>
      </div>
      <fieldset v-if="groups.length" class="field">
        <legend>Groups</legend>
        <label v-for="g in groups" :key="g.name" class="check"><input v-model="newAcc.groups" type="checkbox" :value="g.name" /> {{ g.name }}</label>
      </fieldset>
      <p class="muted small">
        Lower-case letters, digits, _ or -, starting with a letter. The account gets no home folder, cannot log in on the NAS and has no admin rights:
        it only opens the shares it is given.
      </p>
      <p v-if="accError" class="error small">{{ accError }}</p>
      <div class="form-row">
        <button type="submit" class="primary" :disabled="busy === 'account'">{{ busy === 'account' ? 'Making…' : 'Make account' }}</button>
        <button type="button" class="ghost" @click="newAcc = null">Cancel</button>
      </div>
    </form>
    <div v-if="accounts.length" class="table-wrap">
      <table class="shares">
        <thead>
          <tr>
            <th scope="col">Account</th>
            <th scope="col">Samba password</th>
            <th scope="col">Groups</th>
            <th scope="col"><span class="sr-only">Actions</span></th>
          </tr>
        </thead>
        <tbody>
          <template v-for="u in accounts" :key="u.name">
            <tr>
              <th scope="row">
                <strong>{{ u.name }}</strong>
                <span v-if="u.full_name" class="sub">{{ u.full_name }}</span>
                <span class="sub muted">{{ u.share_only ? 'shares only' : 'can log in on the NAS' }}</span>
              </th>
              <td>
                <span v-if="!u.samba" class="muted">none</span>
                <span v-else-if="u.disabled" class="badge warn" title="pdbedit shows the account as disabled">Switched off</span>
                <span v-else class="badge ok">Set</span>
              </td>
              <td>
                <span v-if="groupsOf(u).length">{{ groupsOf(u).join(', ') }}</span>
                <span v-else class="muted">none</span>
              </td>
              <td class="row-actions">
                <button type="button" class="ghost compact" :disabled="!!busy" @click="startPassword(u)">{{ u.samba ? 'Change password' : 'Set password' }}</button>
                <button v-if="u.share_only" type="button" class="ghost compact" :disabled="!!busy" @click="removeAccount(u)">Delete</button>
                <button v-else-if="u.samba" type="button" class="ghost compact" :disabled="!!busy" @click="removeUser(u)">Remove password</button>
              </td>
            </tr>
            <tr v-if="pwFor === u.name">
              <td colspan="4">
                <form class="form-row" @submit.prevent="savePassword">
                  <input :value="u.name" autocomplete="username" class="sr-only" tabindex="-1" aria-hidden="true" />
                  <label class="field">
                    New Samba password for {{ u.name }}
                    <input v-model="pw.a" type="password" autocomplete="new-password" minlength="8" required />
                  </label>
                  <label class="field">
                    Again
                    <input v-model="pw.b" type="password" autocomplete="new-password" minlength="8" required />
                  </label>
                  <button type="submit" class="primary" :disabled="busy === 'pw'">{{ busy === 'pw' ? 'Saving…' : 'Save' }}</button>
                  <button type="button" class="ghost" @click="pwFor = ''">Cancel</button>
                </form>
                <p v-if="pwError" class="error small">{{ pwError }}</p>
                <p v-if="!u.share_only" class="muted small">
                  It may be the same as the Linux password, or not: SMB clients often keep it in their own keychain, so a separate one keeps the
                  Linux login out of those.
                </p>
              </td>
            </tr>
          </template>
        </tbody>
      </table>
    </div>
    <p v-else-if="!newAcc" class="empty">There are no accounts yet. Make one for each person who opens the shares.</p>
  </section>

  <section v-if="part === 'passwords' && status?.installed" class="card">
    <header class="card__head">
      <div>
        <h2>Groups</h2>
        <p class="muted small">A share can be for a group (@family) instead of naming each account, and can give its files to a group.</p>
      </div>
      <button v-if="!grpEdit" type="button" class="ghost" :disabled="!!busy" @click="startGroup()"><Icon name="plus" />New group</button>
    </header>
    <form v-if="grpEdit" class="card__body form-stack" @submit.prevent="saveGroup">
      <label v-if="grpEdit.isNew" class="field">
        Group name
        <input v-model="grpEdit.name" required pattern="[a-z][a-z0-9_\-]{0,31}" autocomplete="off" spellcheck="false" placeholder="family" />
      </label>
      <fieldset class="field">
        <legend>Members of {{ grpEdit.isNew ? 'the new group' : grpEdit.name }}</legend>
        <label v-for="u in accounts" :key="u.name" class="check" :title="grpEdit.primary.includes(u.name) ? `It is the own group of ${u.name}` : undefined">
          <input v-model="grpEdit.members" type="checkbox" :value="u.name" :disabled="grpEdit.primary.includes(u.name)" /> {{ u.name }}
          <span v-if="u.full_name" class="muted">{{ u.full_name }}</span>
        </label>
      </fieldset>
      <p class="muted small">A member who is logged in to a share now gets the change when it connects again.</p>
      <p v-if="grpError" class="error small">{{ grpError }}</p>
      <div class="form-row">
        <button type="submit" class="primary" :disabled="busy === 'group'">{{ busy === 'group' ? 'Saving…' : grpEdit.isNew ? 'Make group' : 'Save' }}</button>
        <button type="button" class="ghost" @click="grpEdit = null">Cancel</button>
      </div>
    </form>
    <div v-if="groups.length" class="table-wrap">
      <table class="shares">
        <thead>
          <tr>
            <th scope="col">Group</th>
            <th scope="col">Members</th>
            <th scope="col"><span class="sr-only">Actions</span></th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="g in groups" :key="g.name">
            <th scope="row"><strong>{{ g.name }}</strong></th>
            <td>
              <span v-if="g.members.length">{{ g.members.join(', ') }}</span>
              <span v-else class="muted">nobody yet</span>
            </td>
            <td class="row-actions">
              <button type="button" class="ghost compact" :disabled="!!busy" @click="startGroup(g)">Members</button>
              <button v-if="g.name !== 'users' && !g.primary?.length" type="button" class="ghost compact" :disabled="!!busy" @click="removeGroup(g)">Delete</button>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
    <p v-else-if="!grpEdit" class="empty">No groups for people yet.</p>
  </section>
</template>
