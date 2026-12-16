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
  type AgentDownload,
  type AgentInfo,
  type AgentProgress,
  type BackupAdded,
  type BackupMachine,
  type BackupStatus,
  type Pairing,
  type RestoreRun,
} from './api'
import { Copy, Download, Plus } from '@lucide/vue'
import { Button } from '@/components/ui/button'
import { Card, CardAction, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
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
import PageHead from './components/PageHead.vue'
import StateBadge, { type StateKind } from './components/StateBadge.vue'
import EditDialog from './EditDialog.vue'
import FolderPicker from './FolderPicker.vue'
import FolderSyncCard from './FolderSyncCard.vue'
import HelpForm from './HelpForm.vue'
import HelpSection from './HelpSection.vue'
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
// The system and processor of the machine an agent is for, as os/arch.
const platform = ref('linux/amd64')
// What the agent says of a backup it stopped when the machine went outside.
const LEFT_HOME = 'this machine left home'
// The settings form: folders and excludes one per line.
const editing = ref<{ name: string; paths: string; excludes: string; every: number; limit: number; vpn: boolean; tree: boolean; error: string } | null>(null)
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

// A line under a cell's main text; cn lets a colour replace the grey.
const sub = 'block text-xs font-normal text-muted-foreground'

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
    vpn: !!s.over_vpn,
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
    await setBackupSettings(e.name, { paths: lines(e.paths), excludes: lines(e.excludes), every_hours: e.every, limit_upload_kib: e.limit, over_vpn: e.vpn })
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
  if (a.running && a.stopping) return { text: 'Stopping the backup…', cls: 'text-warn' }
  if (a.running) return { text: `Backing up for ${duration(Math.max(60, Date.now() / 1000 - unix(a.running)))}`, cls: 'text-ok' }
  if (a.run_now) return { text: 'Backs up at its next check-in', cls: 'text-muted-foreground' }
  if (!a.seen) return { text: 'Agent not seen since byonas restarted', cls: 'text-muted-foreground' }
  if (Date.now() - Date.parse(a.seen) < 3 * 60_000) return { text: 'Agent online', cls: 'text-muted-foreground' }
  return { text: `Agent last seen ${ago(unix(a.seen))}`, cls: 'text-warn' }
}

// shortVersion: 0.1.0+git20261214174415.9396437 is 0.1.0 (9396437).
function shortVersion(v: string): string {
  const m = /^(\d+\.\d+\.\d+)[~+]git\d+\.([0-9a-f]+)$/.exec(v)
  return m ? `${m[1]} (${m[2]})` : v
}

// agentVersion is the agent's version, and whether it is the one byonas
// serves.
function agentVersion(a: AgentInfo): { text: string; cls: string } {
  const v = `Agent ${shortVersion(a.version)}`
  if (!a.outdated) return { text: v, cls: 'text-muted-foreground' }
  if (a.features.includes('update')) return { text: `${v}, updates itself to ${shortVersion(status.value!.agent_version)}`, cls: 'text-muted-foreground' }
  return { text: `${v}: too old to update itself`, cls: 'text-warn' }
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

// agentCommands fetch the agent for platform from this NAS, check its
// sha256 and run it with args: a shell on Linux, PowerShell as
// Administrator on Windows.
function agentCommands(downloads: AgentDownload[], url: string, selfSigned: boolean, args: string): string {
  const [os, arch] = platform.value.split('/')
  const d = downloads.find((x) => x.os === os && x.arch === arch)
  if (!d) return ''
  const k = selfSigned ? 'k' : ''
  if (os === 'windows') {
    return [
      `curl.exe -fsS${k} ${url}/agent/${d.file} -o byonas-agent.exe`,
      `if ((Get-FileHash .\\byonas-agent.exe).Hash -ne '${d.sha256}') { throw 'This is not the agent this NAS offers' }`,
      `.\\byonas-agent.exe ${args}`,
    ].join('\n')
  }
  return [
    `curl -fsS${k} ${url}/agent/${d.file} -o byonas-agent`,
    `echo "${d.sha256}  byonas-agent" | sha256sum -c`,
    'chmod +x byonas-agent',
    `sudo ./byonas-agent ${args}`,
  ].join('\n')
}

// The machine whose agent is too old to update itself, for the commands
// that put the new one in its place: install keeps the pairing.
const updating = ref<string | null>(null)
const updateCommands = computed(() => {
  const s = status.value
  return s ? agentCommands(s.downloads, window.location.origin, !!s.self_signed, 'install') : ''
})

function startUpdate(name: string) {
  updating.value = name
  platform.value = agent(name)?.os === 'windows' ? 'windows/amd64' : 'linux/amd64'
}

// The commands that fetch, check and install the agent on a new machine;
// on Linux restic comes from apt, on Windows the agent fetches it.
const installCommands = computed(() => {
  const p = pairing.value
  if (!p) return ''
  const pin = p.fingerprint ? ` -fingerprint ${p.fingerprint}` : ''
  const c = agentCommands(p.downloads, p.url, !!p.fingerprint, `install -url ${p.url} -code ${p.code}${pin}`)
  return c && platform.value.startsWith('linux/') ? 'sudo apt install restic\n' + c : c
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

function badge(m: BackupMachine): { text: string; cls: StateKind } {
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
  <PageHead title="Backups">
    <p class="text-muted-foreground">
      The other machines in the house back up to the NAS: laptops, desktops, a work PC. Each machine gets its own account and repository. It can add
      backups but never remove or change them, so a machine that is hacked or hit by ransomware cannot take its backups with it. byonas keeps a key of
      its own to every repository: it shows how each machine is doing, mails when one stops backing up, and removes old backups once a day. Further
      down, the NAS itself gets a copy somewhere else.
    </p>
  </PageHead>

  <Notice v-if="error" kind="bad">{{ error }}</Notice>

  <Notice v-if="status && !status.installed" kind="warn">
    <p>restic's REST server is not installed. Debian has it: restic-rest-server, with restic itself for the retention.</p>
    <InstallButton name="restic-rest-server" @done="load">restic-rest-server restic</InstallButton>
  </Notice>

  <Card v-else-if="status && !status.dir">
    <CardHeader class="border-b">
      <CardTitle class="font-semibold">Set up backups</CardTitle>
      <CardDescription>Pick where the backups go. byonas writes /etc/default/restic-rest-server and starts the server.</CardDescription>
    </CardHeader>
    <CardContent>
      <form class="grid gap-4" @submit.prevent="setup">
        <FormField label="Folder for the backups">
          <Input v-model.trim="dir" class="font-mono" list="backup-folders" required pattern="/.+" placeholder="for example: /tank/backups" spellcheck="false" />
          <template #hint>
            A dataset of its own is best: give it a quota so backups cannot fill the pool, and snapshots on top for extra safety. Create it on the
            Storage page first. Not under /home, /etc or /tmp: the server's systemd unit keeps it out of those.
          </template>
        </FormField>
        <datalist id="backup-folders">
          <option v-for="f in folders" :key="f" :value="f" />
        </datalist>
        <LogView v-if="setupError" class="text-bad">{{ setupError }}</LogView>
        <div>
          <Button type="submit" :disabled="busy === 'setup'">{{ busy === 'setup' ? 'Setting up…' : 'Set up' }}</Button>
        </div>
      </form>
    </CardContent>
  </Card>

  <template v-else-if="status">
    <Notice v-if="!status.byonas" kind="warn">
      restic-rest-server was set up by hand (/etc/default/restic-rest-server): byonas shows the machines but leaves its settings alone, and cannot add
      machines.
    </Notice>
    <Notice v-else-if="!status.running" kind="warn">restic-rest-server is not running, so no machine can back up. See System &gt; Services for its log.</Notice>

    <Card class="gap-0 pb-0">
      <CardHeader class="border-b">
        <CardTitle class="font-semibold">Machines</CardTitle>
        <CardDescription>
          In <span class="font-mono">{{ status.dir }}</span>, served at <span class="font-mono break-all">https://{{ host }}:{{ status.port }}</span>. byonas
          keeps {{ status.retention }}.
        </CardDescription>
        <CardAction>
          <Button variant="outline" :disabled="!status.byonas || !!busy" @click="adding = { name: '', how: 'agent', error: '' }"><Plus />Add machine</Button>
        </CardAction>
      </CardHeader>

      <!-- On a phone every machine is a block of its own instead of a row. -->
      <Table v-if="status.machines.length" class="max-xl:block">
        <TableHeader class="max-xl:hidden">
          <TableRow>
            <TableHead>Machine</TableHead>
            <TableHead class="w-72 2xl:w-120">Last backup</TableHead>
            <TableHead class="w-36">Status</TableHead>
            <TableHead class="w-24 text-right">Size</TableHead>
            <TableHead class="w-80"><span class="sr-only">Actions</span></TableHead>
          </TableRow>
        </TableHeader>
        <TableBody class="max-xl:block">
          <TableRow
            v-for="m in status.machines"
            :key="m.name"
            class="align-top max-xl:grid max-xl:grid-cols-[minmax(0,1fr)_auto] max-xl:gap-x-3 max-xl:gap-y-2 max-xl:p-4 [&>td]:align-top max-xl:[&>td]:p-0!"
          >
            <TableCell>
              <span class="font-semibold">{{ m.name }}</span>
              <span v-if="!m.access" :class="sub">No account: its backups stay, it cannot add new ones.</span>
              <span v-if="agent(m.name)" :class="cn(sub, agentState(agent(m.name)!).cls)">{{ agentState(agent(m.name)!).text }}</span>
              <span v-if="agent(m.name)" :class="cn(sub, agentVersion(agent(m.name)!).cls)">{{ agentVersion(agent(m.name)!).text }}</span>
              <Button
                v-if="agent(m.name)?.outdated && !agent(m.name)!.features.includes('update') && ['linux', 'windows'].includes(agent(m.name)!.os)"
                variant="outline"
                size="sm"
                class="mt-1"
                @click="startUpdate(m.name)"
              >
                Update agent
              </Button>
              <span v-if="agent(m.name)" :class="sub" :title="agent(m.name)!.settings.paths.join('\n')">
                {{ plural(agent(m.name)!.settings.paths.length, 'folder') }}, every {{ agent(m.name)!.settings.every_hours }} h
              </span>
            </TableCell>
            <TableCell class="max-xl:col-span-2">
              <div class="grid gap-1">
                <template v-if="m.last">
                  <span :title="new Date(m.last.time).toLocaleString()">{{ ago(unix(m.last.time)) }}</span>
                  <span v-if="m.last.summary" :class="sub">
                    {{ m.last.summary.files_new + m.last.summary.files_changed }} {{ m.last.summary.files_new + m.last.summary.files_changed === 1 ? 'file' : 'files' }} new or changed, {{ bytes(m.last.summary.data_added) }} added<template
                      v-if="m.last.duration"
                      >, took {{ duration(m.last.duration) }}</template
                    >
                  </span>
                  <span :class="sub">{{ m.snapshots }} backups kept</span>
                </template>
                <div v-if="agent(m.name)?.progress" class="grid gap-1">
                  <MeterBar :value="agent(m.name)!.progress!.percent" :full="101" :label="`Backup of ${m.name}`">{{ progressText(agent(m.name)!.progress!) }}</MeterBar>
                  <span
                    v-if="agent(m.name)!.progress!.current_files?.length"
                    :class="cn(sub, 'truncate font-mono xl:max-w-72 2xl:max-w-120')"
                    :title="agent(m.name)!.progress!.current_files!.join('\n')"
                  >
                    {{ agent(m.name)!.progress!.current_files![0] }}
                  </span>
                </div>
                <template v-if="!agent(m.name)?.running">
                  <span v-if="agent(m.name)?.last?.stopped" :class="cn(sub, 'text-warn')">
                    Last backup stopped {{ ago(unix(agent(m.name)!.last!.end)) }}{{ agent(m.name)!.last!.error === LEFT_HOME ? ', as it left home; it goes on when it is back' : '; the next starts on schedule, or with Back up now' }}
                  </span>
                  <span v-else-if="agent(m.name)?.last?.error" :class="cn(sub, agent(m.name)!.last!.ok ? 'text-warn' : 'text-bad')">
                    {{ agent(m.name)!.last!.ok ? '' : 'Last try failed: ' }}{{ clean(agent(m.name)!.last!.error!) }}
                  </span>
                  <span v-else-if="m.error" :class="cn(sub, 'text-bad')">{{ m.error }}</span>
                  <span v-else-if="!m.last && m.sent" :class="sub">The first backup did not finish: {{ bytes(m.sent) }} sent so far, the next one goes on from there.</span>
                  <span v-else-if="!m.last" class="text-muted-foreground">Added {{ ago(unix(m.created)) }}, nothing yet</span>
                </template>
                <span v-if="agent(m.name)?.restore_pending" :class="sub">
                  Restore of <span class="font-mono">{{ agent(m.name)!.restore_pending!.path }}</span> waits for the agent
                </span>
                <MeterBar
                  v-else-if="agent(m.name)?.restore && !agent(m.name)!.restore!.end"
                  :value="agent(m.name)!.restore!.progress?.percent ?? 0"
                  :full="101"
                  :label="`Restore on ${m.name}`"
                >
                  {{ restoreText(agent(m.name)!.restore!) }}
                </MeterBar>
                <template v-else-if="recentRestore(agent(m.name)?.restore)">
                  <span v-if="agent(m.name)!.restore!.ok" :class="sub">
                    Restored <span class="font-mono">{{ agent(m.name)!.restore!.path }}</span> into <span class="font-mono">{{ agent(m.name)!.restore!.target }}</span>
                    {{ ago(unix(agent(m.name)!.restore!.end!)) }}: {{ plural(agent(m.name)!.restore!.files, 'file') }}, {{ bytes(agent(m.name)!.restore!.bytes) }}
                  </span>
                  <span v-else :class="cn(sub, 'text-bad')">
                    Restore of <span class="font-mono">{{ agent(m.name)!.restore!.path }}</span> failed: {{ clean(agent(m.name)!.restore!.error ?? '') }}
                  </span>
                </template>
              </div>
            </TableCell>
            <TableCell class="max-xl:col-start-2 max-xl:row-start-1 max-xl:justify-self-end">
              <StateBadge :kind="badge(m).cls">{{ badge(m).text }}</StateBadge>
            </TableCell>
            <TableCell class="text-right whitespace-nowrap tabular-nums max-xl:col-span-2 max-xl:text-left max-xl:text-xs max-xl:text-muted-foreground">
              <template v-if="m.size"><span class="xl:hidden">Size </span>{{ bytes(m.size) }}</template>
            </TableCell>
            <TableCell class="max-xl:col-span-2">
              <div class="flex flex-wrap justify-end gap-1 xl:flex-nowrap max-xl:justify-start">
                <template v-if="agent(m.name)">
                  <Button
                    v-if="agent(m.name)!.running && agent(m.name)!.features.includes('stop')"
                    variant="ghost"
                    size="sm"
                    :disabled="!!busy || agent(m.name)!.stopping"
                    @click="stop(m.name)"
                  >
                    {{ agent(m.name)!.stopping ? 'Stopping…' : 'Stop' }}
                  </Button>
                  <Button v-else variant="ghost" size="sm" :disabled="!!busy || !!agent(m.name)!.running" @click="backupNow(m.name)">Back up now</Button>
                  <Button variant="ghost" size="sm" :disabled="!!busy" @click="startSettings(m.name)">Settings</Button>
                </template>
                <Button v-if="m.snapshots" variant="ghost" size="sm" :disabled="!!busy" @click="restoreFrom = m.name">Restore</Button>
                <Button variant="ghost" size="sm" :disabled="!status.byonas || !!busy" @click="removing = { machine: m, data: false, error: '' }">Remove</Button>
              </div>
            </TableCell>
          </TableRow>
        </TableBody>
      </Table>
      <p v-else class="p-8 text-center text-muted-foreground">No machine backs up to the NAS yet: Add machine makes an account and a repository for one.</p>
      <p v-for="p in status.pairings" :key="p.code" class="border-t px-4 py-3 text-sm text-muted-foreground">
        Waiting for {{ p.name }} to pair: code <span class="font-mono">{{ p.code }}</span>, valid until {{ new Date(p.expires).toLocaleTimeString() }}.
      </p>
    </Card>

    <FolderSyncCard :agents="status.agents" @unauthorized="emit('unauthorized')" />
  </template>

  <OffsiteCard @unauthorized="emit('unauthorized')" />

  <EditDialog v-if="adding" title="Add machine" subtitle="An account and a repository on the NAS" @close="adding = null">
    <form class="p-5" @submit.prevent="add">
      <HelpForm>
        <template #intro>
          <p>byonas makes an account for the machine and a repository for its backups, and shows the passwords once.</p>
        </template>
        <HelpSection title="Name">
          <FormField label="Name">
            <Input v-model.trim="adding.name" class="font-mono" required pattern="[a-z0-9][a-z0-9\-]{0,31}" placeholder="for example: laptop-guido" spellcheck="false" />
          </FormField>
          <template #help>
            <p>Lowercase letters, digits and dashes. The machine's own host name is a good choice.</p>
          </template>
        </HelpSection>
        <HelpSection title="How">
          <fieldset class="grid gap-2.5">
            <legend class="mb-2 text-sm font-medium">How it backs up</legend>
            <RadioGroup v-model="adding.how" class="gap-2.5">
              <label class="flex items-center gap-2 text-sm"><RadioGroupItem value="agent" /> With the byonas agent</label>
              <label class="flex items-center gap-2 text-sm"><RadioGroupItem value="manual" /> By hand, with restic</label>
            </RadioGroup>
          </fieldset>
          <template #help>
            <p v-if="adding.how === 'agent'">
              The agent runs on the machine as a service: byonas tells it what to back up and when, and shows how it goes. You get a code and the commands to
              install it. Linux for now; Windows and macOS follow.
            </p>
            <p v-else>byonas shows the repository and passwords once; you run restic on the machine yourself.</p>
          </template>
        </HelpSection>
        <LogView v-if="adding.error" class="text-bad">{{ adding.error }}</LogView>
        <div class="flex flex-wrap gap-2">
          <Button type="submit" :disabled="busy === 'add'">{{ busy === 'add' ? 'Adding…' : adding.how === 'agent' ? 'Get a code' : 'Add' }}</Button>
          <Button type="button" variant="ghost" @click="adding = null">Cancel</Button>
        </div>
      </HelpForm>
    </form>
  </EditDialog>

  <EditDialog v-if="updating" :title="`Update the agent on ${updating}`" subtitle="Once by hand: after this the agent updates itself" @close="updating = null">
    <div class="grid gap-4 p-5">
      <p>On {{ updating }}, {{ platform.startsWith('windows/') ? 'in PowerShell as Administrator' : 'in a terminal' }}:</p>
      <FormField label="System">
        <NativeSelect v-model="platform" class="w-full sm:w-fit">
          <option value="linux/amd64">Linux, Intel or AMD (x86-64)</option>
          <option value="linux/arm64">Linux, ARM (64-bit, such as a Raspberry Pi 4 or 5)</option>
          <option value="windows/amd64">Windows 10 or 11, Intel or AMD</option>
        </NativeSelect>
      </FormField>
      <LogView v-if="updateCommands">{{ updateCommands }}</LogView>
      <Notice v-else kind="warn">This byonas has no agent for that system.</Notice>
      <div>
        <Button variant="outline" size="sm" :disabled="!updateCommands" @click="copy(updateCommands)"><Copy />Copy</Button>
      </div>
      <p class="text-sm text-muted-foreground">
        The checksum shows the download is the agent this NAS offers. install sees the machine is paired already: it puts the new agent in its
        place and restarts the service, with its settings and backups as they are.
      </p>
    </div>
  </EditDialog>

  <EditDialog
    v-if="pairing"
    :title="`Pair ${pairing.name}`"
    :subtitle="`Code ${pairing.code}, valid until ${new Date(pairing.expires).toLocaleTimeString()}`"
    @close="pairing = null"
  >
    <div class="grid gap-4 p-5">
      <p>On {{ pairing.name }}, {{ platform.startsWith('windows/') ? 'in PowerShell as Administrator' : 'in a terminal' }}:</p>
      <FormField label="System">
        <NativeSelect v-model="platform" class="w-full sm:w-fit">
          <option value="linux/amd64">Linux, Intel or AMD (x86-64)</option>
          <option value="linux/arm64">Linux, ARM (64-bit, such as a Raspberry Pi 4 or 5)</option>
          <option value="windows/amd64">Windows 10 or 11, Intel or AMD</option>
        </NativeSelect>
      </FormField>
      <LogView v-if="installCommands">{{ installCommands }}</LogView>
      <Notice v-else kind="warn">This byonas has no agent for that system.</Notice>
      <div>
        <Button variant="outline" size="sm" :disabled="!installCommands" @click="copy(installCommands)"><Copy />Copy</Button>
      </div>
      <p class="text-sm text-muted-foreground">
        The checksum shows the download is the agent this NAS offers<template v-if="pairing.fingerprint"
          >, and the agent pins the NAS's self-signed certificate by its fingerprint</template
        >. The agent pairs, installs itself as the service byonas-agent with low priority, and starts the first backup within a minute. The machine then
        shows up here. On Windows the agent fetches restic itself, and reads open files through shadow copies.
      </p>
      <div>
        <Button @click="pairing = null">Done</Button>
      </div>
    </div>
  </EditDialog>

  <EditDialog v-if="editing" :title="`What ${editing.name} backs up`" subtitle="The agent gets this within a minute" @close="editing = null">
    <form class="p-5" @submit.prevent="saveSettings">
      <HelpForm>
        <HelpSection title="Folders">
          <template v-if="editing.tree">
            <FolderPicker v-model:paths="pathList" v-model:excludes="excludeList" :machine="editing.name" :os="agent(editing.name)!.os" @unauthorized="emit('unauthorized')" />
            <p class="text-sm text-muted-foreground">{{ pathList.length ? `Backed up: ${pathList.join(', ')}` : 'Nothing ticked yet: tick at least one folder.' }}</p>
            <div>
              <Button type="button" variant="ghost" size="sm" @click="editing.tree = false">Type the folders instead</Button>
            </div>
          </template>
          <template v-else>
            <FormField label="Folders, one per line">
              <Textarea v-model="editing.paths" class="font-mono" rows="4" spellcheck="false" required />
            </FormField>
            <div v-if="canBrowse(editing.name)">
              <Button type="button" variant="ghost" size="sm" @click="editing.tree = true">Pick from the folders of {{ editing.name }}</Button>
            </div>
          </template>
          <template #help>
            <p v-if="editing.tree">
              The folders of {{ editing.name }} itself. Tick a folder to back it up with everything in it; untick a folder inside a ticked one to skip it.
              Greyed out: skipped by a name under Skip, such as node_modules.
            </p>
            <p v-else>
              Everything in these folders is backed up, with the folders inside them. /home holds every user's files on Linux, C:\Users on Windows, /Users on
              macOS.
            </p>
            <p v-if="!agent(editing.name)?.features.includes('browse')" class="text-muted-foreground">
              The agent on {{ editing.name }} is older than this byonas: with the new one (download it from this NAS and run
              <code class="font-mono text-xs">sudo ./byonas-agent install</code> on the machine) you tick the folders in a tree instead.
            </p>
          </template>
        </HelpSection>
        <HelpSection title="Skip">
          <FormField label="Skip, one per line">
            <Textarea v-model="editing.excludes" class="font-mono" rows="6" spellcheck="false" />
          </FormField>
          <template #help>
            <p>
              A folder you untick in the tree shows up here as its full path. restic's patterns: a name such as <code class="font-mono text-xs">node_modules</code> is
              skipped wherever it is; <code class="font-mono text-xs">*.iso</code> skips every ISO; a path starting with / is one folder.
            </p>
            <p class="text-muted-foreground">Always skipped as well: folders with a CACHEDIR.TAG (caches, cargo's target) and folders with a file named .nobackup.</p>
          </template>
        </HelpSection>
        <HelpSection title="When">
          <FormField label="Back up every (hours)">
            <Input v-model.number="editing.every" type="number" min="1" max="744" required class="w-32" />
          </FormField>
          <template #help>
            <p>
              A backup starts this long after the last good one, as soon as the machine is on and reaches the NAS. 24 is once a day. Only what changed is sent,
              so a backup after the first is quick.
            </p>
          </template>
        </HelpSection>
        <HelpSection title="Upload limit">
          <FormField label="Upload limit (KiB/s, 0 for none)">
            <Input v-model.number="editing.limit" type="number" min="0" required class="w-32" />
          </FormField>
          <template #help>
            <p>
              Caps what a backup sends, so it leaves room on the network. The agent already runs with the lowest priority for processor and disk, so the
              machine stays usable either way.
            </p>
          </template>
        </HelpSection>
        <HelpSection v-if="agent(editing.name)?.features.includes('vpn')" title="Away from home">
          <label class="flex items-center gap-2 text-sm">
            <Checkbox v-model="editing.vpn" />
            Also back up over the VPN
          </label>
          <template #help>
            <p>
              For a machine that may connect from outside (System, VPN). Without this, backups wait until it is home: what it is connected to on the way may be
              slow, or paid by the gigabyte. Back up now always works, and synced folders stay in sync over the VPN either way.
            </p>
          </template>
        </HelpSection>
        <LogView v-if="editing.error" class="text-bad">{{ editing.error }}</LogView>
        <div class="flex flex-wrap gap-2">
          <Button type="submit" :disabled="busy === 'settings'">{{ busy === 'settings' ? 'Saving…' : 'Save' }}</Button>
          <Button type="button" variant="ghost" @click="editing = null">Cancel</Button>
        </div>
      </HelpForm>
    </form>
  </EditDialog>

  <EditDialog v-if="added" :title="`${added.name} added`" subtitle="byonas shows these passwords only now" @close="added = null">
    <div class="grid gap-4 p-5">
      <p>
        restic on the machine backs up with these settings. Keep them somewhere safe: the repository password is the only way into the backups, apart from
        byonas's own key.
      </p>
      <LogView>{{ settings }}</LogView>
      <div class="flex flex-wrap gap-2">
        <Button variant="outline" size="sm" @click="copy(settings)"><Copy />Copy</Button>
        <Button v-if="added.certificate" variant="outline" size="sm" @click="downloadCert"><Download />Certificate</Button>
      </div>
      <p v-if="added.certificate" class="text-sm text-muted-foreground">
        The NAS has a self-signed certificate: save it as <span class="font-mono">~/.config/byonas-{{ host }}.pem</span>, so restic knows it talks to this NAS.
        SHA-256: <span class="font-mono break-all">{{ added.fingerprint }}</span>
      </p>
      <p class="text-sm text-muted-foreground">
        Then, on Linux or macOS: <code class="font-mono text-xs">restic backup ~</code>. A systemd timer or cron job with
        <code class="font-mono text-xs">nice -n 19 ionice -c3</code> in front keeps the machine usable while it runs.
      </p>
      <div>
        <Button @click="added = null">Done</Button>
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
    <form class="grid gap-4 p-5" @submit.prevent="remove">
      <label class="flex items-center gap-2 text-sm">
        <Checkbox v-model="removing.data" />
        Also delete its backups ({{ bytes(removing.machine.size) }}, {{ removing.machine.snapshots }} backups)
      </label>
      <p class="text-sm text-muted-foreground">
        Without this, only its account goes: the machine can no longer back up, and its backups stay until you remove them here.
      </p>
      <Notice v-if="removing.data" kind="warn">The backups of {{ removing.machine.name }} are deleted for good.</Notice>
      <LogView v-if="removing.error" class="text-bad">{{ removing.error }}</LogView>
      <div class="flex flex-wrap gap-2">
        <Button type="submit" :variant="removing.data ? 'destructive' : 'default'" :disabled="busy === 'remove'">
          {{ busy === 'remove' ? 'Removing…' : removing.data ? 'Remove and delete backups' : 'Remove account' }}
        </Button>
        <Button type="button" variant="ghost" @click="removing = null">Cancel</Button>
      </div>
    </form>
  </EditDialog>
</template>
