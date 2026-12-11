<script setup lang="ts">
import { computed, ref } from 'vue'
import {
  createDataset,
  destroyDataset,
  destroySnapshot,
  getDatasets,
  getSnapshots,
  setDataset,
  takeSnapshot,
  Unauthorized,
  type Dataset,
  type DatasetProps,
  type Snapshot,
} from './api'
import { ago, bytes, parseSchedule, schedule, SNAPSHOT_KINDS, type SnapshotKind } from './format'
import Icon from './Icon.vue'
import ChoicePicker from './ChoicePicker.vue'
import ChoiceDetail from './ChoiceDetail.vue'
import HelpForm from './HelpForm.vue'
import HelpSection from './HelpSection.vue'
import { ATIME, COMPRESSION, QUOTA, SNAPSHOTS } from './choices'
import { useLive } from './live'

// Datasets are where data lives: one per kind of data (media, photos,
// backups), each with its own quota, compression and snapshots. A snapshot is
// the dataset as it was at that moment, kept without copying anything.

const emit = defineEmits<{ unauthorized: [] }>()

// A sensible default: a day of hourlies, two weeks of dailies, two months of
// weeklies and a year of monthlies.
const STANDARD = 'hourly=24,daily=14,weekly=8,monthly=12'
const GiB = 1024 ** 3

const datasets = ref<Dataset[]>([])
const snapshots = ref<Snapshot[]>([])
const open = ref('')
const error = ref('')
const busy = ref(false)

// New dataset form.
const creating = ref(false)
const newParent = ref('')
const newName = ref('')
const newCompression = ref('')
const newAtime = ref('')
const newQuota = ref('')
const newSchedule = ref('')

// Detail of the open dataset.
const editQuota = ref('')
const editCompression = ref('')
const editAtime = ref('')
const snapName = ref('')
const snapRecursive = ref(false)
const confirmName = ref('')
const editSchedule = ref<'' | 'off' | 'standard' | 'custom'>('')
const keep = ref<Record<SnapshotKind, number>>({ hourly: 0, daily: 0, weekly: 0, monthly: 0 })
const destroyRecursive = ref(false)

const filesystems = computed(() => datasets.value.filter((d) => d.type === 'filesystem'))
const current = computed(() => datasets.value.find((d) => d.name === open.value))
const snapsOf = (name: string) => snapshots.value.filter((s) => s.dataset === name)
const childrenOf = (name: string) => datasets.value.filter((d) => d.name.startsWith(name + '/'))
const depth = (name: string) => name.split('/').length - 1
const leaf = (name: string) => name.split('/').pop()
const parentOf = (d: Dataset) => datasets.value.find((p) => p.name === d.name.slice(0, d.name.lastIndexOf('/')))
const newParentDs = computed(() => datasets.value.find((d) => d.name === newParent.value))

// The option "as the parent", explained as the value it would inherit; a
// pool's root dataset has no parent to follow.
function inherit(parent: Dataset | undefined, prop: 'compression' | 'atime' | 'schedule') {
  if (!parent) return undefined
  return { label: 'As the parent', value: prop === 'schedule' ? scheduleKind(parent) : parent[prop].value }
}

// What a quota means, for the quota field as it is filled in.
const quotaChoice = (gib: string) => QUOTA.choices[Number(gib) > 0 ? 1 : 0]

function fail(e: unknown) {
  if (e instanceof Unauthorized) emit('unauthorized')
  else error.value = (e as Error).message
}

async function load() {
  try {
    ;[datasets.value, snapshots.value] = await Promise.all([getDatasets(), getSnapshots()])
  } catch (e) {
    fail(e)
  }
}

async function run(fn: () => Promise<void>) {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    await fn()
    await load()
  } catch (e) {
    fail(e)
  } finally {
    busy.value = false
  }
}

// quotaBytes turns the GiB field into what the API wants: '' is no quota.
function quotaBytes(gib: string): string {
  const n = Number(gib)
  return gib.trim() === '' || !(n > 0) ? 'none' : String(Math.round(n * GiB))
}

function stamp(): string {
  const d = new Date()
  const p = (n: number) => String(n).padStart(2, '0')
  return `manual-${d.getFullYear()}${p(d.getMonth() + 1)}${p(d.getDate())}-${p(d.getHours())}${p(d.getMinutes())}`
}

function toggle(d: Dataset) {
  if (open.value === d.name) {
    open.value = ''
    return
  }
  open.value = d.name
  editQuota.value = d.quota ? String(+(d.quota / GiB).toFixed(2)) : ''
  const root = !d.name.includes('/')
  editCompression.value = d.compression.source === 'local' || root ? d.compression.value : ''
  editAtime.value = d.atime.source === 'local' || root ? d.atime.value : ''
  snapName.value = stamp()
  snapRecursive.value = false
  confirmName.value = ''
  destroyRecursive.value = false
  const s = d.schedule
  const parsed = parseSchedule(s.value)
  keep.value = { hourly: 0, daily: 0, weekly: 0, monthly: 0, ...parsed }
  if (s.source !== 'local') editSchedule.value = root ? 'off' : ''
  else if (s.value === 'off') editSchedule.value = 'off'
  else if (schedule(s.value) === schedule(STANDARD)) editSchedule.value = 'standard'
  else editSchedule.value = 'custom'
}

function scheduleValue(): string {
  switch (editSchedule.value) {
    case 'standard':
      return STANDARD
    case 'custom': {
      const parts = SNAPSHOT_KINDS.filter((k) => keep.value[k] > 0).map((k) => `${k}=${Math.floor(keep.value[k])}`)
      return parts.length ? parts.join(',') : 'off'
    }
    default:
      return editSchedule.value
  }
}

const saveSchedule = (d: Dataset) => run(() => setDataset(d.name, { snapshots: scheduleValue() }))

// The schedule a dataset gets from its parent, in words.
function inheritedSchedule(d: Dataset): string {
  if (d.schedule.source === 'local') {
    const parent = datasets.value.find((p) => p.name === d.name.slice(0, d.name.lastIndexOf('/')))
    return parent ? schedule(parent.schedule.value) : 'off'
  }
  return schedule(d.schedule.value)
}

function startCreate() {
  creating.value = !creating.value
  newParent.value = filesystems.value[0]?.name ?? ''
  newName.value = ''
  newCompression.value = ''
  newAtime.value = ''
  newQuota.value = ''
  newSchedule.value = ''
}

const create = () =>
  run(async () => {
    const props: DatasetProps = {
      compression: newCompression.value,
      atime: newAtime.value,
      quota: quotaBytes(newQuota.value),
      snapshots: newSchedule.value === 'standard' ? STANDARD : newSchedule.value,
    }
    await createDataset(`${newParent.value}/${newName.value.trim()}`, props)
    creating.value = false
  })

const save = (d: Dataset) =>
  run(() =>
    setDataset(d.name, { quota: quotaBytes(editQuota.value), compression: editCompression.value, atime: editAtime.value }),
  )

const snap = (d: Dataset) => run(() => takeSnapshot(d.name, snapName.value.trim(), snapRecursive.value)).then(() => (snapName.value = stamp()))

function removeSnapshot(s: Snapshot) {
  if (!window.confirm(`Destroy snapshot ${s.name}? What only it holds is gone.`)) return
  run(() => destroySnapshot(s.name))
}

const destroy = (d: Dataset) =>
  run(async () => {
    await destroyDataset(d.name, destroyRecursive.value)
    open.value = ''
  })

// The kind of schedule a dataset follows, as a SNAPSHOTS choice.
function scheduleKind(d: Dataset): string {
  const v = d.schedule.value
  if (!v || v === 'off' || schedule(v) === 'off') return 'off'
  return schedule(v) === schedule(STANDARD) ? 'standard' : 'custom'
}

// Snapshots come and go with their schedule.
useLive(load, 30_000)
defineExpose({ load })
</script>

<template>
  <section class="card">
    <header class="card__head">
      <h2>Datasets</h2>
      <div class="actions">
        <button v-if="filesystems.length" type="button" class="compact" @click="startCreate">
          <template v-if="creating">Cancel</template>
          <template v-else><Icon name="plus" />New dataset</template>
        </button>
      </div>
    </header>

    <form v-if="creating" class="card__body card__inset" @submit.prevent="create">
      <HelpForm>
        <template #intro>
          <p>A dataset is a folder in the pool with settings, a quota and snapshots of its own, sharing the pool's free space.</p>
          <p class="muted">What you leave on "As the parent" follows the dataset it is in, also when that one changes later.</p>
        </template>
        <HelpSection title="Name">
          <div class="form-row">
            <label class="field">
              In
              <select v-model="newParent">
                <option v-for="f in filesystems" :key="f.name" :value="f.name">{{ f.name }}</option>
              </select>
            </label>
            <label class="field field--grow">
              Name
              <input v-model="newName" required pattern="[A-Za-z0-9_.:\-]+" placeholder="for example: photos" />
            </label>
          </div>
          <template #help>
            <p>The new dataset goes inside the one under In, and is mounted in a folder of that name inside its folder.</p>
            <p class="muted">One dataset per kind of data (photos, backups, media) lets each have the compression, quota and snapshots that suit it.</p>
          </template>
        </HelpSection>
        <ChoicePicker v-model="newCompression" :topic="COMPRESSION" label="Compression" name="new-compression" :inherit="inherit(newParentDs, 'compression')" />
        <ChoicePicker v-model="newAtime" :topic="ATIME" label="Access times" name="new-atime" :inherit="inherit(newParentDs, 'atime')" />
        <HelpSection title="Quota">
          <label class="field">
            Quota (GiB)
            <input v-model="newQuota" type="number" min="0" step="any" placeholder="none" />
          </label>
          <template #help>
            <p class="small">{{ QUOTA.intro }}</p>
            <ChoiceDetail :choice="quotaChoice(newQuota)" summary />
          </template>
        </HelpSection>
        <ChoicePicker
          v-model="newSchedule"
          :topic="SNAPSHOTS"
          label="Automatic snapshots"
          name="new-snapshots"
          :only="['standard', 'off']"
          :inherit="inherit(newParentDs, 'schedule')"
        />
        <div class="form-row">
          <button type="submit" class="primary" :disabled="busy">Create dataset</button>
        </div>
      </HelpForm>
    </form>

    <p v-if="error" class="error" role="alert">{{ error }}</p>

    <div v-if="datasets.length" class="table-wrap">
      <table>
        <thead>
          <tr>
            <th scope="col">Dataset</th>
            <th scope="col">Mounted on</th>
            <th scope="col" class="num">Used</th>
            <th scope="col" class="num">Available</th>
            <th scope="col">Compression</th>
            <th scope="col">Automatic snapshots</th>
            <th scope="col" class="num">Snapshots</th>
          </tr>
        </thead>
        <tbody>
          <template v-for="d in datasets" :key="d.name">
            <tr :class="['row', { 'row--open': open === d.name }]" @click="toggle(d)">
              <th scope="row" :style="{ '--depth': depth(d.name) }">
                <button type="button" class="tree" :title="d.name" :aria-expanded="open === d.name">
                  <Icon name="chevron" />
                  <span class="mono">{{ depth(d.name) ? leaf(d.name) : d.name }}</span>
                </button>
                <span v-if="d.quota" class="sub">quota {{ bytes(d.quota) }}</span>
              </th>
              <td>
                <span v-if="d.mountpoint" :class="['mono', { muted: !d.mounted }]">{{ d.mountpoint }}</span>
                <span v-if="d.mountpoint && !d.mounted" class="sub">not mounted</span>
                <span v-if="!d.mountpoint" class="muted">{{ d.type === 'volume' ? 'volume' : 'not mounted' }}</span>
              </td>
              <td class="num">{{ bytes(d.used) }}</td>
              <td class="num">{{ bytes(d.available) }}</td>
              <td>
                {{ d.compression.value }}
                <span v-if="d.compression.source === 'inherited'" class="sub">inherited</span>
              </td>
              <td>
                <span :class="{ muted: schedule(d.schedule.value) === 'off' }">{{ schedule(d.schedule.value) }}</span>
                <span v-if="d.schedule.source === 'inherited'" class="sub">from {{ d.schedule.from }}</span>
              </td>
              <td class="num">{{ snapsOf(d.name).length }}</td>
            </tr>
            <tr v-if="open === d.name && current" class="detail">
              <td colspan="7">
                <HelpForm>
                <template #intro>
                  <p>Settings of {{ current.name }}. Datasets inside it follow them unless they set their own.</p>
                  <p class="muted">A new compression applies to what is written from now on; data already there keeps the one it was written with.</p>
                </template>
                <div class="detail__grid">
                  <section>
                    <h3 class="eyebrow">Settings</h3>
                    <form class="form-stack" @submit.prevent="save(current)">
                      <ChoicePicker v-model="editCompression" :topic="COMPRESSION" label="Compression" name="compression" :inherit="inherit(parentOf(current), 'compression')" />
                      <ChoicePicker v-model="editAtime" :topic="ATIME" label="Access times" name="atime" :inherit="inherit(parentOf(current), 'atime')" />
                      <HelpSection title="Quota">
                        <label class="field">
                          Quota (GiB)
                          <input v-model="editQuota" type="number" min="0" step="any" placeholder="none" />
                        </label>
                        <template #help>
                          <p class="small">{{ QUOTA.intro }}</p>
                          <ChoiceDetail :choice="quotaChoice(editQuota)" summary />
                        </template>
                      </HelpSection>
                      <div class="form-row">
                        <button type="submit" :disabled="busy">Save settings</button>
                      </div>
                    </form>
                  </section>

                  <section>
                    <h3 class="eyebrow">Automatic snapshots</h3>
                    <form class="form-stack" @submit.prevent="saveSchedule(current)">
                      <ChoicePicker v-model="editSchedule" :topic="SNAPSHOTS" label="Schedule" name="schedule" :inherit="inherit(parentOf(current), 'schedule')">
                        <template #help>
                          <p class="small muted">
                            Taken every hour, for this dataset and the ones inside it<template v-if="inheritedSchedule(current) !== 'off'"> (now: {{ inheritedSchedule(current) }})</template>. Past the number to keep, the oldest automatic snapshot goes; snapshots
                            taken by hand are never removed.
                          </p>
                        </template>
                      </ChoicePicker>
                      <div v-if="editSchedule === 'custom'" class="form-row">
                        <label v-for="k in SNAPSHOT_KINDS" :key="k" class="field keep">
                          Keep {{ k }}
                          <input v-model.number="keep[k]" type="number" min="0" max="1000" step="1" />
                        </label>
                      </div>
                      <div class="form-row">
                        <button type="submit" :disabled="busy">Save schedule</button>
                      </div>
                    </form>
                  </section>

                  <section>
                    <h3 class="eyebrow">Snapshots</h3>
                    <div v-if="snapsOf(current.name).length" class="mini scroll">
                      <table>
                        <tbody>
                          <tr v-for="s in snapsOf(current.name)" :key="s.name">
                            <th scope="row" class="mono">@{{ s.snapshot }}</th>
                            <td class="muted">{{ ago(s.created) }}</td>
                            <td class="num">{{ bytes(s.used) }} own</td>
                            <td class="num">
                              <button type="button" class="danger compact" :disabled="busy" @click="removeSnapshot(s)">Destroy</button>
                            </td>
                          </tr>
                        </tbody>
                      </table>
                    </div>
                    <p v-else class="muted">No snapshots yet.</p>
                    <HelpSection title="Snapshots">
                    <form class="form-row" @submit.prevent="snap(current)">
                      <label class="field field--grow">
                        New snapshot
                        <input v-model="snapName" required pattern="[A-Za-z0-9_.:\-]+" />
                      </label>
                      <label v-if="childrenOf(current.name).length" class="check">
                        <input v-model="snapRecursive" type="checkbox" /> also of the {{ childrenOf(current.name).length }} datasets inside
                      </label>
                      <button type="submit" :disabled="busy">Take snapshot</button>
                    </form>
                      <template #help>
                        <p>A snapshot keeps the dataset as it is at that moment. It takes no space at first; it grows as files it holds are changed or deleted ("own" is what destroying it frees).</p>
                        <p class="muted">Snapshots taken by hand stay until you destroy them; only automatic ones (byonas-...) are removed by the schedule.</p>
                      </template>
                    </HelpSection>
                  </section>

                  <section v-if="current.name.includes('/')" class="danger-zone">
                    <h3 class="eyebrow">Destroy</h3>
                    <form class="form-row" @submit.prevent="destroy(current)">
                      <label class="field field--grow">
                        <span>Type <code>{{ current.name }}</code> to destroy it and all its data</span>
                        <input v-model="confirmName" autocomplete="off" spellcheck="false" />
                      </label>
                      <label v-if="snapsOf(current.name).length || childrenOf(current.name).length" class="check">
                        <input v-model="destroyRecursive" type="checkbox" />
                        with its {{ snapsOf(current.name).length }} snapshots and {{ childrenOf(current.name).length }} datasets inside
                      </label>
                      <button type="submit" class="danger" :disabled="busy || confirmName !== current.name">Destroy</button>
                    </form>
                  </section>
                </div>
                </HelpForm>
              </td>
            </tr>
          </template>
        </tbody>
      </table>
    </div>
    <p v-else-if="!error" class="empty">No datasets.</p>
  </section>
</template>
