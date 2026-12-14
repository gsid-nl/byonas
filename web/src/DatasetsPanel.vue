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
import { ChevronRight, Plus } from '@lucide/vue'
import { Button } from '@/components/ui/button'
import { Card, CardAction, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { NativeSelect } from '@/components/ui/native-select'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { cn } from '@/lib/utils'
import FormField from './components/FormField.vue'
import Notice from './components/Notice.vue'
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

const sub = 'block text-xs font-normal text-muted-foreground'
const eyebrow = 'mb-3 text-xs font-semibold tracking-wider text-muted-foreground uppercase'
// On a phone only the dataset and its use show; the rest is in the opened row.
const hide = { mount: 'max-lg:hidden', avail: 'max-sm:hidden', settings: 'max-xl:hidden', snaps: 'max-sm:hidden' }
const num = 'text-right whitespace-nowrap tabular-nums'
</script>

<template>
  <Card class="gap-0 pb-0">
    <CardHeader class="border-b">
      <CardTitle class="font-semibold">Datasets</CardTitle>
      <CardAction v-if="filesystems.length">
        <Button :variant="creating ? 'ghost' : 'outline'" size="sm" @click="startCreate">
          <template v-if="creating">Cancel</template>
          <template v-else><Plus />New dataset</template>
        </Button>
      </CardAction>
    </CardHeader>

    <form v-if="creating" class="border-b bg-muted/30 p-4" @submit.prevent="create">
      <HelpForm>
        <template #intro>
          <p>A dataset is a folder in the pool with settings, a quota and snapshots of its own, sharing the pool's free space.</p>
          <p class="text-muted-foreground">What you leave on "As the parent" follows the dataset it is in, also when that one changes later.</p>
        </template>
        <HelpSection title="Name">
          <div class="grid gap-3 sm:grid-cols-[auto_minmax(0,1fr)]">
            <FormField label="In">
              <NativeSelect v-model="newParent" class="w-full">
                <option v-for="f in filesystems" :key="f.name" :value="f.name">{{ f.name }}</option>
              </NativeSelect>
            </FormField>
            <FormField label="Name">
              <Input v-model="newName" required pattern="[A-Za-z0-9_.:\-]+" placeholder="for example: photos" />
            </FormField>
          </div>
          <template #help>
            <p>The new dataset goes inside the one under In, and is mounted in a folder of that name inside its folder.</p>
            <p class="text-muted-foreground">One dataset per kind of data (photos, backups, media) lets each have the compression, quota and snapshots that suit it.</p>
          </template>
        </HelpSection>
        <ChoicePicker v-model="newCompression" :topic="COMPRESSION" label="Compression" name="new-compression" :inherit="inherit(newParentDs, 'compression')" />
        <ChoicePicker v-model="newAtime" :topic="ATIME" label="Access times" name="new-atime" :inherit="inherit(newParentDs, 'atime')" />
        <HelpSection title="Quota">
          <FormField label="Quota (GiB)">
            <Input v-model="newQuota" type="number" min="0" step="any" placeholder="none" class="w-40" />
          </FormField>
          <template #help>
            <p class="text-sm">{{ QUOTA.intro }}</p>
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
        <div>
          <Button type="submit" :disabled="busy">Create dataset</Button>
        </div>
      </HelpForm>
    </form>

    <CardContent v-if="error" class="border-b py-4"><Notice kind="bad">{{ error }}</Notice></CardContent>

    <Table v-if="datasets.length">
      <TableHeader>
        <TableRow>
          <TableHead>Dataset</TableHead>
          <TableHead :class="[hide.mount, 'w-56']">Mounted on</TableHead>
          <TableHead class="w-24 text-right">Used</TableHead>
          <TableHead :class="[hide.avail, 'w-28 text-right']">Available</TableHead>
          <TableHead :class="[hide.settings, 'w-32']">Compression</TableHead>
          <TableHead :class="[hide.settings, 'w-48']">Automatic snapshots</TableHead>
          <TableHead :class="[hide.snaps, 'w-28 text-right']">Snapshots</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        <template v-for="d in datasets" :key="d.name">
          <TableRow class="cursor-pointer" :data-state="open === d.name ? 'selected' : undefined" @click="toggle(d)">
            <TableCell>
              <div :style="{ marginLeft: `${depth(d.name) * 1.25}rem` }">
                <button type="button" class="inline-flex items-center gap-1.5 text-left" :title="d.name" :aria-expanded="open === d.name">
                  <ChevronRight :class="['size-4 shrink-0 text-muted-foreground transition-transform', { 'rotate-90': open === d.name }]" aria-hidden="true" />
                  <span class="font-mono font-semibold break-all">{{ depth(d.name) ? leaf(d.name) : d.name }}</span>
                </button>
                <span class="block pl-5.5">
                  <span v-if="d.quota" :class="sub">quota {{ bytes(d.quota) }}</span>
                  <span v-if="d.mountpoint" :class="cn(sub, 'font-mono break-all lg:hidden')">{{ d.mountpoint }}<template v-if="!d.mounted">, not mounted</template></span>
                </span>
              </div>
            </TableCell>
            <TableCell :class="hide.mount">
              <span v-if="d.mountpoint" :class="cn('font-mono text-sm break-all', { 'text-muted-foreground': !d.mounted })">{{ d.mountpoint }}</span>
              <span v-if="d.mountpoint && !d.mounted" :class="sub">not mounted</span>
              <span v-if="!d.mountpoint" class="text-muted-foreground">{{ d.type === 'volume' ? 'volume' : 'not mounted' }}</span>
            </TableCell>
            <TableCell :class="num">{{ bytes(d.used) }}</TableCell>
            <TableCell :class="[hide.avail, num]">{{ bytes(d.available) }}</TableCell>
            <TableCell :class="hide.settings">
              {{ d.compression.value }}
              <span v-if="d.compression.source === 'inherited'" :class="sub">inherited</span>
            </TableCell>
            <TableCell :class="hide.settings">
              <span :class="{ 'text-muted-foreground': schedule(d.schedule.value) === 'off' }">{{ schedule(d.schedule.value) }}</span>
              <span v-if="d.schedule.source === 'inherited'" :class="sub">from {{ d.schedule.from }}</span>
            </TableCell>
            <TableCell :class="[hide.snaps, num]">{{ snapsOf(d.name).length }}</TableCell>
          </TableRow>
          <TableRow v-if="open === d.name && current" class="hover:bg-transparent">
            <TableCell colspan="7" class="bg-muted/30 p-4!">
              <HelpForm>
                <template #intro>
                  <p>Settings of {{ current.name }}. Datasets inside it follow them unless they set their own.</p>
                  <p class="text-muted-foreground">A new compression applies to what is written from now on; data already there keeps the one it was written with.</p>
                </template>
                <div class="grid gap-8">
                  <section>
                    <h3 :class="eyebrow">Settings</h3>
                    <form class="grid gap-5" @submit.prevent="save(current)">
                      <ChoicePicker
                        v-model="editCompression"
                        :topic="COMPRESSION"
                        label="Compression"
                        name="compression"
                        :inherit="inherit(parentOf(current), 'compression')"
                      />
                      <ChoicePicker v-model="editAtime" :topic="ATIME" label="Access times" name="atime" :inherit="inherit(parentOf(current), 'atime')" />
                      <HelpSection title="Quota">
                        <FormField label="Quota (GiB)">
                          <Input v-model="editQuota" type="number" min="0" step="any" placeholder="none" class="w-40" />
                        </FormField>
                        <template #help>
                          <p class="text-sm">{{ QUOTA.intro }}</p>
                          <ChoiceDetail :choice="quotaChoice(editQuota)" summary />
                        </template>
                      </HelpSection>
                      <div>
                        <Button type="submit" variant="outline" :disabled="busy">Save settings</Button>
                      </div>
                    </form>
                  </section>

                  <section>
                    <h3 :class="eyebrow">Automatic snapshots</h3>
                    <form class="grid gap-5" @submit.prevent="saveSchedule(current)">
                      <ChoicePicker v-model="editSchedule" :topic="SNAPSHOTS" label="Schedule" name="schedule" :inherit="inherit(parentOf(current), 'schedule')">
                        <template #help>
                          <p class="text-sm text-muted-foreground">
                            Taken every hour, for this dataset and the ones inside it<template v-if="inheritedSchedule(current) !== 'off'">
                              (now: {{ inheritedSchedule(current) }})</template
                            >. Past the number to keep, the oldest automatic snapshot goes; snapshots taken by hand are never removed.
                          </p>
                        </template>
                      </ChoicePicker>
                      <div v-if="editSchedule === 'custom'" class="flex flex-wrap gap-3">
                        <FormField v-for="k in SNAPSHOT_KINDS" :key="k" :label="`Keep ${k}`">
                          <Input v-model.number="keep[k]" type="number" min="0" max="1000" step="1" class="w-24" />
                        </FormField>
                      </div>
                      <div>
                        <Button type="submit" variant="outline" :disabled="busy">Save schedule</Button>
                      </div>
                    </form>
                  </section>

                  <section class="grid gap-4">
                    <h3 :class="cn(eyebrow, 'mb-0')">Snapshots</h3>
                    <ul v-if="snapsOf(current.name).length" class="max-h-72 divide-y overflow-auto rounded-lg border bg-card">
                      <li v-for="s in snapsOf(current.name)" :key="s.name" class="flex flex-wrap items-center gap-x-4 gap-y-1 px-3 py-2 text-sm">
                        <span class="min-w-0 flex-1 font-mono font-semibold break-all">@{{ s.snapshot }}</span>
                        <span class="text-muted-foreground">{{ ago(s.created) }}</span>
                        <span class="tabular-nums">{{ bytes(s.used) }} own</span>
                        <Button variant="ghost" size="sm" class="text-bad" :disabled="busy" @click="removeSnapshot(s)">Destroy</Button>
                      </li>
                    </ul>
                    <p v-else class="text-muted-foreground">No snapshots yet.</p>
                    <HelpSection title="Snapshots">
                      <form class="flex flex-wrap items-end gap-3" @submit.prevent="snap(current)">
                        <FormField label="New snapshot" class="min-w-48 flex-1">
                          <Input v-model="snapName" required pattern="[A-Za-z0-9_.:\-]+" />
                        </FormField>
                        <label v-if="childrenOf(current.name).length" class="flex h-8 items-center gap-2 text-sm">
                          <Checkbox v-model="snapRecursive" /> also of the {{ childrenOf(current.name).length }} datasets inside
                        </label>
                        <Button type="submit" variant="outline" :disabled="busy">Take snapshot</Button>
                      </form>
                      <template #help>
                        <p>
                          A snapshot keeps the dataset as it is at that moment. It takes no space at first; it grows as files it holds are changed or deleted ("own"
                          is what destroying it frees).
                        </p>
                        <p class="text-muted-foreground">Snapshots taken by hand stay until you destroy them; only automatic ones (byonas-...) are removed by the schedule.</p>
                      </template>
                    </HelpSection>
                  </section>

                  <section v-if="current.name.includes('/')" class="rounded-lg border border-bad/40 p-4">
                    <h3 :class="cn(eyebrow, 'text-bad')">Destroy</h3>
                    <form class="flex flex-wrap items-end gap-3" @submit.prevent="destroy(current)">
                      <label class="grid min-w-48 flex-1 gap-1.5 text-sm font-medium">
                        <span>Type <code class="font-mono">{{ current.name }}</code> to destroy it and all its data</span>
                        <Input v-model="confirmName" autocomplete="off" spellcheck="false" />
                      </label>
                      <label v-if="snapsOf(current.name).length || childrenOf(current.name).length" class="flex h-8 items-center gap-2 text-sm">
                        <Checkbox v-model="destroyRecursive" />
                        with its {{ snapsOf(current.name).length }} snapshots and {{ childrenOf(current.name).length }} datasets inside
                      </label>
                      <Button type="submit" variant="destructive" :disabled="busy || confirmName !== current.name">Destroy</Button>
                    </form>
                  </section>
                </div>
              </HelpForm>
            </TableCell>
          </TableRow>
        </template>
      </TableBody>
    </Table>
    <p v-else-if="!error" class="p-8 text-center text-muted-foreground">No datasets.</p>
  </Card>
</template>
