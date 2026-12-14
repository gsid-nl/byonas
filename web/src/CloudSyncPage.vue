<script setup lang="ts">
import { computed, ref } from 'vue'
import {
  addCloudAccount,
  getCloudSync,
  getDatasets,
  removeCloudAccount,
  removeSyncTask,
  runSyncTask,
  saveSyncTask,
  setCloudToken,
  Unauthorized,
  type CloudAccount,
  type CloudSyncStatus,
  type SyncDirection,
  type SyncProgress,
  type SyncTask,
  type SyncTaskStatus,
} from './api'
import EditDialog from './EditDialog.vue'
import HelpForm from './HelpForm.vue'
import HelpSection from './HelpSection.vue'
import Icon from './Icon.vue'
import InstallButton from './InstallButton.vue'
import { ago, bytes, duration, moment } from './format'
import { useLive } from './live'

// Cloud sync: folders on the NAS kept in step with Google Drive, Dropbox
// and OneDrive. rclone does the work; each task is a systemd timer, so it
// keeps running without byonas. Units someone wrote by hand that run rclone
// show up too, as set up by hand.

const emit = defineEmits<{ unauthorized: [] }>()

const status = ref<CloudSyncStatus | null>(null)
const error = ref('')
const busy = ref('')
const folders = ref<string[]>([])

const adding = ref<{ provider: string; name: string; own: boolean; client_id: string; client_secret: string; token: string; error: string } | null>(null)
const relogin = ref<{ account: CloudAccount; token: string; error: string } | null>(null)
const removingAccount = ref<{ account: CloudAccount; error: string } | null>(null)
const editing = ref<{ task: SyncTask; isNew: boolean; error: string } | null>(null)
const removingTask = ref<{ task: SyncTaskStatus; error: string } | null>(null)

function fail(e: unknown) {
  if (e instanceof Unauthorized) emit('unauthorized')
  else error.value = (e as Error).message
}

async function load() {
  try {
    status.value = await getCloudSync()
    error.value = ''
  } catch (e) {
    fail(e)
  }
}

async function loadFolders() {
  if (folders.value.length) return
  try {
    folders.value = (await getDatasets())
      .filter((d) => d.type === 'filesystem' && d.mounted && d.mountpoint?.startsWith('/'))
      .map((d) => d.mountpoint!)
  } catch {
    // no ZFS: the folder is typed in
  }
}

// run does one change from a dialog: busy while it runs, its error in the
// dialog, the page read again after.
async function run(what: string, d: { error: string }, fn: () => Promise<unknown>, close: () => void) {
  d.error = ''
  busy.value = what
  try {
    await fn()
    close()
    await load()
  } catch (e) {
    if (e instanceof Unauthorized) emit('unauthorized')
    else d.error = (e as Error).message
  } finally {
    busy.value = ''
  }
}

const PROVIDER_NAMES: Record<string, string> = { drive: 'google-drive', dropbox: 'dropbox', onedrive: 'onedrive' }

function startAdd() {
  adding.value = { provider: 'drive', name: freeName('google-drive'), own: false, client_id: '', client_secret: '', token: '', error: '' }
}

function freeName(base: string): string {
  const taken = new Set(status.value?.accounts.map((a) => a.name))
  if (!taken.has(base)) return base
  for (let i = 2; ; i++) if (!taken.has(`${base}-${i}`)) return `${base}-${i}`
}

function pickProvider(p: string) {
  const a = adding.value!
  a.provider = p
  a.name = freeName(PROVIDER_NAMES[p] ?? p)
}

// authorize is the command that logs in on a computer with a browser.
function authorize(provider: string, clientID = '', secret = ''): string {
  const app = clientID ? ` "${clientID}" "${secret}"` : ''
  return `rclone authorize "${provider}"${app}`
}

const addCommand = computed(() => {
  const a = adding.value
  if (!a) return ''
  return a.own ? authorize(a.provider, a.client_id || 'CLIENT_ID', a.client_secret || 'CLIENT_SECRET') : authorize(a.provider)
})

function addAccount() {
  const a = adding.value!
  return run(
    'add',
    a,
    () => addCloudAccount({ name: a.name, provider: a.provider, token: a.token, client_id: a.own ? a.client_id : '', client_secret: a.own ? a.client_secret : '' }),
    () => (adding.value = null),
  )
}

function saveToken() {
  const r = relogin.value!
  return run('relogin', r, () => setCloudToken(r.account.name, r.token), () => (relogin.value = null))
}

function removeAccount() {
  const r = removingAccount.value!
  return run('remove-account', r, () => removeCloudAccount(r.account.name), () => (removingAccount.value = null))
}

function startTask(t?: SyncTaskStatus) {
  loadFolders()
  const st = status.value!
  editing.value = t
    ? {
        task: { name: t.name, local: t.local, account: t.account, path: t.path, direction: t.direction, every_minutes: t.every_minutes, limit_kib: t.limit_kib },
        isNew: false,
        error: '',
      }
    : {
        task: { name: '', local: '', account: st.accounts[0]?.name ?? '', path: '', direction: 'down', every_minutes: 60, limit_kib: 0 },
        isNew: true,
        error: '',
      }
}

function saveTask() {
  const e = editing.value!
  return run('task', e, () => saveSyncTask(e.task, e.isNew), () => (editing.value = null))
}

function removeTask() {
  const r = removingTask.value!
  return run('remove-task', r, () => removeSyncTask(r.task.name), () => (removingTask.value = null))
}

async function syncNow(t: SyncTaskStatus) {
  busy.value = 'run:' + t.unit
  try {
    await runSyncTask(t.unit)
    await new Promise((r) => setTimeout(r, 800))
    await load()
  } catch (e) {
    fail(e)
  } finally {
    busy.value = ''
  }
}

const DIRECTIONS: Record<SyncDirection, { short: string; long: string }> = {
  down: { short: 'from the cloud', long: 'The cloud is the original: the NAS keeps an exact copy.' },
  up: { short: 'to the cloud', long: 'The NAS is the original: the cloud keeps an exact copy.' },
  both: { short: 'both ways', long: 'What is new or changed on either side is copied to the other. Nothing is deleted.' },
}

function everyLabel(min: number): string {
  if (min === 1440) return 'Once a day'
  if (min % 60 === 0) return min === 60 ? 'Every hour' : `Every ${min / 60} hours`
  return `Every ${min} minutes`
}

const accountOf = (name: string) => status.value?.accounts.find((a) => a.name === name)
const taskName = (t: SyncTaskStatus) => (t.manual ? t.unit.replace(/\.service$/, '') : t.name)

function badge(t: SyncTaskStatus): { text: string; cls: string } {
  if (t.running) return { text: 'Syncing', cls: 'info' }
  if (t.result === 'failed') return { text: 'Failed', cls: 'bad' }
  if (t.result === 'success') return t.error ? { text: 'Done, with errors', cls: 'warn' } : { text: 'In step', cls: 'ok' }
  return { text: 'Not run yet', cls: '' }
}

// percent of a run: by bytes when rclone knows how much, else by files.
function percent(p: SyncProgress): number {
  if (p.total_bytes > 0) return Math.min(100, (p.bytes / p.total_bytes) * 100)
  if (p.total_transfers > 0) return Math.min(100, (p.transfers / p.total_transfers) * 100)
  return 0
}

function stepText(t: SyncTaskStatus, p: SyncProgress): string {
  if (p.steps < 2) return ''
  const what = !t.manual && t.direction === 'both' ? (p.step === 0 ? ': from the cloud' : ': to the cloud') : ''
  return `Step ${p.step + 1} of ${p.steps}${what}. `
}

function progressText(t: SyncTaskStatus, p: SyncProgress): string {
  const parts = [`${Math.floor(percent(p))}%`]
  if (p.total_bytes) parts.push(`${bytes(p.bytes)} of ${bytes(p.total_bytes)}`)
  if (p.total_transfers) parts.push(`${p.transfers.toLocaleString()} of ${p.total_transfers.toLocaleString()} files`)
  if (p.checks) parts.push(`${p.checks.toLocaleString()} checked`)
  if (p.speed > 0 && p.transfers < p.total_transfers) parts.push(`${bytes(p.speed)}/s`)
  if (p.eta) parts.push(`about ${duration(Math.max(60, p.eta))} left`)
  if (p.errors) parts.push(`${p.errors} errors`)
  return stepText(t, p) + parts.join(', ')
}

function summary(t: SyncTaskStatus): string {
  const l = t.last
  if (!l) return ''
  const parts: string[] = []
  parts.push(l.transfers ? `${l.transfers.toLocaleString()} files copied (${bytes(l.bytes)})` : 'nothing to copy')
  if (l.deletes) parts.push(`${l.deletes.toLocaleString()} deleted`)
  if (l.checks) parts.push(`${l.checks.toLocaleString()} checked`)
  if (t.started && t.ended) parts.push(`took ${duration(t.ended - t.started)}`)
  return parts.join(', ')
}

function until(unix: number): string {
  const s = unix - Date.now() / 1000
  if (s < 60) return 'within a minute'
  return `in ${duration(s)}`
}

function usageText(a: CloudAccount): string {
  const u = a.usage
  if (!u) return ''
  if (u.total) return `${bytes(u.used ?? 0)} of ${bytes(u.total)} used`
  if (u.used !== undefined) return `${bytes(u.used)} used`
  return ''
}

const anyRunning = computed(() => status.value?.tasks.some((t) => t.running) ?? false)
const hasManual = computed(() => status.value?.tasks.some((t) => t.manual) ?? false)

async function copy(text: string) {
  await navigator.clipboard.writeText(text)
}

// Faster while a task runs, so its progress moves.
// Faster while a task runs, and while the accounts' space is being asked.
useLive(load, () => (status.value?.usage_pending ? 2_000 : anyRunning.value ? 5_000 : 30_000))
</script>

<template>
  <header class="page__head">
    <div>
      <h1>Cloud sync</h1>
      <p>
        Keep folders on the NAS in step with Google Drive, Dropbox or OneDrive: a copy of your cloud files at home, or your
        NAS folders in the cloud. rclone does the work. Every task is a systemd timer, so it keeps running when byonas is
        not there, and System &gt; Services shows its log.
      </p>
    </div>
  </header>

  <p v-if="error" class="error" role="alert">{{ error }}</p>

  <div v-if="status && !status.installed" class="callout callout--warn">
    <p>rclone is not installed. Debian has it.</p>
    <InstallButton name="rclone" @done="load">rclone</InstallButton>
  </div>

  <template v-if="status">
    <section class="card">
      <header class="card__head">
        <div>
          <h2>Accounts</h2>
          <p class="muted small">The logins rclone uses, in <span class="mono">/etc/rclone/rclone.conf</span>. Only root can read that file.</p>
        </div>
        <div class="actions">
          <button type="button" :disabled="!status.installed || !!busy" @click="startAdd"><Icon name="plus" />Add account</button>
        </div>
      </header>
      <div v-if="status.accounts.length" class="table-wrap">
        <table>
          <thead>
            <tr>
              <th scope="col">Account</th>
              <th scope="col">Space</th>
              <th scope="col">Used by</th>
              <th scope="col"><span class="sr-only">Actions</span></th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="a in status.accounts" :key="a.name">
              <th scope="row">
                {{ a.name }}
                <span class="sub">{{ a.provider }}<template v-if="a.own_app">, with an OAuth app of your own</template></span>
              </th>
              <td>
                <div v-if="a.usage?.total" class="meter">
                  <div class="bar" role="progressbar" :aria-valuenow="Math.round(((a.usage.used ?? 0) / a.usage.total) * 100)" aria-valuemin="0" aria-valuemax="100" :aria-label="`Space of ${a.name}`">
                    <div :class="['bar__fill', { 'bar__fill--full': (a.usage.used ?? 0) / a.usage.total > 0.9 }]" :style="{ width: `${((a.usage.used ?? 0) / a.usage.total) * 100}%` }" />
                  </div>
                  <span class="bar__text">{{ usageText(a) }}</span>
                </div>
                <span v-else-if="usageText(a)" class="small">{{ usageText(a) }}</span>
                <span v-if="a.error" class="sub bad-text">Cannot reach it: {{ a.error }}</span>
                <span v-else-if="!a.usage" class="muted small">Checking…</span>
              </td>
              <td class="small">{{ a.used_by.length ? a.used_by.join(', ') : 'nothing yet' }}</td>
              <td class="row-actions">
                <button type="button" class="ghost compact" :disabled="!status.installed || !!busy" @click="relogin = { account: a, token: '', error: '' }">Log in again</button>
                <button type="button" class="ghost compact" :disabled="!status.installed || !!busy || a.used_by.length > 0" :title="a.used_by.length ? 'Remove the tasks that use it first' : undefined" @click="removingAccount = { account: a, error: '' }">Remove</button>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
      <p v-else class="empty">No account yet: Add account links Google Drive, Dropbox or OneDrive.</p>
    </section>

    <section class="card">
      <header class="card__head">
        <div>
          <h2>Tasks</h2>
          <p class="muted small">Each task keeps one folder on the NAS in step with one folder of an account, on a schedule.</p>
        </div>
        <div class="actions">
          <button type="button" :disabled="!status.installed || !status.accounts.length || !!busy" @click="startTask()"><Icon name="plus" />Add task</button>
        </div>
      </header>
      <div v-if="status.tasks.length" class="table-wrap">
        <table>
          <thead>
            <tr>
              <th scope="col">Task</th>
              <th scope="col">Last run</th>
              <th scope="col">Status</th>
              <th scope="col">Next run</th>
              <th scope="col"><span class="sr-only">Actions</span></th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="t in status.tasks" :key="t.unit">
              <th scope="row">
                {{ taskName(t) }}
                <template v-if="!t.manual">
                  <span class="sub mono">{{ t.local }} {{ t.direction === 'up' ? '→' : t.direction === 'down' ? '←' : '⇄' }} {{ t.account }}:{{ t.path || '/' }}</span>
                  <span class="sub">{{ accountOf(t.account)?.provider ?? t.account }}, {{ DIRECTIONS[t.direction].short }}, {{ everyLabel(t.every_minutes).toLowerCase() }}<template v-if="t.limit_kib">, at most {{ bytes(t.limit_kib * 1024) }}/s</template></span>
                </template>
                <template v-else>
                  <span class="sub">Set up by hand: {{ t.description || t.unit }}<template v-if="t.schedule">, {{ t.schedule }}</template></span>
                  <span v-for="(c, i) in t.commands" :key="i" class="sub mono">{{ c.join(' ') }}</span>
                </template>
              </th>
              <td>
                <div v-if="t.running && t.progress" class="meter">
                  <div class="bar" role="progressbar" :aria-valuenow="Math.round(percent(t.progress))" aria-valuemin="0" aria-valuemax="100" :aria-label="`Sync of ${taskName(t)}`">
                    <div class="bar__fill" :style="{ width: `${percent(t.progress)}%` }" />
                  </div>
                  <span class="bar__text">{{ progressText(t, t.progress) }}</span>
                  <span v-if="t.progress.current?.length" class="sub mono" :title="t.progress.current.join('\n')">{{ t.progress.current[0] }}</span>
                </div>
                <span v-else-if="t.running" class="muted small">Started {{ ago(t.started!) }}<template v-if="t.manual">; rclone in this unit does not report its progress</template></span>
                <template v-else-if="t.ended">
                  <span :title="moment(t.ended)">{{ ago(t.ended) }}</span>
                  <span v-if="summary(t)" class="sub">{{ summary(t) }}</span>
                </template>
                <span v-else class="muted small">Nothing since the NAS started</span>
                <span v-if="t.error" :class="['sub', t.result === 'failed' ? 'bad-text' : 'warn-text']">{{ t.error }}</span>
              </td>
              <td>
                <span :class="['badge', badge(t).cls]">{{ badge(t).text }}</span>
              </td>
              <td class="small">
                <span v-if="t.running" class="muted">After this run</span>
                <span v-else-if="t.next" :title="moment(t.next)">{{ until(t.next) }}</span>
                <span v-else class="muted">{{ t.scheduled ? '' : 'Not scheduled' }}</span>
              </td>
              <td class="row-actions">
                <button type="button" class="ghost compact" :disabled="!!busy || t.running" @click="syncNow(t)">{{ busy === 'run:' + t.unit ? 'Starting…' : 'Sync now' }}</button>
                <template v-if="!t.manual">
                  <button type="button" class="ghost compact" :disabled="!!busy" @click="startTask(t)">Edit</button>
                  <button type="button" class="ghost compact" :disabled="!!busy" @click="removingTask = { task: t, error: '' }">Remove</button>
                </template>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
      <p v-else class="empty">No task yet. Add an account, then Add task picks a folder on the NAS and one in the cloud.</p>
      <p v-if="hasManual" class="muted small">
        A task set up by hand is a systemd unit in /etc/systemd/system that runs rclone. byonas starts it when you ask, and
        mails when it fails, but leaves the unit itself alone.
      </p>
    </section>
  </template>

  <EditDialog v-if="adding" title="Add account" subtitle="Log in once; rclone keeps the login fresh" @close="adding = null">
    <form class="modal__body" @submit.prevent="addAccount">
      <HelpForm>
        <HelpSection title="Provider">
          <label class="field">
            Provider
            <select :value="adding.provider" @change="pickProvider(($event.target as HTMLSelectElement).value)">
              <option v-for="(label, p) in status?.providers" :key="p" :value="p">{{ label }}</option>
            </select>
          </label>
          <label class="field">
            Name
            <input v-model.trim="adding.name" class="mono" required pattern="[A-Za-z0-9][A-Za-z0-9_\-]{0,31}" spellcheck="false" />
          </label>
          <template #help>
            <p>The name is how tasks and rclone refer to the account. Two accounts of one provider, such as yours and a partner's, each get their own.</p>
          </template>
        </HelpSection>
        <HelpSection title="OAuth app">
          <label class="check"><input v-model="adding.own" type="checkbox" /> Use an OAuth app of my own</label>
          <template v-if="adding.own">
            <label class="field">
              Client ID
              <input v-model.trim="adding.client_id" class="mono" required spellcheck="false" autocomplete="off" />
            </label>
            <label class="field">
              Client secret
              <input v-model.trim="adding.client_secret" class="mono" required spellcheck="false" autocomplete="off" />
            </label>
          </template>
          <template #help>
            <p>
              Without one, rclone logs in through its own app, which every rclone user shares. That works, but for Google Drive
              it is slow at busy times. An app of your own takes ten minutes in the Google Cloud console; rclone's documentation
              explains it under "Making your own client_id".
            </p>
          </template>
        </HelpSection>
        <HelpSection title="Log in">
          <p>On a computer with a web browser and rclone, in a terminal:</p>
          <pre class="console">{{ addCommand }}</pre>
          <div class="form-row">
            <button type="button" class="compact" @click="copy(addCommand)">Copy</button>
          </div>
          <label class="field">
            What rclone printed
            <textarea v-model="adding.token" class="mono" rows="4" required spellcheck="false" placeholder="{&quot;access_token&quot;:…}" />
          </label>
          <template #help>
            <p>The browser opens at the login page of the provider. After you allow access, rclone prints a block between arrows: paste it here, the arrows may come along.</p>
            <p class="muted">rclone is in every Linux distribution and in Homebrew (brew install rclone); on Windows: winget install Rclone.Rclone.</p>
          </template>
        </HelpSection>
        <pre v-if="adding.error" class="error console">{{ adding.error }}</pre>
        <div class="form-row">
          <button type="submit" class="primary" :disabled="busy === 'add'">{{ busy === 'add' ? 'Checking the login…' : 'Add' }}</button>
          <button type="button" class="ghost" @click="adding = null">Cancel</button>
        </div>
      </HelpForm>
    </form>
  </EditDialog>

  <EditDialog v-if="relogin" :title="`Log in to ${relogin.account.name} again`" :subtitle="relogin.account.provider" @close="relogin = null">
    <form class="modal__body stack" @submit.prevent="saveToken">
      <p>On a computer with a web browser and rclone, in a terminal:</p>
      <pre class="console">{{ authorize(relogin.account.type) }}</pre>
      <div class="form-row">
        <button type="button" class="compact" @click="copy(authorize(relogin.account.type))">Copy</button>
      </div>
      <p v-if="relogin.account.own_app" class="muted small">
        This account logs in through an OAuth app of your own: add its client ID and secret, in quotes, after "{{ relogin.account.type }}".
      </p>
      <label class="field">
        What rclone printed
        <textarea v-model="relogin.token" class="mono" rows="4" required spellcheck="false" />
      </label>
      <pre v-if="relogin.error" class="error console">{{ relogin.error }}</pre>
      <div class="form-row">
        <button type="submit" class="primary" :disabled="busy === 'relogin'">{{ busy === 'relogin' ? 'Checking the login…' : 'Save' }}</button>
        <button type="button" class="ghost" @click="relogin = null">Cancel</button>
      </div>
    </form>
  </EditDialog>

  <EditDialog v-if="removingAccount" :title="`Remove ${removingAccount.account.name}`" @close="removingAccount = null">
    <form class="modal__body stack" @submit.prevent="removeAccount">
      <p>rclone forgets this login. Nothing is deleted, not on the NAS and not at {{ removingAccount.account.provider }}.</p>
      <pre v-if="removingAccount.error" class="error console">{{ removingAccount.error }}</pre>
      <div class="form-row">
        <button type="submit" class="danger" :disabled="busy === 'remove-account'">{{ busy === 'remove-account' ? 'Removing…' : 'Remove' }}</button>
        <button type="button" class="ghost" @click="removingAccount = null">Cancel</button>
      </div>
    </form>
  </EditDialog>

  <EditDialog v-if="editing" :title="editing.isNew ? 'Add task' : `Task ${editing.task.name}`" subtitle="A folder on the NAS and one in the cloud, kept in step" @close="editing = null">
    <form class="modal__body" @submit.prevent="saveTask">
      <HelpForm>
        <HelpSection v-if="editing.isNew" title="Name">
          <label class="field">
            Name
            <input v-model.trim="editing.task.name" class="mono" required pattern="[a-z0-9][a-z0-9\-]{0,31}" placeholder="for example: photos" spellcheck="false" />
          </label>
          <template #help>
            <p>Lowercase letters, digits and dashes. The systemd unit is called byonas-sync-<i>name</i>.</p>
          </template>
        </HelpSection>
        <HelpSection title="Cloud">
          <label class="field">
            Account
            <select v-model="editing.task.account" required>
              <option v-for="a in status?.accounts" :key="a.name" :value="a.name">{{ a.name }} ({{ a.provider }})</option>
            </select>
          </label>
          <label class="field">
            Folder in the cloud
            <input v-model.trim="editing.task.path" class="mono" placeholder="empty: everything in the account" spellcheck="false" />
          </label>
          <template #help>
            <p>A path such as <code>Photos/2026</code>, as the provider's website shows it. Empty is the whole account.</p>
          </template>
        </HelpSection>
        <HelpSection title="NAS">
          <label class="field">
            Folder on the NAS
            <input v-model.trim="editing.task.local" class="mono" list="sync-folders" required pattern="/.+" placeholder="for example: /mnt/storage/GoogleDrive" spellcheck="false" />
          </label>
          <datalist id="sync-folders">
            <option v-for="f in folders" :key="f" :value="f" />
          </datalist>
          <template #help>
            <p>A dataset or a folder in one. With "from the cloud" byonas makes the folder if it is not there yet.</p>
          </template>
        </HelpSection>
        <HelpSection title="Direction">
          <fieldset class="field">
            <legend>Direction</legend>
            <label v-for="(d, key) in DIRECTIONS" :key="key" class="check">
              <input v-model="editing.task.direction" type="radio" :value="key" /> {{ d.short[0].toUpperCase() + d.short.slice(1) }}
            </label>
          </fieldset>
          <template #help>
            <p>{{ DIRECTIONS[editing.task.direction].long }}</p>
            <p v-if="editing.task.direction === 'down'">
              Google Docs, Sheets and Slides come down as Word, Excel and PowerPoint files.
            </p>
            <p v-if="editing.task.direction === 'down'">
              A file deleted in the cloud is deleted on the NAS too. Snapshots of the dataset keep what was there: give it a
              snapshot schedule on the Storage page.
            </p>
            <p v-else-if="editing.task.direction === 'up'">
              A file deleted on the NAS is deleted in the cloud too; the provider keeps it in its trash for a while. Google Docs,
              Sheets and Slides stay as they are: they exist only in Drive.
            </p>
            <p v-else>
              Deleting or renaming a file on one side does not carry over: it comes back from the other side, under its old
              name. Two-way sync with deletes needs a newer rclone than Debian's. Google Docs come down as Word, Excel and
              PowerPoint files; a change to such a file on the NAS does not go back into the Doc.
            </p>
          </template>
        </HelpSection>
        <HelpSection title="When">
          <label class="field">
            Sync
            <select v-model.number="editing.task.every_minutes">
              <option v-for="m in status?.every" :key="m" :value="m">{{ everyLabel(m) }}</option>
            </select>
          </label>
          <label class="field">
            Speed limit (KiB/s, 0 for none)
            <input v-model.number="editing.task.limit_kib" type="number" min="0" required />
          </label>
          <template #help>
            <p>A run only copies what changed, so even every few minutes is light once the first run is done. A run that is still busy when the next one is due simply finishes first.</p>
            <p>The limit holds for uploads and downloads both, so the internet connection stays usable.</p>
          </template>
        </HelpSection>
        <pre v-if="editing.error" class="error console">{{ editing.error }}</pre>
        <div class="form-row">
          <button type="submit" class="primary" :disabled="busy === 'task'">{{ busy === 'task' ? 'Saving…' : editing.isNew ? 'Add and sync now' : 'Save' }}</button>
          <button type="button" class="ghost" @click="editing = null">Cancel</button>
        </div>
      </HelpForm>
    </form>
  </EditDialog>

  <EditDialog v-if="removingTask" :title="`Remove task ${removingTask.task.name}`" @close="removingTask = null">
    <form class="modal__body stack" @submit.prevent="removeTask">
      <p>The task stops and its timer goes. The files stay where they are, on the NAS and in the cloud.</p>
      <p v-if="removingTask.task.running" class="callout callout--warn">It is syncing right now: that run is stopped halfway.</p>
      <pre v-if="removingTask.error" class="error console">{{ removingTask.error }}</pre>
      <div class="form-row">
        <button type="submit" class="danger" :disabled="busy === 'remove-task'">{{ busy === 'remove-task' ? 'Removing…' : 'Remove' }}</button>
        <button type="button" class="ghost" @click="removingTask = null">Cancel</button>
      </div>
    </form>
  </EditDialog>
</template>
