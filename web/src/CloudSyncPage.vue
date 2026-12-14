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
import { Copy, Plus } from '@lucide/vue'
import { Button } from '@/components/ui/button'
import { Card, CardAction, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { NativeSelect } from '@/components/ui/native-select'
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { Textarea } from '@/components/ui/textarea'
import { cn } from '@/lib/utils'
import FormField from './components/FormField.vue'
import LogView from './components/LogView.vue'
import MeterBar from './components/MeterBar.vue'
import Notice from './components/Notice.vue'
import StateBadge, { type StateKind } from './components/StateBadge.vue'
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

function badge(t: SyncTaskStatus): { text: string; cls: StateKind } {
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

const sub = 'block text-xs font-normal text-muted-foreground'
const check = 'flex items-center gap-2 text-sm'
// On a phone every row is a block of its own: name and state on top.
const row = 'max-xl:grid max-xl:grid-cols-[minmax(0,1fr)_auto] max-xl:gap-x-3 max-xl:gap-y-1.5 max-xl:p-4 max-xl:[&>td]:p-0!'
const actions = 'flex flex-wrap justify-end gap-1 xl:flex-nowrap max-xl:justify-start'
</script>

<template>
  <p class="text-muted-foreground">
    A copy of your cloud files at home, or your NAS folders in the cloud. rclone does the work. Every task is a systemd timer, so it keeps running when
    byonas is not there, and System &gt; Services shows its log.
  </p>

  <Notice v-if="error" kind="bad">{{ error }}</Notice>

  <Notice v-if="status && !status.installed" kind="warn">
    <p>rclone is not installed. Debian has it.</p>
    <InstallButton name="rclone" @done="load">rclone</InstallButton>
  </Notice>

  <template v-if="status">
    <Card class="gap-0 pb-0">
      <CardHeader class="border-b">
        <CardTitle class="font-semibold">Accounts</CardTitle>
        <CardDescription>The logins rclone uses, in <span class="font-mono">/etc/rclone/rclone.conf</span>. Only root can read that file.</CardDescription>
        <CardAction>
          <Button variant="outline" :disabled="!status.installed || !!busy" @click="startAdd"><Plus />Add account</Button>
        </CardAction>
      </CardHeader>
      <Table v-if="status.accounts.length" class="max-xl:block">
        <TableHeader class="max-xl:hidden">
          <TableRow>
            <TableHead>Account</TableHead>
            <TableHead class="w-72">Space</TableHead>
            <TableHead class="w-48">Used by</TableHead>
            <TableHead class="w-48"><span class="sr-only">Actions</span></TableHead>
          </TableRow>
        </TableHeader>
        <TableBody class="max-xl:block">
          <TableRow v-for="a in status.accounts" :key="a.name" :class="row">
            <TableCell class="max-xl:col-span-2">
              <span class="font-semibold">{{ a.name }}</span>
              <span :class="sub">{{ a.provider }}<template v-if="a.own_app">, with an OAuth app of your own</template></span>
            </TableCell>
            <TableCell class="max-xl:col-span-2">
              <MeterBar v-if="a.usage?.total" :value="((a.usage.used ?? 0) / a.usage.total) * 100" :label="`Space of ${a.name}`">{{ usageText(a) }}</MeterBar>
              <span v-else-if="usageText(a)" class="text-sm">{{ usageText(a) }}</span>
              <span v-if="a.error" :class="cn(sub, 'text-bad')">Cannot reach it: {{ a.error }}</span>
              <span v-else-if="!a.usage" class="text-sm text-muted-foreground">Checking…</span>
            </TableCell>
            <TableCell class="text-sm max-xl:col-span-2">
              <span class="text-muted-foreground xl:hidden">Used by: </span>{{ a.used_by.length ? a.used_by.join(', ') : 'nothing yet' }}
            </TableCell>
            <TableCell class="max-xl:col-span-2">
              <div :class="actions">
                <Button variant="ghost" size="sm" :disabled="!status.installed || !!busy" @click="relogin = { account: a, token: '', error: '' }">Log in again</Button>
                <Button
                  variant="ghost"
                  size="sm"
                  :disabled="!status.installed || !!busy || a.used_by.length > 0"
                  :title="a.used_by.length ? 'Remove the tasks that use it first' : undefined"
                  @click="removingAccount = { account: a, error: '' }"
                >
                  Remove
                </Button>
              </div>
            </TableCell>
          </TableRow>
        </TableBody>
      </Table>
      <p v-else class="p-8 text-center text-muted-foreground">No account yet: Add account links Google Drive, Dropbox or OneDrive.</p>
    </Card>

    <Card class="gap-0 pb-0">
      <CardHeader class="border-b">
        <CardTitle class="font-semibold">Tasks</CardTitle>
        <CardDescription>Each task keeps one folder on the NAS in step with one folder of an account, on a schedule.</CardDescription>
        <CardAction>
          <Button variant="outline" :disabled="!status.installed || !status.accounts.length || !!busy" @click="startTask()"><Plus />Add task</Button>
        </CardAction>
      </CardHeader>
      <Table v-if="status.tasks.length" class="max-xl:block">
        <TableHeader class="max-xl:hidden">
          <TableRow>
            <TableHead>Task</TableHead>
            <TableHead class="w-72">Last run</TableHead>
            <TableHead class="w-32">Status</TableHead>
            <TableHead class="w-32">Next run</TableHead>
            <TableHead class="w-52"><span class="sr-only">Actions</span></TableHead>
          </TableRow>
        </TableHeader>
        <TableBody class="max-xl:block">
          <TableRow v-for="t in status.tasks" :key="t.unit" :class="row">
            <TableCell>
              <span class="font-semibold">{{ taskName(t) }}</span>
              <template v-if="!t.manual">
                <span :class="cn(sub, 'font-mono break-all')">{{ t.local }} {{ t.direction === 'up' ? '→' : t.direction === 'down' ? '←' : '⇄' }} {{ t.account }}:{{ t.path || '/' }}</span>
                <span :class="sub"
                  >{{ accountOf(t.account)?.provider ?? t.account }}, {{ DIRECTIONS[t.direction].short }}, {{ everyLabel(t.every_minutes).toLowerCase()
                  }}<template v-if="t.limit_kib">, at most {{ bytes(t.limit_kib * 1024) }}/s</template></span
                >
              </template>
              <template v-else>
                <span :class="sub">Set up by hand: {{ t.description || t.unit }}<template v-if="t.schedule">, {{ t.schedule }}</template></span>
                <span v-for="(c, i) in t.commands" :key="i" :class="cn(sub, 'font-mono break-all')">{{ c.join(' ') }}</span>
              </template>
            </TableCell>
            <TableCell class="max-xl:col-span-2">
              <div class="grid gap-1">
                <template v-if="t.running && t.progress">
                  <MeterBar :value="percent(t.progress)" :full="101" :label="`Sync of ${taskName(t)}`">{{ progressText(t, t.progress) }}</MeterBar>
                  <span v-if="t.progress.current?.length" :class="cn(sub, 'truncate font-mono xl:max-w-72')" :title="t.progress.current.join('\n')">{{ t.progress.current[0] }}</span>
                </template>
                <span v-else-if="t.running" class="text-sm text-muted-foreground"
                  >Started {{ ago(t.started!) }}<template v-if="t.manual">; rclone in this unit does not report its progress</template></span
                >
                <template v-else-if="t.ended">
                  <span :title="moment(t.ended)">{{ ago(t.ended) }}</span>
                  <span v-if="summary(t)" :class="sub">{{ summary(t) }}</span>
                </template>
                <span v-else class="text-sm text-muted-foreground">Nothing since the NAS started</span>
                <span v-if="t.error" :class="cn(sub, t.result === 'failed' ? 'text-bad' : 'text-warn')">{{ t.error }}</span>
              </div>
            </TableCell>
            <TableCell class="max-xl:col-start-2 max-xl:row-start-1 max-xl:justify-self-end">
              <StateBadge :kind="badge(t).cls">{{ badge(t).text }}</StateBadge>
            </TableCell>
            <TableCell class="text-sm whitespace-nowrap max-xl:col-span-2">
              <span class="text-muted-foreground xl:hidden">Next run: </span>
              <span v-if="t.running" class="text-muted-foreground">After this run</span>
              <span v-else-if="t.next" :title="moment(t.next)">{{ until(t.next) }}</span>
              <span v-else class="text-muted-foreground">{{ t.scheduled ? '' : 'Not scheduled' }}</span>
            </TableCell>
            <TableCell class="max-xl:col-span-2">
              <div :class="actions">
                <Button variant="ghost" size="sm" :disabled="!!busy || t.running" @click="syncNow(t)">{{ busy === 'run:' + t.unit ? 'Starting…' : 'Sync now' }}</Button>
                <template v-if="!t.manual">
                  <Button variant="ghost" size="sm" :disabled="!!busy" @click="startTask(t)">Edit</Button>
                  <Button variant="ghost" size="sm" :disabled="!!busy" @click="removingTask = { task: t, error: '' }">Remove</Button>
                </template>
              </div>
            </TableCell>
          </TableRow>
        </TableBody>
      </Table>
      <p v-else class="p-8 text-center text-muted-foreground">No task yet. Add an account, then Add task picks a folder on the NAS and one in the cloud.</p>
      <p v-if="hasManual" class="border-t px-4 py-3 text-sm text-muted-foreground">
        A task set up by hand is a systemd unit in /etc/systemd/system that runs rclone. byonas starts it when you ask, and mails when it fails, but leaves the
        unit itself alone.
      </p>
    </Card>
  </template>

  <EditDialog v-if="adding" title="Add account" subtitle="Log in once; rclone keeps the login fresh" @close="adding = null">
    <form class="p-5" @submit.prevent="addAccount">
      <HelpForm>
        <HelpSection title="Provider">
          <div class="grid gap-3 sm:grid-cols-2">
            <FormField label="Provider">
              <NativeSelect :model-value="adding.provider" class="w-full" @update:model-value="(v) => pickProvider(String(v))">
                <option v-for="(label, p) in status?.providers" :key="p" :value="p">{{ label }}</option>
              </NativeSelect>
            </FormField>
            <FormField label="Name">
              <Input v-model.trim="adding.name" class="font-mono" required pattern="[A-Za-z0-9][A-Za-z0-9_\-]{0,31}" spellcheck="false" />
            </FormField>
          </div>
          <template #help>
            <p>The name is how tasks and rclone refer to the account. Two accounts of one provider, such as yours and a partner's, each get their own.</p>
          </template>
        </HelpSection>
        <HelpSection title="OAuth app">
          <label :class="check"><Checkbox v-model="adding.own" /> Use an OAuth app of my own</label>
          <div v-if="adding.own" class="grid gap-3 sm:grid-cols-2">
            <FormField label="Client ID">
              <Input v-model.trim="adding.client_id" class="font-mono" required spellcheck="false" autocomplete="off" />
            </FormField>
            <FormField label="Client secret">
              <Input v-model.trim="adding.client_secret" class="font-mono" required spellcheck="false" autocomplete="off" />
            </FormField>
          </div>
          <template #help>
            <p>
              Without one, rclone logs in through its own app, which every rclone user shares. That works, but for Google Drive it is slow at busy times. An app
              of your own takes ten minutes in the Google Cloud console; rclone's documentation explains it under "Making your own client_id".
            </p>
          </template>
        </HelpSection>
        <HelpSection title="Log in">
          <p class="text-sm">On a computer with a web browser and rclone, in a terminal:</p>
          <LogView>{{ addCommand }}</LogView>
          <div>
            <Button type="button" variant="outline" size="sm" @click="copy(addCommand)"><Copy />Copy</Button>
          </div>
          <FormField label="What rclone printed">
            <Textarea v-model="adding.token" class="font-mono" rows="4" required spellcheck="false" placeholder='{"access_token":…}' />
          </FormField>
          <template #help>
            <p>
              The browser opens at the login page of the provider. After you allow access, rclone prints a block between arrows: paste it here, the arrows may
              come along.
            </p>
            <p class="text-muted-foreground">rclone is in every Linux distribution and in Homebrew (brew install rclone); on Windows: winget install Rclone.Rclone.</p>
          </template>
        </HelpSection>
        <LogView v-if="adding.error" class="text-bad">{{ adding.error }}</LogView>
        <div class="flex flex-wrap gap-2">
          <Button type="submit" :disabled="busy === 'add'">{{ busy === 'add' ? 'Checking the login…' : 'Add' }}</Button>
          <Button type="button" variant="ghost" @click="adding = null">Cancel</Button>
        </div>
      </HelpForm>
    </form>
  </EditDialog>

  <EditDialog v-if="relogin" :title="`Log in to ${relogin.account.name} again`" :subtitle="relogin.account.provider" @close="relogin = null">
    <form class="grid gap-4 p-5" @submit.prevent="saveToken">
      <p>On a computer with a web browser and rclone, in a terminal:</p>
      <LogView>{{ authorize(relogin.account.type) }}</LogView>
      <div>
        <Button type="button" variant="outline" size="sm" @click="copy(authorize(relogin.account.type))"><Copy />Copy</Button>
      </div>
      <p v-if="relogin.account.own_app" class="text-sm text-muted-foreground">
        This account logs in through an OAuth app of your own: add its client ID and secret, in quotes, after "{{ relogin.account.type }}".
      </p>
      <FormField label="What rclone printed">
        <Textarea v-model="relogin.token" class="font-mono" rows="4" required spellcheck="false" />
      </FormField>
      <LogView v-if="relogin.error" class="text-bad">{{ relogin.error }}</LogView>
      <div class="flex flex-wrap gap-2">
        <Button type="submit" :disabled="busy === 'relogin'">{{ busy === 'relogin' ? 'Checking the login…' : 'Save' }}</Button>
        <Button type="button" variant="ghost" @click="relogin = null">Cancel</Button>
      </div>
    </form>
  </EditDialog>

  <EditDialog v-if="removingAccount" :title="`Remove ${removingAccount.account.name}`" @close="removingAccount = null">
    <form class="grid gap-4 p-5" @submit.prevent="removeAccount">
      <p>rclone forgets this login. Nothing is deleted, not on the NAS and not at {{ removingAccount.account.provider }}.</p>
      <LogView v-if="removingAccount.error" class="text-bad">{{ removingAccount.error }}</LogView>
      <div class="flex flex-wrap gap-2">
        <Button type="submit" variant="destructive" :disabled="busy === 'remove-account'">{{ busy === 'remove-account' ? 'Removing…' : 'Remove' }}</Button>
        <Button type="button" variant="ghost" @click="removingAccount = null">Cancel</Button>
      </div>
    </form>
  </EditDialog>

  <EditDialog
    v-if="editing"
    :title="editing.isNew ? 'Add task' : `Task ${editing.task.name}`"
    subtitle="A folder on the NAS and one in the cloud, kept in step"
    @close="editing = null"
  >
    <form class="p-5" @submit.prevent="saveTask">
      <HelpForm>
        <HelpSection v-if="editing.isNew" title="Name">
          <FormField label="Name">
            <Input v-model.trim="editing.task.name" class="font-mono" required pattern="[a-z0-9][a-z0-9\-]{0,31}" placeholder="for example: photos" spellcheck="false" />
          </FormField>
          <template #help>
            <p>Lowercase letters, digits and dashes. The systemd unit is called byonas-sync-<i>name</i>.</p>
          </template>
        </HelpSection>
        <HelpSection title="Cloud">
          <div class="grid gap-3 sm:grid-cols-2">
            <FormField label="Account">
              <NativeSelect v-model="editing.task.account" required class="w-full">
                <option v-for="a in status?.accounts" :key="a.name" :value="a.name">{{ a.name }} ({{ a.provider }})</option>
              </NativeSelect>
            </FormField>
            <FormField label="Folder in the cloud">
              <Input v-model.trim="editing.task.path" class="font-mono" placeholder="empty: everything in the account" spellcheck="false" />
            </FormField>
          </div>
          <template #help>
            <p>A path such as <code class="font-mono text-xs">Photos/2026</code>, as the provider's website shows it. Empty is the whole account.</p>
          </template>
        </HelpSection>
        <HelpSection title="NAS">
          <FormField label="Folder on the NAS">
            <Input
              v-model.trim="editing.task.local"
              class="font-mono"
              list="sync-folders"
              required
              pattern="/.+"
              placeholder="for example: /mnt/storage/GoogleDrive"
              spellcheck="false"
            />
          </FormField>
          <datalist id="sync-folders">
            <option v-for="f in folders" :key="f" :value="f" />
          </datalist>
          <template #help>
            <p>A dataset or a folder in one. With "from the cloud" byonas makes the folder if it is not there yet.</p>
          </template>
        </HelpSection>
        <HelpSection title="Direction">
          <fieldset>
            <legend class="mb-2 text-sm font-medium">Direction</legend>
            <RadioGroup v-model="editing.task.direction" class="gap-2.5">
              <label v-for="(d, key) in DIRECTIONS" :key="key" :class="check">
                <RadioGroupItem :value="key" /> {{ d.short[0].toUpperCase() + d.short.slice(1) }}
              </label>
            </RadioGroup>
          </fieldset>
          <template #help>
            <p>{{ DIRECTIONS[editing.task.direction].long }}</p>
            <p v-if="editing.task.direction === 'down'">Google Docs, Sheets and Slides come down as Word, Excel and PowerPoint files.</p>
            <p v-if="editing.task.direction === 'down'">
              A file deleted in the cloud is deleted on the NAS too. Snapshots of the dataset keep what was there: give it a snapshot schedule on the Storage
              page.
            </p>
            <p v-else-if="editing.task.direction === 'up'">
              A file deleted on the NAS is deleted in the cloud too; the provider keeps it in its trash for a while. Google Docs, Sheets and Slides stay as they
              are: they exist only in Drive.
            </p>
            <p v-else>
              Deleting or renaming a file on one side does not carry over: it comes back from the other side, under its old name. Two-way sync with deletes
              needs a newer rclone than Debian's. Google Docs come down as Word, Excel and PowerPoint files; a change to such a file on the NAS does not go back
              into the Doc.
            </p>
          </template>
        </HelpSection>
        <HelpSection title="When">
          <div class="grid gap-3 sm:grid-cols-2">
            <FormField label="Sync">
              <NativeSelect v-model.number="editing.task.every_minutes" class="w-full">
                <option v-for="m in status?.every" :key="m" :value="m">{{ everyLabel(m) }}</option>
              </NativeSelect>
            </FormField>
            <FormField label="Speed limit (KiB/s, 0 for none)">
              <Input v-model.number="editing.task.limit_kib" type="number" min="0" required />
            </FormField>
          </div>
          <template #help>
            <p>
              A run only copies what changed, so even every few minutes is light once the first run is done. A run that is still busy when the next one is due
              simply finishes first.
            </p>
            <p>The limit holds for uploads and downloads both, so the internet connection stays usable.</p>
          </template>
        </HelpSection>
        <LogView v-if="editing.error" class="text-bad">{{ editing.error }}</LogView>
        <div class="flex flex-wrap gap-2">
          <Button type="submit" :disabled="busy === 'task'">{{ busy === 'task' ? 'Saving…' : editing.isNew ? 'Add and sync now' : 'Save' }}</Button>
          <Button type="button" variant="ghost" @click="editing = null">Cancel</Button>
        </div>
      </HelpForm>
    </form>
  </EditDialog>

  <EditDialog v-if="removingTask" :title="`Remove task ${removingTask.task.name}`" @close="removingTask = null">
    <form class="grid gap-4 p-5" @submit.prevent="removeTask">
      <p>The task stops and its timer goes. The files stay where they are, on the NAS and in the cloud.</p>
      <Notice v-if="removingTask.task.running" kind="warn">It is syncing right now: that run is stopped halfway.</Notice>
      <LogView v-if="removingTask.error" class="text-bad">{{ removingTask.error }}</LogView>
      <div class="flex flex-wrap gap-2">
        <Button type="submit" variant="destructive" :disabled="busy === 'remove-task'">{{ busy === 'remove-task' ? 'Removing…' : 'Remove' }}</Button>
        <Button type="button" variant="ghost" @click="removingTask = null">Cancel</Button>
      </div>
    </form>
  </EditDialog>
</template>
