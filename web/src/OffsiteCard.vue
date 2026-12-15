<script setup lang="ts">
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { NativeSelect } from '@/components/ui/native-select'
import { Textarea } from '@/components/ui/textarea'
import FormField from './components/FormField.vue'
import LogView from './components/LogView.vue'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group'
import ListCheck from './components/ListCheck.vue'
import MeterBar from './components/MeterBar.vue'
import Notice from './components/Notice.vue'
import StateBadge, { type StateKind } from './components/StateBadge.vue'
import { computed, ref } from 'vue'
import {
  getOffsite,
  makeOffsiteKey,
  offsiteRecoveryURL,
  removeOffsite,
  runOffsite,
  setupOffsite,
  stopOffsite,
  Unauthorized,
  updateOffsite,
  type AgentProgress,
  type OffsiteStatus,
} from './api'
import EditDialog from './EditDialog.vue'
import HelpForm from './HelpForm.vue'
import HelpSection from './HelpSection.vue'
import InstallButton from './InstallButton.vue'
import { ago, bytes, duration } from './format'
import { useLive } from './live'

// The off-site copy of the NAS itself: snapshots and the backups of the
// other machines are lost with the NAS, so byonas copies the chosen
// datasets, encrypted, to a place somewhere else, every day.

const emit = defineEmits<{ unauthorized: [] }>()

const st = ref<OffsiteStatus | null>(null)
const error = ref('')
const busy = ref('')

interface Form {
  kind: 'sftp' | 'account'
  host: string
  port: number
  user: string
  path: string
  account: string
  existing: boolean
  password: string
  datasets: string[]
  at: string
  error: string
}
const form = ref<Form | null>(null)
const changing = ref<{ datasets: string[]; at: string; error: string } | null>(null)
const removing = ref<{ error: string } | null>(null)
// Just set up: ask to save the recovery sheet.
const fresh = ref(false)

function fail(e: unknown) {
  if (e instanceof Unauthorized) emit('unauthorized')
  else error.value = (e as Error).message
}

async function load() {
  try {
    st.value = await getOffsite()
    error.value = ''
  } catch (e) {
    fail(e)
  }
}

useLive(load, () => (st.value?.running ? 5_000 : 30_000))

const unix = (s: string) => Date.parse(s) / 1000

function startSetup() {
  const s = st.value!
  form.value = {
    kind: s.accounts.length && !s.ssh ? 'account' : 'sftp',
    host: '',
    port: 23,
    user: '',
    path: `byonas-${s.hostname}`,
    account: s.accounts[0] ?? '',
    existing: false,
    password: '',
    datasets: [],
    at: '02:30',
    error: '',
  }
}

async function makeKey() {
  busy.value = 'key'
  try {
    await makeOffsiteKey()
    await load()
  } catch (e) {
    if (e instanceof Unauthorized) emit('unauthorized')
    else form.value!.error = (e as Error).message
  } finally {
    busy.value = ''
  }
}

async function setup() {
  const f = form.value!
  f.error = ''
  busy.value = 'setup'
  try {
    const target =
      f.kind === 'sftp' ? { kind: f.kind, host: f.host, port: f.port, user: f.user, path: f.path } : { kind: f.kind, account: f.account, path: f.path }
    await setupOffsite({ ...target, password: f.existing ? f.password : '', datasets: f.datasets, at: f.at })
    form.value = null
    fresh.value = true
    await load()
  } catch (e) {
    if (e instanceof Unauthorized) emit('unauthorized')
    else f.error = (e as Error).message
  } finally {
    busy.value = ''
  }
}

async function change() {
  const c = changing.value!
  c.error = ''
  busy.value = 'change'
  try {
    await updateOffsite({ datasets: c.datasets, at: c.at })
    changing.value = null
    await load()
  } catch (e) {
    if (e instanceof Unauthorized) emit('unauthorized')
    else c.error = (e as Error).message
  } finally {
    busy.value = ''
  }
}

async function remove() {
  const r = removing.value!
  r.error = ''
  busy.value = 'remove'
  try {
    await removeOffsite()
    removing.value = null
    fresh.value = false
    await load()
  } catch (e) {
    if (e instanceof Unauthorized) emit('unauthorized')
    else r.error = (e as Error).message
  } finally {
    busy.value = ''
  }
}

async function act(what: 'run' | 'stop') {
  busy.value = what
  try {
    await (what === 'run' ? runOffsite() : stopOffsite())
    await load()
  } catch (e) {
    fail(e)
  } finally {
    busy.value = ''
  }
}

// The browser saves the sheet as a file.
function downloadSheet() {
  const a = document.createElement('a')
  a.href = offsiteRecoveryURL
  a.download = ''
  a.click()
}

async function copy(text: string) {
  await navigator.clipboard.writeText(text)
}

// 7 daily, 5 weekly and 12 monthly copies.
const keepText = computed(() => {
  const k = st.value?.keep ?? []
  const parts: string[] = []
  for (let i = 0; i + 1 < k.length; i += 2) parts.push(`${k[i + 1]} ${k[i].replace('--keep-', '')}`)
  return parts.length > 1 ? `${parts.slice(0, -1).join(', ')} and ${parts[parts.length - 1]} copies` : `${parts[0] ?? ''} copies`
})

const DT = 'text-xs font-semibold tracking-wider text-muted-foreground uppercase'
const SUB = 'text-xs text-muted-foreground'

const badge = computed((): { text: string; cls: StateKind } => {
  const s = st.value!
  if (s.running && !s.last_ok) return { text: 'First copy', cls: 'info' }
  switch (s.state) {
    case 'ok':
      return { text: 'Up to date', cls: 'ok' }
    case 'late':
      return { text: s.last_ok ? 'Late' : 'No copy yet', cls: 'warn' }
    default:
      return { text: s.last_ok ? 'Overdue' : 'No copy yet', cls: 'bad' }
  }
})

function progressText(p: AgentProgress): string {
  const done = `${Math.floor(p.percent)}%, ${bytes(p.bytes_done)} of ${bytes(p.total_bytes)}, ${p.files_done.toLocaleString()} of ${p.total_files.toLocaleString()} files`
  const left = p.seconds_remaining ? `, about ${duration(Math.max(60, p.seconds_remaining))} left` : ''
  return done + left
}

const phaseText = computed(() => {
  const p = st.value?.progress
  switch (p?.phase) {
    case 'snapshot':
      return 'Taking the snapshots…'
    case 'backup':
      return p.progress ? progressText(p.progress) : 'Reading what changed…'
    case 'forget':
      return 'Removing copies past the ones to keep…'
    case 'prune':
      return 'Removing the data of old copies from the repository (once a week)…'
    default:
      return 'Starting…'
  }
})

const where = computed(() => {
  const c = st.value?.config
  if (!c) return ''
  return c.kind === 'sftp' ? `${c.user}@${c.host}${c.port !== 22 ? `:${c.port}` : ''}, folder ${c.path}` : `cloud account ${c.account}, folder ${c.path}`
})

const size = (name: string) => st.value?.datasets.find((d) => d.name === name)?.used ?? 0
const chosenSize = (names: string[]) => names.reduce((n, d) => n + size(d), 0)
</script>

<template>
  <Card v-if="st" class="gap-0 pb-0">
    <CardHeader class="border-b">
      <CardTitle class="font-semibold">Off-site copy of this NAS</CardTitle>
      <CardDescription>
        Snapshots, and the backups of the other machines, are lost with the NAS: a fire, a theft, a pool that fails. byonas copies the datasets you choose,
        encrypted, to a place somewhere else, every day.
      </CardDescription>
    </CardHeader>

    <div v-if="st.config" class="flex flex-wrap gap-2 border-b px-4 py-3">
      <Button v-if="st.running" variant="outline" size="sm" type="button" :disabled="!!busy" @click="act('stop')">{{ busy === 'stop' ? 'Stopping…' : 'Stop' }}</Button>
      <Button v-else variant="outline" size="sm" type="button" :disabled="!!busy" @click="act('run')">Copy now</Button>
      <Button variant="ghost" size="sm" type="button" :disabled="!!busy" @click="changing = { datasets: [...st.config.datasets], at: st.config.at, error: '' }">Change</Button>
      <Button variant="ghost" size="sm" type="button" @click="downloadSheet">Recovery sheet</Button>
      <Button variant="ghost" size="sm" type="button" :disabled="!!busy" @click="removing = { error: '' }">Remove</Button>
    </div>

    <CardContent class="grid gap-4 py-5">
      <Notice v-if="error" kind="bad">{{ error }}</Notice>

      <Notice v-if="!st.installed" kind="warn">
        <p>restic is not installed. Debian has it.</p>
        <InstallButton name="restic" @done="load">restic</InstallButton>
      </Notice>

      <template v-else-if="!st.config">
        <p>
          There is no off-site copy yet. It goes to an SFTP server (a Hetzner Storage Box, a NAS at a friend's, any server with SSH) or to a cloud account
          from Cloud, Sync.
        </p>
        <div>
          <Button type="button" :disabled="!st.datasets.length" @click="startSetup">Set up</Button>
        </div>
      </template>

      <template v-else>
        <Notice v-if="fresh" kind="warn">
          <p>
            Save the recovery sheet now, somewhere other than on the NAS: in a password manager, or printed. The copy is encrypted, and without its password
            nobody can read it, you included.
          </p>
          <div>
            <Button type="button" size="sm" @click="downloadSheet(); fresh = false">Download the recovery sheet</Button>
          </div>
        </Notice>

        <dl class="grid grid-cols-[repeat(auto-fill,minmax(min(100%,14rem),1fr))] gap-x-6 gap-y-4 text-sm">
          <div>
            <dt :class="DT">Status</dt>
            <dd class="mt-1"><StateBadge :kind="badge.cls">{{ badge.text }}</StateBadge></dd>
          </div>
          <div>
            <dt :class="DT">Where</dt>
            <dd class="mt-0.5 break-words">{{ where }}</dd>
          </div>
          <div>
            <dt :class="DT">What</dt>
            <dd class="mt-0.5 grid">
              <span class="font-mono break-all">{{ st.config.datasets.join(', ') }}</span>
              <span :class="SUB">{{ bytes(chosenSize(st.config.datasets)) }} on the NAS</span>
            </dd>
          </div>
          <div>
            <dt :class="DT">When</dt>
            <dd class="mt-0.5 grid">
              <span>Every day at {{ st.config.at }}<template v-if="st.next">, next {{ new Date(st.next * 1000).toLocaleString() }}</template></span>
              <span :class="SUB">byonas keeps {{ keepText }}</span>
            </dd>
          </div>
          <div>
            <dt :class="DT">Last copy</dt>
            <dd class="mt-0.5 grid">
              <template v-if="st.last_ok">
                <span :title="new Date(st.last_ok.end).toLocaleString()">{{ ago(unix(st.last_ok.end)) }}</span>
                <span :class="SUB">
                  {{ (st.last_ok.files_new + st.last_ok.files_changed).toLocaleString() }} {{ st.last_ok.files_new + st.last_ok.files_changed === 1 ? 'file' : 'files' }} new or changed, {{ bytes(st.last_ok.data_added) }} sent,
                  {{ bytes(st.last_ok.bytes) }} in {{ st.last_ok.files.toLocaleString() }} files, took
                  {{ duration(unix(st.last_ok.end) - unix(st.last_ok.start) || 1) }}
                </span>
              </template>
              <span v-else class="text-muted-foreground">None yet, set up {{ ago(unix(st.config.created)) }}</span>
            </dd>
          </div>
        </dl>

        <div v-if="st.running" class="grid gap-1">
          <MeterBar :value="st.progress?.progress?.percent ?? 0" :full="101" label="Off-site copy">{{ phaseText }}</MeterBar>
          <span v-if="st.progress?.progress?.current_files?.length" class="font-mono text-xs break-all text-muted-foreground">{{
            st.progress.progress.current_files[0]
          }}</span>
        </div>
        <p v-else-if="st.last?.stopped" class="text-sm text-warn">The last copy was stopped {{ ago(unix(st.last.end)) }}; the next one goes on where it got to.</p>
        <p v-else-if="st.last?.error" :class="['text-sm', st.last.ok ? 'text-warn' : 'text-bad']">
          {{ st.last.ok ? 'Last copy: ' : 'The last copy failed: ' }}{{ st.last.error }}
        </p>
        <p v-if="st.host_keys?.length" class="text-sm text-muted-foreground">
          Server key, as first seen: <span class="font-mono break-all">{{ st.host_keys.join(', ') }}</span>
        </p>
      </template>
    </CardContent>
  </Card>

  <EditDialog v-if="form && st" title="Set up the off-site copy" subtitle="Encrypted with restic, from a snapshot of each dataset" @close="form = null">
    <form class="p-5" @submit.prevent="setup">
      <HelpForm>
        <HelpSection title="Where">
          <fieldset>
            <legend class="mb-2 text-sm font-medium">The copy goes to</legend>
            <RadioGroup v-model="form.kind" class="gap-2.5">
              <label class="flex items-center gap-2 text-sm"><RadioGroupItem value="sftp" :disabled="!st.ssh" /> An SFTP server</label>
              <label class="flex items-center gap-2 text-sm"><RadioGroupItem value="account" :disabled="!st.accounts.length" /> A cloud account</label>
            </RadioGroup>
          </fieldset>
          <template v-if="form.kind === 'sftp'">
            <FormField label="Server">
              <Input v-model.trim="form.host" class="font-mono" required placeholder="u123456.your-storagebox.de" spellcheck="false" />
            </FormField>
            <div class="flex flex-wrap items-end gap-3">
              <FormField label="Port">
                <Input v-model.number="form.port" type="number" min="1" max="65535" required />
              </FormField>
              <FormField label="User">
                <Input v-model.trim="form.user" class="font-mono" required placeholder="u123456" spellcheck="false" />
              </FormField>
            </div>
          </template>
          <FormField v-else label="Account">
            <NativeSelect v-model="form.account" required>
              <option v-for="a in st.accounts" :key="a" :value="a">{{ a }}</option>
            </NativeSelect>
          </FormField>
          <FormField label="Folder">
            <Input v-model.trim="form.path" class="font-mono" required pattern="[A-Za-z0-9._/~\-]+" spellcheck="false" />
          </FormField>
          <template #help>
            <p v-if="form.kind === 'sftp'">
              Any server you can reach with SSH: a Hetzner Storage Box (port 23), a NAS at a friend's, a small VPS. The folder
              is relative to the account's home folder unless it starts with a slash.
            </p>
            <p v-else>
              One of the accounts under Cloud, Sync: Google Drive, Dropbox or OneDrive. restic stores the copy there as
              encrypted pieces in the folder; the provider cannot read it. Large first copies to these services are slow.
            </p>
            <p v-if="!st.accounts.length" class="text-muted-foreground">Add a cloud account under Cloud, Sync to use one.</p>
          </template>
        </HelpSection>

        <HelpSection v-if="form.kind === 'sftp'" title="Key">
          <template v-if="st.public_key">
            <FormField label="The NAS's key">
              <Textarea class="font-mono" rows="3" readonly :model-value="st.public_key" />
            </FormField>
            <div class="flex flex-wrap items-end gap-3">
              <Button variant="outline" size="sm" type="button" @click="copy(st.public_key)">Copy</Button>
            </div>
          </template>
          <div v-else class="flex flex-wrap items-end gap-3">
            <Button variant="outline" type="button" :disabled="busy === 'key'" @click="makeKey">{{ busy === 'key' ? 'Making…' : "Make the NAS's key" }}</Button>
          </div>
          <template #help>
            <p>
              The NAS logs in with an SSH key of its own, never a password. Add this key to the account on the server, in
              <span class="font-mono">~/.ssh/authorized_keys</span>. For a Hetzner Storage Box, on a computer that can log in to it:
            </p>
            <LogView>echo '&lt;the key&gt;' | ssh -p23 u123456@u123456.your-storagebox.de install-ssh-key</LogView>
            <p>byonas trusts the server's own key as it first sees it, and refuses to go on if it ever changes.</p>
          </template>
        </HelpSection>

        <HelpSection title="Password">
          <fieldset>
            <legend class="mb-2 text-sm font-medium">The copy's password</legend>
            <RadioGroup :model-value="form.existing ? 'old' : 'new'" class="gap-2.5" @update:model-value="form.existing = $event === 'old'">
              <label class="flex items-center gap-2 text-sm"><RadioGroupItem value="new" /> A new copy: byonas makes the password</label>
              <label class="flex items-center gap-2 text-sm"><RadioGroupItem value="old" /> Go on with a copy made before</label>
            </RadioGroup>
          </fieldset>
          <FormField v-if="form.existing" label="Its password, from the recovery sheet">
            <Input v-model="form.password" type="password" class="font-mono" required autocomplete="off" />
          </FormField>
          <template #help>
            <p>
              The copy is encrypted with this password. byonas keeps it on the NAS to make the copies, and gives it to you on
              the recovery sheet: if the NAS is lost, the sheet is how you get the files back.
            </p>
            <p>A new NAS, or byonas installed again? Choose the place you used before and give the password from its sheet.</p>
          </template>
        </HelpSection>

        <HelpSection title="What">
          <fieldset class="grid gap-2.5">
            <legend class="mb-2 text-sm font-medium">Datasets</legend>
            <label v-for="d in st.datasets" :key="d.name" class="flex items-center gap-2 text-sm">
              <ListCheck v-model="form.datasets" :value="d.name" :disabled="!d.mounted" />
              <span class="font-mono break-all">{{ d.name }}</span> <span class="text-muted-foreground">{{ bytes(d.used) }}</span>
            </label>
          </fieldset>
          <p class="text-sm text-muted-foreground">{{ form.datasets.length ? `${bytes(chosenSize(form.datasets))} chosen` : 'Choose at least one.' }}</p>
          <template #help>
            <p>
              Each run takes a snapshot of these datasets at the same moment and copies the snapshot, so files that change
              during the copy do not end up half old, half new. A dataset inside another one is copied only when it is
              ticked too.
            </p>
            <p>The first copy sends everything and can take days; after that only what changed goes.</p>
          </template>
        </HelpSection>

        <HelpSection title="When">
          <FormField label="Every day at">
            <Input v-model="form.at" type="time" required />
          </FormField>
          <template #help>
            <p>A night time keeps the network free during the day. A copy missed while the NAS was off runs at the next start.</p>
          </template>
        </HelpSection>

        <LogView v-if="form.error" class="text-bad">{{ form.error }}</LogView>
        <div class="flex flex-wrap items-end gap-3">
          <Button type="submit" :disabled="busy === 'setup' || !form.datasets.length || (form.kind === 'sftp' && !st.public_key)">
            {{ busy === 'setup' ? 'Connecting…' : 'Set up' }}
          </Button>
          <Button variant="ghost" type="button" @click="form = null">Cancel</Button>
        </div>
      </HelpForm>
    </form>
  </EditDialog>

  <EditDialog v-if="changing && st" title="Change the off-site copy" subtitle="What is copied, and when" @close="changing = null">
    <form class="grid gap-4 p-5" @submit.prevent="change">
      <fieldset class="grid gap-2.5">
        <legend class="mb-2 text-sm font-medium">Datasets</legend>
        <label v-for="d in st.datasets" :key="d.name" class="flex items-center gap-2 text-sm">
          <ListCheck v-model="changing.datasets" :value="d.name" :disabled="!d.mounted" />
          <span class="font-mono break-all">{{ d.name }}</span> <span class="text-muted-foreground">{{ bytes(d.used) }}</span>
        </label>
      </fieldset>
      <FormField label="Every day at">
        <Input v-model="changing.at" type="time" required />
      </FormField>
      <p class="text-sm text-muted-foreground">To copy to another place, remove the off-site copy and set it up again.</p>
      <LogView v-if="changing.error" class="text-bad">{{ changing.error }}</LogView>
      <div class="flex flex-wrap items-end gap-3">
        <Button type="submit" :disabled="busy === 'change' || !changing.datasets.length">{{ busy === 'change' ? 'Saving…' : 'Save' }}</Button>
        <Button variant="ghost" type="button" @click="changing = null">Cancel</Button>
      </div>
    </form>
  </EditDialog>

  <EditDialog v-if="removing" title="Remove the off-site copy?" subtitle="byonas stops making copies" @close="removing = null">
    <div class="grid gap-4 p-5">
      <p>
        The copies stay where they are; byonas stops making new ones and forgets the password. Download the recovery sheet
        first if you may want those copies again.
      </p>
      <LogView v-if="removing.error" class="text-bad">{{ removing.error }}</LogView>
      <div class="flex flex-wrap items-end gap-3">
        <Button variant="ghost" type="button" @click="downloadSheet">Recovery sheet</Button>
        <Button variant="destructive" type="button" :disabled="busy === 'remove'" @click="remove">{{ busy === 'remove' ? 'Removing…' : 'Remove' }}</Button>
        <Button variant="ghost" type="button" @click="removing = null">Cancel</Button>
      </div>
    </div>
  </EditDialog>
</template>
