<script setup lang="ts">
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

const badge = computed(() => {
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
  <section v-if="st" class="card">
    <header class="card__head">
      <div>
        <h2>Off-site copy of this NAS</h2>
        <p class="muted small">
          Snapshots, and the backups of the other machines, are lost with the NAS: a fire, a theft, a pool that fails. byonas
          copies the datasets you choose, encrypted, to a place somewhere else, every day.
        </p>
      </div>
      <div v-if="st.config" class="actions">
        <button v-if="st.running" type="button" :disabled="!!busy" @click="act('stop')">{{ busy === 'stop' ? 'Stopping…' : 'Stop' }}</button>
        <button v-else type="button" :disabled="!!busy" @click="act('run')">Copy now</button>
        <button type="button" class="ghost" :disabled="!!busy" @click="changing = { datasets: [...st.config.datasets], at: st.config.at, error: '' }">Change</button>
        <button type="button" class="ghost" @click="downloadSheet">Recovery sheet</button>
        <button type="button" class="ghost" :disabled="!!busy" @click="removing = { error: '' }">Remove</button>
      </div>
    </header>

    <div class="card__body">
    <p v-if="error" class="error" role="alert">{{ error }}</p>

    <div v-if="!st.installed" class="callout callout--warn">
      <p>restic is not installed. Debian has it.</p>
      <InstallButton name="restic" @done="load">restic</InstallButton>
    </div>

    <template v-else-if="!st.config">
      <p>
        There is no off-site copy yet. It goes to an SFTP server (a Hetzner Storage Box, a NAS at a friend's, any server
        with SSH) or to a cloud account from the Cloud sync page.
      </p>
      <div class="form-row">
        <button type="button" class="primary" :disabled="!st.datasets.length" @click="startSetup">Set up</button>
      </div>
    </template>

    <template v-else>
      <div v-if="fresh" class="callout callout--warn">
        <p>
          Save the recovery sheet now, somewhere other than on the NAS: in a password manager, or printed. The copy is
          encrypted, and without its password nobody can read it, you included.
        </p>
        <div class="form-row">
          <button type="button" class="primary" @click="downloadSheet(); fresh = false">Download the recovery sheet</button>
        </div>
      </div>

      <dl class="offsite-facts">
        <div>
          <dt>Status</dt>
          <dd><span :class="['badge', badge.cls]">{{ badge.text }}</span></dd>
        </div>
        <div>
          <dt>Where</dt>
          <dd>{{ where }}</dd>
        </div>
        <div>
          <dt>What</dt>
          <dd>
            <span class="mono">{{ st.config.datasets.join(', ') }}</span>
            <span class="sub">{{ bytes(chosenSize(st.config.datasets)) }} on the NAS</span>
          </dd>
        </div>
        <div>
          <dt>When</dt>
          <dd>
            Every day at {{ st.config.at }}<template v-if="st.next">, next {{ new Date(st.next * 1000).toLocaleString() }}</template>
            <span class="sub">byonas keeps {{ keepText }}</span>
          </dd>
        </div>
        <div>
          <dt>Last copy</dt>
          <dd>
            <template v-if="st.last_ok">
              <span :title="new Date(st.last_ok.end).toLocaleString()">{{ ago(unix(st.last_ok.end)) }}</span>
              <span class="sub">
                {{ (st.last_ok.files_new + st.last_ok.files_changed).toLocaleString() }} files new or changed,
                {{ bytes(st.last_ok.data_added) }} sent, {{ bytes(st.last_ok.bytes) }} in {{ st.last_ok.files.toLocaleString() }} files,
                took {{ duration((unix(st.last_ok.end) - unix(st.last_ok.start)) || 1) }}
              </span>
            </template>
            <span v-else class="muted">None yet, set up {{ ago(unix(st.config.created)) }}</span>
          </dd>
        </div>
      </dl>

      <div v-if="st.running" class="meter backup-progress">
        <div class="bar" role="progressbar" :aria-valuenow="Math.round(st.progress?.progress?.percent ?? 0)" aria-valuemin="0" aria-valuemax="100" aria-label="Off-site copy">
          <div class="bar__fill" :style="{ width: `${st.progress?.progress?.percent ?? 0}%` }" />
        </div>
        <span class="bar__text">{{ phaseText }}</span>
        <span v-if="st.progress?.progress?.current_files?.length" class="sub mono">{{ st.progress.progress.current_files[0] }}</span>
      </div>
      <p v-else-if="st.last?.stopped" class="sub warn-text">The last copy was stopped {{ ago(unix(st.last.end)) }}; the next one goes on where it got to.</p>
      <p v-else-if="st.last?.error" :class="['sub', st.last.ok ? 'warn-text' : 'bad-text']">
        {{ st.last.ok ? 'Last copy: ' : 'The last copy failed: ' }}{{ st.last.error }}
      </p>
      <p v-if="st.host_keys?.length" class="muted small">
        Server key, as first seen: <span class="mono">{{ st.host_keys.join(', ') }}</span>
      </p>
    </template>
    </div>
  </section>

  <EditDialog v-if="form && st" title="Set up the off-site copy" subtitle="Encrypted with restic, from a snapshot of each dataset" @close="form = null">
    <form class="modal__body" @submit.prevent="setup">
      <HelpForm>
        <HelpSection title="Where">
          <fieldset class="field">
            <legend>The copy goes to</legend>
            <label class="check"><input v-model="form.kind" type="radio" value="sftp" :disabled="!st.ssh" /> An SFTP server</label>
            <label class="check"><input v-model="form.kind" type="radio" value="account" :disabled="!st.accounts.length" /> A cloud account</label>
          </fieldset>
          <template v-if="form.kind === 'sftp'">
            <label class="field">
              Server
              <input v-model.trim="form.host" class="mono" required placeholder="u123456.your-storagebox.de" spellcheck="false" />
            </label>
            <div class="form-row">
              <label class="field">
                Port
                <input v-model.number="form.port" type="number" min="1" max="65535" required />
              </label>
              <label class="field">
                User
                <input v-model.trim="form.user" class="mono" required placeholder="u123456" spellcheck="false" />
              </label>
            </div>
          </template>
          <label v-else class="field">
            Account
            <select v-model="form.account" required>
              <option v-for="a in st.accounts" :key="a" :value="a">{{ a }}</option>
            </select>
          </label>
          <label class="field">
            Folder
            <input v-model.trim="form.path" class="mono" required pattern="[A-Za-z0-9._/~\-]+" spellcheck="false" />
          </label>
          <template #help>
            <p v-if="form.kind === 'sftp'">
              Any server you can reach with SSH: a Hetzner Storage Box (port 23), a NAS at a friend's, a small VPS. The folder
              is relative to the account's home folder unless it starts with a slash.
            </p>
            <p v-else>
              One of the accounts on the Cloud sync page: Google Drive, Dropbox or OneDrive. restic stores the copy there as
              encrypted pieces in the folder; the provider cannot read it. Large first copies to these services are slow.
            </p>
            <p v-if="!st.accounts.length" class="muted">Add a cloud account on the Cloud sync page to use one.</p>
          </template>
        </HelpSection>

        <HelpSection v-if="form.kind === 'sftp'" title="Key">
          <template v-if="st.public_key">
            <label class="field">
              The NAS's key
              <textarea class="mono" rows="3" readonly :value="st.public_key" />
            </label>
            <div class="form-row">
              <button type="button" class="compact" @click="copy(st.public_key)">Copy</button>
            </div>
          </template>
          <div v-else class="form-row">
            <button type="button" :disabled="busy === 'key'" @click="makeKey">{{ busy === 'key' ? 'Making…' : "Make the NAS's key" }}</button>
          </div>
          <template #help>
            <p>
              The NAS logs in with an SSH key of its own, never a password. Add this key to the account on the server, in
              <span class="mono">~/.ssh/authorized_keys</span>. For a Hetzner Storage Box, on a computer that can log in to it:
            </p>
            <pre class="console">echo '&lt;the key&gt;' | ssh -p23 u123456@u123456.your-storagebox.de install-ssh-key</pre>
            <p>byonas trusts the server's own key as it first sees it, and refuses to go on if it ever changes.</p>
          </template>
        </HelpSection>

        <HelpSection title="Password">
          <fieldset class="field">
            <legend>The copy's password</legend>
            <label class="check"><input v-model="form.existing" type="radio" :value="false" /> A new copy: byonas makes the password</label>
            <label class="check"><input v-model="form.existing" type="radio" :value="true" /> Go on with a copy made before</label>
          </fieldset>
          <label v-if="form.existing" class="field">
            Its password, from the recovery sheet
            <input v-model="form.password" type="password" class="mono" required autocomplete="off" />
          </label>
          <template #help>
            <p>
              The copy is encrypted with this password. byonas keeps it on the NAS to make the copies, and gives it to you on
              the recovery sheet: if the NAS is lost, the sheet is how you get the files back.
            </p>
            <p>A new NAS, or byonas installed again? Choose the place you used before and give the password from its sheet.</p>
          </template>
        </HelpSection>

        <HelpSection title="What">
          <fieldset class="field">
            <legend>Datasets</legend>
            <label v-for="d in st.datasets" :key="d.name" class="check">
              <input v-model="form.datasets" type="checkbox" :value="d.name" :disabled="!d.mounted" />
              <span class="mono">{{ d.name }}</span> <span class="muted">{{ bytes(d.used) }}</span>
            </label>
          </fieldset>
          <p class="muted small">{{ form.datasets.length ? `${bytes(chosenSize(form.datasets))} chosen` : 'Choose at least one.' }}</p>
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
          <label class="field">
            Every day at
            <input v-model="form.at" type="time" required />
          </label>
          <template #help>
            <p>A night time keeps the network free during the day. A copy missed while the NAS was off runs at the next start.</p>
          </template>
        </HelpSection>

        <pre v-if="form.error" class="error console">{{ form.error }}</pre>
        <div class="form-row">
          <button type="submit" class="primary" :disabled="busy === 'setup' || !form.datasets.length || (form.kind === 'sftp' && !st.public_key)">
            {{ busy === 'setup' ? 'Connecting…' : 'Set up' }}
          </button>
          <button type="button" class="ghost" @click="form = null">Cancel</button>
        </div>
      </HelpForm>
    </form>
  </EditDialog>

  <EditDialog v-if="changing && st" title="Change the off-site copy" subtitle="What is copied, and when" @close="changing = null">
    <form class="modal__body stack" @submit.prevent="change">
      <fieldset class="field">
        <legend>Datasets</legend>
        <label v-for="d in st.datasets" :key="d.name" class="check">
          <input v-model="changing.datasets" type="checkbox" :value="d.name" :disabled="!d.mounted" />
          <span class="mono">{{ d.name }}</span> <span class="muted">{{ bytes(d.used) }}</span>
        </label>
      </fieldset>
      <label class="field">
        Every day at
        <input v-model="changing.at" type="time" required />
      </label>
      <p class="muted small">To copy to another place, remove the off-site copy and set it up again.</p>
      <pre v-if="changing.error" class="error console">{{ changing.error }}</pre>
      <div class="form-row">
        <button type="submit" class="primary" :disabled="busy === 'change' || !changing.datasets.length">{{ busy === 'change' ? 'Saving…' : 'Save' }}</button>
        <button type="button" class="ghost" @click="changing = null">Cancel</button>
      </div>
    </form>
  </EditDialog>

  <EditDialog v-if="removing" title="Remove the off-site copy?" subtitle="byonas stops making copies" @close="removing = null">
    <div class="modal__body stack">
      <p>
        The copies stay where they are; byonas stops making new ones and forgets the password. Download the recovery sheet
        first if you may want those copies again.
      </p>
      <pre v-if="removing.error" class="error console">{{ removing.error }}</pre>
      <div class="form-row">
        <button type="button" class="ghost" @click="downloadSheet">Recovery sheet</button>
        <button type="button" class="danger" :disabled="busy === 'remove'" @click="remove">{{ busy === 'remove' ? 'Removing…' : 'Remove' }}</button>
        <button type="button" class="ghost" @click="removing = null">Cancel</button>
      </div>
    </div>
  </EditDialog>
</template>

<style scoped>
.offsite-facts {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(14rem, 1fr));
  gap: 0.75rem 1.5rem;
  margin: 0 0 1rem;
}
.offsite-facts dt {
  color: var(--muted);
  font-size: 0.85rem;
}
.offsite-facts dd {
  margin: 0.15rem 0 0;
}
.offsite-facts .sub {
  display: block;
}
</style>
