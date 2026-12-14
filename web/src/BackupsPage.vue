<script setup lang="ts">
import { computed, ref } from 'vue'
import {
  addBackupMachine,
  createPairing,
  getBackup,
  getDatasets,
  removeBackupMachine,
  runBackupNow,
  setBackupSettings,
  setupBackup,
  stopBackup,
  Unauthorized,
  type AgentInfo,
  type AgentProgress,
  type BackupAdded,
  type BackupMachine,
  type BackupStatus,
  type Pairing,
  type RestoreRun,
} from './api'
import EditDialog from './EditDialog.vue'
import FolderPicker from './FolderPicker.vue'
import HelpForm from './HelpForm.vue'
import HelpSection from './HelpSection.vue'
import Icon from './Icon.vue'
import InstallButton from './InstallButton.vue'
import OffsiteCard from './OffsiteCard.vue'
import RestoreDialog from './RestoreDialog.vue'
import { ago, bytes, duration } from './format'
import { useLive } from './live'

// Backups of the other machines in the house: restic's REST server on the
// NAS, one account and one repository per machine. The machines can add
// backups but not remove them; byonas keeps its own key to every repository
// and runs the retention once a day.

const emit = defineEmits<{ unauthorized: [] }>()

const status = ref<BackupStatus | null>(null)
const error = ref('')
const busy = ref('')
const folders = ref<string[]>([])

const dir = ref('')
const setupError = ref('')
const adding = ref<{ name: string; how: 'agent' | 'manual'; error: string } | null>(null)
const added = ref<BackupAdded | null>(null)
const pairing = ref<Pairing | null>(null)
const arch = ref('amd64')
// The settings form: folders and excludes one per line.
const editing = ref<{ name: string; paths: string; excludes: string; every: number; limit: number; tree: boolean; error: string } | null>(null)
const removing = ref<{ machine: BackupMachine; data: boolean; error: string } | null>(null)
// The machine whose backups are open to get files back from.
const restoreFrom = ref<string | null>(null)

function fail(e: unknown) {
  if (e instanceof Unauthorized) emit('unauthorized')
  else error.value = (e as Error).message
}

async function load() {
  try {
    status.value = await getBackup()
    error.value = ''
    if (status.value.installed && !status.value.dir && !folders.value.length) loadFolders()
  } catch (e) {
    fail(e)
  }
}

async function loadFolders() {
  try {
    folders.value = (await getDatasets())
      .filter((d) => d.type === 'filesystem' && d.mounted && d.mountpoint?.startsWith('/'))
      .map((d) => d.mountpoint!)
  } catch {
    // no ZFS: the folder is typed in
  }
}

async function setup() {
  setupError.value = ''
  busy.value = 'setup'
  try {
    await setupBackup(dir.value)
    await load()
  } catch (e) {
    if (e instanceof Unauthorized) emit('unauthorized')
    else setupError.value = (e as Error).message
  } finally {
    busy.value = ''
  }
}

async function add() {
  const a = adding.value!
  a.error = ''
  busy.value = 'add'
  try {
    if (a.how === 'agent') pairing.value = await createPairing(a.name)
    else added.value = await addBackupMachine(a.name)
    adding.value = null
    await load()
  } catch (e) {
    if (e instanceof Unauthorized) emit('unauthorized')
    else a.error = (e as Error).message
  } finally {
    busy.value = ''
  }
}

async function remove() {
  const r = removing.value!
  r.error = ''
  busy.value = 'remove'
  try {
    await removeBackupMachine(r.machine.name, r.data)
    removing.value = null
    await load()
  } catch (e) {
    if (e instanceof Unauthorized) emit('unauthorized')
    else r.error = (e as Error).message
  } finally {
    busy.value = ''
  }
}

const host = window.location.hostname

const agent = (name: string): AgentInfo | undefined => status.value?.agents[name]

// canBrowse: the agent lists its folders, and is there to do it.
function canBrowse(name: string): boolean {
  const a = agent(name)
  return !!a?.features.includes('browse') && !!a.seen && Date.now() - Date.parse(a.seen) < 60_000
}

function startSettings(name: string) {
  const s = agent(name)!.settings
  editing.value = {
    name,
    paths: s.paths.join('\n'),
    excludes: s.excludes.join('\n'),
    every: s.every_hours,
    limit: s.limit_upload_kib,
    tree: canBrowse(name),
    error: '',
  }
}

const lines = (t: string) => t.split('\n').map((l) => l.trim()).filter(Boolean)

// The tree works on lists; the form keeps text, one per line.
const pathList = computed({
  get: () => lines(editing.value?.paths ?? ''),
  set: (v: string[]) => (editing.value!.paths = v.join('\n')),
})
const excludeList = computed({
  get: () => lines(editing.value?.excludes ?? ''),
  set: (v: string[]) => (editing.value!.excludes = v.join('\n')),
})

async function stop(name: string) {
  busy.value = name
  try {
    await stopBackup(name)
    await load()
  } catch (e) {
    fail(e)
  } finally {
    busy.value = ''
  }
}

async function saveSettings() {
  const e = editing.value!
  e.error = ''
  busy.value = 'settings'
  try {
    await setBackupSettings(e.name, { paths: lines(e.paths), excludes: lines(e.excludes), every_hours: e.every, limit_upload_kib: e.limit })
    editing.value = null
    await load()
  } catch (err) {
    if (err instanceof Unauthorized) emit('unauthorized')
    else e.error = (err as Error).message
  } finally {
    busy.value = ''
  }
}

async function backupNow(name: string) {
  busy.value = name
  try {
    await runBackupNow(name)
    await load()
  } catch (e) {
    fail(e)
  } finally {
    busy.value = ''
  }
}

// agentState says whether the agent is there: it checks in every minute.
function agentState(a: AgentInfo): { text: string; cls: string } {
  if (a.running && a.stopping) return { text: 'Stopping the backup…', cls: 'warn-text' }
  if (a.running) return { text: `Backing up for ${duration(Math.max(60, Date.now() / 1000 - unix(a.running)))}`, cls: 'ok' }
  if (a.run_now) return { text: 'Backs up at its next check-in', cls: 'muted' }
  if (!a.seen) return { text: 'Agent not seen since byonas restarted', cls: 'muted' }
  if (Date.now() - Date.parse(a.seen) < 3 * 60_000) return { text: 'Agent online', cls: 'muted' }
  return { text: `Agent last seen ${ago(unix(a.seen))}`, cls: 'warn-text' }
}

// progressText is restic's progress in words: while it still scans, the
// totals grow, and there is no time left to tell yet.
function progressText(p: AgentProgress): string {
  const done = `${Math.floor(p.percent)}%, ${bytes(p.bytes_done)} of ${bytes(p.total_bytes)}, ${p.files_done.toLocaleString()} of ${p.total_files.toLocaleString()} files`
  const left = p.seconds_remaining ? `, about ${duration(Math.max(60, p.seconds_remaining))} left` : ''
  const errs = p.error_count ? `, ${p.error_count} unreadable` : ''
  return done + left + errs
}

const anyRunning = computed(() =>
  Object.values(status.value?.agents ?? {}).some((a) => a.running || a.run_now || a.restore_pending || (a.restore && !a.restore.end)),
)

// A restore that ended shows for a day.
const recentRestore = (r?: RestoreRun) => !!r?.end && Date.now() - Date.parse(r.end) < 24 * 3600_000

function restoreText(r: RestoreRun): string {
  const p = r.progress
  if (!p || !p.total_bytes) return `Restoring ${r.path} into ${r.target}…`
  return `Restoring ${r.path} into ${r.target}: ${Math.floor(p.percent)}%, ${bytes(p.bytes_done)} of ${bytes(p.total_bytes)}`
}

// The commands that fetch, check and install the agent on a Linux machine.
const installCommands = computed(() => {
  const p = pairing.value
  if (!p) return ''
  const d = p.downloads.find((x) => x.os === 'linux' && x.arch === arch.value)
  if (!d) return ''
  const insecure = p.fingerprint ? 'k' : ''
  const pin = p.fingerprint ? ` -fingerprint ${p.fingerprint}` : ''
  return [
    'sudo apt install restic',
    `curl -fsS${insecure} ${p.url}/agent/${d.file} -o byonas-agent`,
    `echo "${d.sha256}  byonas-agent" | sha256sum -c`,
    'chmod +x byonas-agent',
    `sudo ./byonas-agent install -url ${p.url} -code ${p.code}${pin}`,
  ].join('\n')
})

// What a machine needs, as restic's own environment variables.
const settings = computed(() => {
  const a = added.value
  if (!a) return ''
  const lines = [
    `export RESTIC_REPOSITORY='rest:https://${a.user}:${a.password}@${host}:${a.port}${a.path}'`,
    `export RESTIC_PASSWORD='${a.repo_password}'`,
  ]
  if (a.certificate) lines.push(`export RESTIC_CACERT="$HOME/.config/byonas-${host}.pem"`)
  return lines.join('\n')
})

// downloadCert saves the NAS's self-signed certificate, for RESTIC_CACERT.
function downloadCert() {
  const a = document.createElement('a')
  a.href = URL.createObjectURL(new Blob([added.value!.certificate!], { type: 'application/x-pem-file' }))
  a.download = `byonas-${host}.pem`
  a.click()
  URL.revokeObjectURL(a.href)
}

async function copy(text: string) {
  await navigator.clipboard.writeText(text)
}

function badge(m: BackupMachine): { text: string; cls: string } {
  if (!m.last && agent(m.name)?.running) return { text: 'First backup', cls: 'info' }
  const none = m.sent ? 'Not finished yet' : 'No backup yet'
  switch (m.state) {
    case 'ok':
      return { text: 'Up to date', cls: 'ok' }
    case 'late':
      return { text: m.last ? 'Late' : none, cls: 'warn' }
    case 'overdue':
      return { text: m.last ? 'Overdue' : none, cls: 'bad' }
    default:
      return { text: 'Cannot read', cls: 'bad' }
  }
}

const unix = (t: string) => Date.parse(t) / 1000

// clean drops terminal codes an older agent passed on from restic.
// eslint-disable-next-line no-control-regex
const clean = (t: string) => t.replace(/\x1b\[[0-9;?]*[A-Za-z]/g, '').replace(/^\[[0-9;]*K/, '').trim()

const plural = (n: number, word: string) => `${n} ${word}${n === 1 ? '' : 's'}`

// Faster while a backup runs, so its progress moves.
useLive(load, () => (anyRunning.value ? 5_000 : 30_000))
</script>

<template>
  <header class="page__head">
    <div>
      <h1>Backups</h1>
      <p>
        The other machines in the house back up to the NAS: laptops, desktops, a work PC. Each machine gets its own account
        and repository. It can add backups but never remove or change them, so a machine that is hacked or hit by
        ransomware cannot take its backups with it. byonas keeps a key of its own to every repository: it shows how each
        machine is doing, mails when one stops backing up, and removes old backups once a day. Further down, the NAS itself
        gets a copy somewhere else.
      </p>
    </div>
  </header>

  <p v-if="error" class="error" role="alert">{{ error }}</p>

  <div v-if="status && !status.installed" class="callout callout--warn">
    <p>restic's REST server is not installed. Debian has it: restic-rest-server, with restic itself for the retention.</p>
    <InstallButton name="restic-rest-server" @done="load">restic-rest-server restic</InstallButton>
  </div>

  <section v-else-if="status && !status.dir" class="card">
    <header class="card__head">
      <div>
        <h2>Set up backups</h2>
        <p class="muted small">Pick where the backups go. byonas writes /etc/default/restic-rest-server and starts the server.</p>
      </div>
    </header>
    <form class="stack" @submit.prevent="setup">
      <label class="field">
        Folder for the backups
        <input v-model.trim="dir" class="mono" list="backup-folders" required pattern="/.+" placeholder="for example: /tank/backups" spellcheck="false" />
      </label>
      <datalist id="backup-folders">
        <option v-for="f in folders" :key="f" :value="f" />
      </datalist>
      <p class="muted small">
        A dataset of its own is best: give it a quota so backups cannot fill the pool, and snapshots on top for extra
        safety. Create it on the Storage page first. Not under /home, /etc or /tmp: the server's systemd unit keeps it out
        of those.
      </p>
      <pre v-if="setupError" class="error console">{{ setupError }}</pre>
      <div class="form-row">
        <button type="submit" class="primary" :disabled="busy === 'setup'">{{ busy === 'setup' ? 'Setting up…' : 'Set up' }}</button>
      </div>
    </form>
  </section>

  <template v-else-if="status">
    <p v-if="!status.byonas" class="callout callout--warn">
      restic-rest-server was set up by hand (/etc/default/restic-rest-server): byonas shows the machines but leaves its
      settings alone, and cannot add machines.
    </p>
    <p v-else-if="!status.running" class="callout callout--warn">
      restic-rest-server is not running, so no machine can back up. See System &gt; Services for its log.
    </p>

    <section class="card">
      <header class="card__head">
        <div>
          <h2>Machines</h2>
          <p class="muted small">
            In <span class="mono">{{ status.dir }}</span>, served at
            <span class="mono">https://{{ host }}:{{ status.port }}</span>.
            byonas keeps {{ status.retention }}.
          </p>
        </div>
        <div class="actions">
          <button type="button" :disabled="!status.byonas || !!busy" @click="adding = { name: '', how: 'agent', error: '' }"><Icon name="plus" />Add machine</button>
        </div>
      </header>
      <div v-if="status.machines.length" class="table-wrap">
        <table class="machines">
          <thead>
            <tr>
              <th scope="col">Machine</th>
              <th scope="col">Last backup</th>
              <th scope="col">Status</th>
              <th scope="col">Size</th>
              <th scope="col"><span class="sr-only">Actions</span></th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="m in status.machines" :key="m.name">
              <th scope="row">
                {{ m.name }}
                <span v-if="!m.access" class="sub">No account: its backups stay, it cannot add new ones.</span>
                <span v-if="agent(m.name)" :class="['sub', agentState(agent(m.name)!).cls]">{{ agentState(agent(m.name)!).text }}</span>
                <span v-if="agent(m.name)" class="sub" :title="agent(m.name)!.settings.paths.join('\n')">
                  {{ plural(agent(m.name)!.settings.paths.length, 'folder') }}, every {{ agent(m.name)!.settings.every_hours }} h
                </span>
              </th>
              <td>
                <template v-if="m.last">
                  <span :title="new Date(m.last.time).toLocaleString()">{{ ago(unix(m.last.time)) }}</span>
                  <span v-if="m.last.summary" class="sub">
                    {{ m.last.summary.files_new + m.last.summary.files_changed }} files new or changed,
                    {{ bytes(m.last.summary.data_added) }} added<template v-if="m.last.duration">, took {{ duration(m.last.duration) }}</template>
                  </span>
                  <span class="sub">{{ m.snapshots }} backups kept</span>
                </template>
                <div v-if="agent(m.name)?.progress" class="meter backup-progress">
                  <div class="bar" role="progressbar" :aria-valuenow="Math.round(agent(m.name)!.progress!.percent)" aria-valuemin="0" aria-valuemax="100" :aria-label="`Backup of ${m.name}`">
                    <div class="bar__fill" :style="{ width: `${agent(m.name)!.progress!.percent}%` }" />
                  </div>
                  <span class="bar__text">{{ progressText(agent(m.name)!.progress!) }}</span>
                  <span v-if="agent(m.name)!.progress!.current_files?.length" class="sub mono" :title="agent(m.name)!.progress!.current_files!.join('\n')">
                    {{ agent(m.name)!.progress!.current_files![0] }}
                  </span>
                </div>
                <template v-if="!agent(m.name)?.running">
                  <span v-if="agent(m.name)?.last?.stopped" class="sub warn-text">
                    Last backup stopped {{ ago(unix(agent(m.name)!.last!.end)) }}; the next starts on schedule, or with Back up now
                  </span>
                  <span v-else-if="agent(m.name)?.last?.error" :class="['sub', agent(m.name)!.last!.ok ? 'warn-text' : 'bad-text']">
                    {{ agent(m.name)!.last!.ok ? '' : 'Last try failed: ' }}{{ clean(agent(m.name)!.last!.error!) }}
                  </span>
                  <span v-else-if="m.error" class="sub bad-text">{{ m.error }}</span>
                  <span v-else-if="!m.last && m.sent" class="sub">The first backup did not finish: {{ bytes(m.sent) }} sent so far, the next one goes on from there.</span>
                  <span v-else-if="!m.last" class="muted">Added {{ ago(unix(m.created)) }}, nothing yet</span>
                </template>
                <template v-if="agent(m.name)?.restore_pending">
                  <span class="sub">Restore of <span class="mono">{{ agent(m.name)!.restore_pending!.path }}</span> waits for the agent</span>
                </template>
                <div v-else-if="agent(m.name)?.restore && !agent(m.name)!.restore!.end" class="meter backup-progress">
                  <div class="bar" role="progressbar" :aria-valuenow="Math.round(agent(m.name)!.restore!.progress?.percent ?? 0)" aria-valuemin="0" aria-valuemax="100" :aria-label="`Restore on ${m.name}`">
                    <div class="bar__fill" :style="{ width: `${agent(m.name)!.restore!.progress?.percent ?? 0}%` }" />
                  </div>
                  <span class="bar__text">{{ restoreText(agent(m.name)!.restore!) }}</span>
                </div>
                <template v-else-if="recentRestore(agent(m.name)?.restore)">
                  <span v-if="agent(m.name)!.restore!.ok" class="sub">
                    Restored <span class="mono">{{ agent(m.name)!.restore!.path }}</span> into
                    <span class="mono">{{ agent(m.name)!.restore!.target }}</span> {{ ago(unix(agent(m.name)!.restore!.end!)) }}:
                    {{ plural(agent(m.name)!.restore!.files, 'file') }}, {{ bytes(agent(m.name)!.restore!.bytes) }}
                  </span>
                  <span v-else class="sub bad-text">
                    Restore of <span class="mono">{{ agent(m.name)!.restore!.path }}</span> failed: {{ clean(agent(m.name)!.restore!.error ?? '') }}
                  </span>
                </template>
              </td>
              <td>
                <span :class="['badge', badge(m).cls]">{{ badge(m).text }}</span>
              </td>
              <td class="nowrap">{{ m.size ? bytes(m.size) : '' }}</td>
              <td class="row-actions nowrap">
                <template v-if="agent(m.name)">
                  <button
                    v-if="agent(m.name)!.running && agent(m.name)!.features.includes('stop')"
                    type="button"
                    class="ghost compact"
                    :disabled="!!busy || agent(m.name)!.stopping"
                    @click="stop(m.name)"
                  >
                    {{ agent(m.name)!.stopping ? 'Stopping…' : 'Stop' }}
                  </button>
                  <button v-else type="button" class="ghost compact" :disabled="!!busy || !!agent(m.name)!.running" @click="backupNow(m.name)">Back up now</button>
                  <button type="button" class="ghost compact" :disabled="!!busy" @click="startSettings(m.name)">Settings</button>
                </template>
                <button v-if="m.snapshots" type="button" class="ghost compact" :disabled="!!busy" @click="restoreFrom = m.name">Restore</button>
                <button type="button" class="ghost compact" :disabled="!status.byonas || !!busy" @click="removing = { machine: m, data: false, error: '' }">Remove</button>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
      <p v-else class="empty">No machine backs up to the NAS yet: Add machine makes an account and a repository for one.</p>
      <p v-for="p in status.pairings" :key="p.code" class="muted small">
        Waiting for {{ p.name }} to pair: code <span class="mono">{{ p.code }}</span>, valid until {{ new Date(p.expires).toLocaleTimeString() }}.
      </p>
    </section>
  </template>

  <OffsiteCard @unauthorized="emit('unauthorized')" />

  <EditDialog v-if="adding" title="Add machine" subtitle="An account and a repository on the NAS" @close="adding = null">
    <form class="modal__body" @submit.prevent="add">
      <HelpForm>
        <template #intro>
          <p>byonas makes an account for the machine and a repository for its backups, and shows the passwords once.</p>
        </template>
        <HelpSection title="Name">
          <label class="field">
            Name
            <input v-model.trim="adding.name" class="mono" required pattern="[a-z0-9][a-z0-9\-]{0,31}" placeholder="for example: laptop-guido" spellcheck="false" />
          </label>
          <template #help>
            <p>Lowercase letters, digits and dashes. The machine's own host name is a good choice.</p>
          </template>
        </HelpSection>
        <HelpSection title="How">
          <fieldset class="field">
            <legend>How it backs up</legend>
            <label class="check"><input v-model="adding.how" type="radio" value="agent" /> With the byonas agent</label>
            <label class="check"><input v-model="adding.how" type="radio" value="manual" /> By hand, with restic</label>
          </fieldset>
          <template #help>
            <p v-if="adding.how === 'agent'">
              The agent runs on the machine as a service: byonas tells it what to back up and when, and shows how it goes. You
              get a code and the commands to install it. Linux for now; Windows and macOS follow.
            </p>
            <p v-else>byonas shows the repository and passwords once; you run restic on the machine yourself.</p>
          </template>
        </HelpSection>
        <pre v-if="adding.error" class="error console">{{ adding.error }}</pre>
        <div class="form-row">
          <button type="submit" class="primary" :disabled="busy === 'add'">{{ busy === 'add' ? 'Adding…' : adding.how === 'agent' ? 'Get a code' : 'Add' }}</button>
          <button type="button" class="ghost" @click="adding = null">Cancel</button>
        </div>
      </HelpForm>
    </form>
  </EditDialog>

  <EditDialog v-if="pairing" :title="`Pair ${pairing.name}`" :subtitle="`Code ${pairing.code}, valid until ${new Date(pairing.expires).toLocaleTimeString()}`" @close="pairing = null">
    <div class="modal__body stack">
      <p>On {{ pairing.name }}, a Linux machine, in a terminal:</p>
      <label class="field">
        Processor
        <select v-model="arch">
          <option value="amd64">Intel or AMD (x86-64)</option>
          <option value="arm64">ARM (64-bit, such as a Raspberry Pi 4 or 5)</option>
        </select>
      </label>
      <pre v-if="installCommands" class="console">{{ installCommands }}</pre>
      <p v-else class="callout callout--warn">This byonas has no agent for that processor.</p>
      <div class="form-row">
        <button type="button" class="compact" :disabled="!installCommands" @click="copy(installCommands)">Copy</button>
      </div>
      <p class="muted small">
        sha256sum checks that the download is the agent this NAS offers<template v-if="pairing.fingerprint">, and the agent
        pins the NAS's self-signed certificate by its fingerprint</template>. The agent pairs, installs itself as the service
        byonas-agent with low priority, and starts the first backup within a minute. The machine then shows up here.
      </p>
      <div class="form-row">
        <button type="button" class="primary" @click="pairing = null">Done</button>
      </div>
    </div>
  </EditDialog>

  <EditDialog v-if="editing" :title="`What ${editing.name} backs up`" subtitle="The agent gets this within a minute" @close="editing = null">
    <form class="modal__body" @submit.prevent="saveSettings">
      <HelpForm>
        <HelpSection title="Folders">
          <template v-if="editing.tree">
            <FolderPicker
              v-model:paths="pathList"
              v-model:excludes="excludeList"
              :machine="editing.name"
              :os="agent(editing.name)!.os"
              @unauthorized="emit('unauthorized')"
            />
            <p class="muted small">{{ pathList.length ? `Backed up: ${pathList.join(', ')}` : 'Nothing ticked yet: tick at least one folder.' }}</p>
            <div class="form-row">
              <button type="button" class="ghost compact" @click="editing.tree = false">Type the folders instead</button>
            </div>
          </template>
          <template v-else>
            <label class="field">
              Folders, one per line
              <textarea v-model="editing.paths" class="mono" rows="4" spellcheck="false" required />
            </label>
            <div v-if="canBrowse(editing.name)" class="form-row">
              <button type="button" class="ghost compact" @click="editing.tree = true">Pick from the folders of {{ editing.name }}</button>
            </div>
          </template>
          <template #help>
            <p v-if="editing.tree">
              The folders of {{ editing.name }} itself. Tick a folder to back it up with everything in it; untick a folder inside a
              ticked one to skip it. Greyed out: skipped by a name under Skip, such as node_modules.
            </p>
            <p v-else>Everything in these folders is backed up, with the folders inside them. /home holds every user's files on Linux, C:\Users on Windows, /Users on macOS.</p>
            <p v-if="!agent(editing.name)?.features.includes('browse')" class="muted">
              The agent on {{ editing.name }} is older than this byonas: with the new one (download it from this NAS and run
              <code>sudo ./byonas-agent install</code> on the machine) you tick the folders in a tree instead.
            </p>
          </template>
        </HelpSection>
        <HelpSection title="Skip">
          <label class="field">
            Skip, one per line
            <textarea v-model="editing.excludes" class="mono" rows="6" spellcheck="false" />
          </label>
          <template #help>
            <p>A folder you untick in the tree shows up here as its full path. restic's patterns: a name such as <code>node_modules</code> is skipped wherever it is; <code>*.iso</code> skips every ISO; a path starting with / is one folder.</p>
            <p class="muted">Always skipped as well: folders with a CACHEDIR.TAG (caches, cargo's target) and folders with a file named .nobackup.</p>
          </template>
        </HelpSection>
        <HelpSection title="When">
          <label class="field">
            Back up every (hours)
            <input v-model.number="editing.every" type="number" min="1" max="744" required />
          </label>
          <template #help>
            <p>A backup starts this long after the last good one, as soon as the machine is on and reaches the NAS. 24 is once a day. Only what changed is sent, so a backup after the first is quick.</p>
          </template>
        </HelpSection>
        <HelpSection title="Upload limit">
          <label class="field">
            Upload limit (KiB/s, 0 for none)
            <input v-model.number="editing.limit" type="number" min="0" required />
          </label>
          <template #help>
            <p>Caps what a backup sends, so it leaves room on the network. The agent already runs with the lowest priority for processor and disk, so the machine stays usable either way.</p>
          </template>
        </HelpSection>
        <pre v-if="editing.error" class="error console">{{ editing.error }}</pre>
        <div class="form-row">
          <button type="submit" class="primary" :disabled="busy === 'settings'">{{ busy === 'settings' ? 'Saving…' : 'Save' }}</button>
          <button type="button" class="ghost" @click="editing = null">Cancel</button>
        </div>
      </HelpForm>
    </form>
  </EditDialog>

  <EditDialog v-if="added" :title="`${added.name} added`" subtitle="byonas shows these passwords only now" @close="added = null">
    <div class="modal__body stack">
      <p>
        restic on the machine backs up with these settings. Keep them somewhere safe: the repository password is the only way
        into the backups, apart from byonas's own key.
      </p>
      <pre class="console">{{ settings }}</pre>
      <div class="form-row">
        <button type="button" class="compact" @click="copy(settings)">Copy</button>
        <button v-if="added.certificate" type="button" class="compact" @click="downloadCert"><Icon name="download" />Certificate</button>
      </div>
      <p v-if="added.certificate" class="muted small">
        The NAS has a self-signed certificate: save it as <span class="mono">~/.config/byonas-{{ host }}.pem</span>, so restic
        knows it talks to this NAS. SHA-256: <span class="mono">{{ added.fingerprint }}</span>
      </p>
      <p class="muted small">
        Then, on Linux or macOS: <code>restic backup ~</code>. A systemd timer or cron job with <code>nice -n 19 ionice -c3</code>
        in front keeps the machine usable while it runs.
      </p>
      <div class="form-row">
        <button type="button" class="primary" @click="added = null">Done</button>
      </div>
    </div>
  </EditDialog>

  <RestoreDialog
    v-if="restoreFrom"
    :machine="restoreFrom"
    :agent="agent(restoreFrom)"
    @close="restoreFrom = null"
    @started="restoreFrom = null; load()"
    @unauthorized="emit('unauthorized')"
  />

  <EditDialog v-if="removing" :title="`Remove ${removing.machine.name}`" @close="removing = null">
    <form class="modal__body stack" @submit.prevent="remove">
      <label class="check">
        <input v-model="removing.data" type="checkbox" />
        Also delete its backups ({{ bytes(removing.machine.size) }}, {{ removing.machine.snapshots }} backups)
      </label>
      <p class="muted small">
        Without this, only its account goes: the machine can no longer back up, and its backups stay until you remove them
        here.
      </p>
      <p v-if="removing.data" class="callout callout--warn">The backups of {{ removing.machine.name }} are deleted for good.</p>
      <pre v-if="removing.error" class="error console">{{ removing.error }}</pre>
      <div class="form-row">
        <button type="submit" :class="removing.data ? 'danger' : 'primary'" :disabled="busy === 'remove'">
          {{ busy === 'remove' ? 'Removing…' : removing.data ? 'Remove and delete backups' : 'Remove account' }}
        </button>
        <button type="button" class="ghost" @click="removing = null">Cancel</button>
      </div>
    </form>
  </EditDialog>
</template>

<style scoped>
/* A row has lines of different length in each cell: all start at the top. */
.machines td,
.machines th[scope='row'] {
  vertical-align: top;
}

.nowrap {
  white-space: nowrap;
}
</style>
