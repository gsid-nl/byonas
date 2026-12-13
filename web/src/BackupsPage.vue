<script setup lang="ts">
import { computed, ref } from 'vue'
import {
  addBackupMachine,
  getBackup,
  getDatasets,
  removeBackupMachine,
  setupBackup,
  Unauthorized,
  type BackupAdded,
  type BackupMachine,
  type BackupStatus,
} from './api'
import EditDialog from './EditDialog.vue'
import HelpForm from './HelpForm.vue'
import HelpSection from './HelpSection.vue'
import Icon from './Icon.vue'
import InstallButton from './InstallButton.vue'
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
const adding = ref<{ name: string; error: string } | null>(null)
const added = ref<BackupAdded | null>(null)
const removing = ref<{ machine: BackupMachine; data: boolean; error: string } | null>(null)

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
    added.value = await addBackupMachine(a.name)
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
  switch (m.state) {
    case 'ok':
      return { text: 'Up to date', cls: 'ok' }
    case 'late':
      return { text: m.last ? 'Late' : 'No backup yet', cls: 'warn' }
    case 'overdue':
      return { text: m.last ? 'Overdue' : 'No backup yet', cls: 'bad' }
    default:
      return { text: 'Cannot read', cls: 'bad' }
  }
}

const unix = (t: string) => Date.parse(t) / 1000

useLive(load, 30_000)
</script>

<template>
  <header class="page__head">
    <div>
      <h1>Backups</h1>
      <p>
        The other machines in the house back up to the NAS: laptops, desktops, a work PC. Each machine gets its own account
        and repository. It can add backups but never remove or change them, so a machine that is hacked or hit by
        ransomware cannot take its backups with it. byonas keeps a key of its own to every repository: it shows how each
        machine is doing, mails when one stops backing up, and removes old backups once a day.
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
          <button type="button" :disabled="!status.byonas || !!busy" @click="adding = { name: '', error: '' }"><Icon name="plus" />Add machine</button>
        </div>
      </header>
      <div v-if="status.machines.length" class="table-wrap">
        <table>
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
                <span v-else-if="m.error" class="sub bad-text">{{ m.error }}</span>
                <span v-else class="muted">Added {{ ago(unix(m.created)) }}, nothing yet</span>
              </td>
              <td>
                <span :class="['badge', badge(m).cls]">{{ badge(m).text }}</span>
              </td>
              <td>{{ m.size ? bytes(m.size) : '' }}</td>
              <td class="row-actions">
                <button type="button" class="ghost compact" :disabled="!status.byonas || !!busy" @click="removing = { machine: m, data: false, error: '' }">Remove</button>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
      <p v-else class="empty">No machine backs up to the NAS yet: Add machine makes an account and a repository for one.</p>
    </section>
  </template>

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
        <pre v-if="adding.error" class="error console">{{ adding.error }}</pre>
        <div class="form-row">
          <button type="submit" class="primary" :disabled="busy === 'add'">{{ busy === 'add' ? 'Adding…' : 'Add' }}</button>
          <button type="button" class="ghost" @click="adding = null">Cancel</button>
        </div>
      </HelpForm>
    </form>
  </EditDialog>

  <EditDialog v-if="added" :title="`${added.name} added`" subtitle="byonas shows these passwords only now" @close="added = null">
    <div class="modal__body stack">
      <p>
        The byonas agent will set up machines by itself. Until then, restic on the machine backs up with these settings. Keep
        them somewhere safe: the repository password is the only way into the backups, apart from byonas's own key.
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
