<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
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
import { ago, bytes } from './format'

// Datasets are where data lives: one per kind of data (media, photos,
// backups), each with its own quota, compression and snapshots. A snapshot is
// the dataset as it was at that moment, kept without copying anything.

const emit = defineEmits<{ unauthorized: [] }>()

const COMPRESSION = ['on', 'off', 'lz4', 'zstd', 'gzip', 'zle']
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
const newQuota = ref('')

// Detail of the open dataset.
const editQuota = ref('')
const editCompression = ref('')
const editAtime = ref('')
const snapName = ref('')
const snapRecursive = ref(false)
const confirmName = ref('')
const destroyRecursive = ref(false)

const filesystems = computed(() => datasets.value.filter((d) => d.type === 'filesystem'))
const current = computed(() => datasets.value.find((d) => d.name === open.value))
const snapsOf = (name: string) => snapshots.value.filter((s) => s.dataset === name)
const childrenOf = (name: string) => datasets.value.filter((d) => d.name.startsWith(name + '/'))
const depth = (name: string) => name.split('/').length - 1
const leaf = (name: string) => name.split('/').pop()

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
  editCompression.value = d.compression.source === 'local' ? d.compression.value : ''
  editAtime.value = d.atime.source === 'local' ? d.atime.value : ''
  snapName.value = stamp()
  snapRecursive.value = false
  confirmName.value = ''
  destroyRecursive.value = false
}

function startCreate() {
  creating.value = !creating.value
  newParent.value = filesystems.value[0]?.name ?? ''
  newName.value = ''
  newCompression.value = ''
  newQuota.value = ''
}

const create = () =>
  run(async () => {
    const props: DatasetProps = { compression: newCompression.value, quota: quotaBytes(newQuota.value) }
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

function inheritLabel(d: Dataset, prop: 'compression' | 'atime'): string {
  const p = d[prop]
  return p.source === 'local' ? 'inherit' : `inherit (${p.value})`
}

onMounted(load)
defineExpose({ load })
</script>

<template>
  <section class="block">
    <div class="block__head">
      <h2>Datasets</h2>
      <button v-if="filesystems.length" type="button" @click="startCreate">{{ creating ? 'Cancel' : 'New dataset' }}</button>
    </div>
    <p v-if="error" class="login__error" role="alert">{{ error }}</p>

    <form v-if="creating" class="panel form-grid" @submit.prevent="create">
      <label>
        In
        <select v-model="newParent">
          <option v-for="f in filesystems" :key="f.name" :value="f.name">{{ f.name }}</option>
        </select>
      </label>
      <label>
        Name
        <input v-model="newName" required pattern="[A-Za-z0-9_.:\-]+" placeholder="for example: photos" />
      </label>
      <label>
        Compression
        <select v-model="newCompression">
          <option value="">inherit</option>
          <option v-for="c in COMPRESSION" :key="c" :value="c">{{ c }}</option>
        </select>
      </label>
      <label>
        Quota (GiB)
        <input v-model="newQuota" type="number" min="0" step="any" placeholder="none" />
      </label>
      <button type="submit" class="primary" :disabled="busy">Create</button>
    </form>

    <table v-if="datasets.length">
      <thead>
        <tr>
          <th scope="col">Dataset</th>
          <th scope="col" class="num">Used</th>
          <th scope="col" class="num">Available</th>
          <th scope="col">Compression</th>
          <th scope="col" class="num">Snapshots</th>
        </tr>
      </thead>
      <tbody>
        <template v-for="d in datasets" :key="d.name">
          <tr :class="['row', { 'row--open': open === d.name }]" @click="toggle(d)">
            <th scope="row">
              <button type="button" class="link name" :style="{ paddingLeft: `${depth(d.name) * 1.1}rem` }" :title="d.name" :aria-expanded="open === d.name">
                {{ depth(d.name) ? leaf(d.name) : d.name }}
              </button>
              <span v-if="d.quota" class="sub">quota {{ bytes(d.quota) }}</span>
            </th>
            <td class="num">{{ bytes(d.used) }}</td>
            <td class="num">{{ bytes(d.available) }}</td>
            <td>
              {{ d.compression.value }}
              <span v-if="d.compression.source === 'inherited'" class="sub">inherited</span>
            </td>
            <td class="num">{{ snapsOf(d.name).length }}</td>
          </tr>
          <tr v-if="open === d.name && current" class="detail">
            <td colspan="5">
              <p class="muted">
                {{ current.type }}<template v-if="current.mountpoint">, mounted on <code>{{ current.mountpoint }}</code></template>
                <template v-if="current.mountpoint && !current.mounted"> (not mounted)</template>
              </p>

              <h4>Settings</h4>
              <form class="form-grid" @submit.prevent="save(current)">
                <label>
                  Quota (GiB)
                  <input v-model="editQuota" type="number" min="0" step="any" placeholder="none" />
                </label>
                <label>
                  Compression
                  <select v-model="editCompression">
                    <option value="">{{ inheritLabel(current, 'compression') }}</option>
                    <option v-for="c in COMPRESSION" :key="c" :value="c">{{ c }}</option>
                  </select>
                </label>
                <label>
                  Access times
                  <select v-model="editAtime">
                    <option value="">{{ inheritLabel(current, 'atime') }}</option>
                    <option value="on">on</option>
                    <option value="off">off</option>
                  </select>
                </label>
                <button type="submit" :disabled="busy">Save</button>
              </form>

              <h4>Snapshots</h4>
              <table v-if="snapsOf(current.name).length" class="inner">
                <tbody>
                  <tr v-for="s in snapsOf(current.name)" :key="s.name">
                    <th scope="row"><code>@{{ s.snapshot }}</code></th>
                    <td>{{ ago(s.created) }}</td>
                    <td class="num">{{ bytes(s.used) }} own</td>
                    <td class="num"><button type="button" :disabled="busy" @click="removeSnapshot(s)">Destroy</button></td>
                  </tr>
                </tbody>
              </table>
              <p v-else class="muted">No snapshots.</p>
              <form class="form-grid" @submit.prevent="snap(current)">
                <label>
                  New snapshot
                  <input v-model="snapName" required pattern="[A-Za-z0-9_.:\-]+" />
                </label>
                <label v-if="childrenOf(current.name).length" class="check">
                  <input v-model="snapRecursive" type="checkbox" /> also of {{ childrenOf(current.name).length }} datasets inside
                </label>
                <button type="submit" :disabled="busy">Take snapshot</button>
              </form>

              <template v-if="current.name.includes('/')">
                <h4>Destroy</h4>
                <form class="form-grid danger" @submit.prevent="destroy(current)">
                  <label>
                    Type <code>{{ current.name }}</code> to destroy it and its data
                    <input v-model="confirmName" autocomplete="off" spellcheck="false" />
                  </label>
                  <label v-if="snapsOf(current.name).length || childrenOf(current.name).length" class="check">
                    <input v-model="destroyRecursive" type="checkbox" />
                    with its {{ snapsOf(current.name).length }} snapshots and {{ childrenOf(current.name).length }} datasets inside
                  </label>
                  <button type="submit" class="destroy" :disabled="busy || confirmName !== current.name">Destroy</button>
                </form>
              </template>
            </td>
          </tr>
        </template>
      </tbody>
    </table>
    <p v-else-if="!error" class="muted">No datasets.</p>
  </section>
</template>
