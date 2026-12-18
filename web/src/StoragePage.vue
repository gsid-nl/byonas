<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { clearPool, expandPool, getDisks, getPools, getPoolSchedules, scrub, stopRemoval, Unauthorized, type Disk, type PoolSchedule as Schedule, type Scan, type Vdev, type ZPool } from './api'
import { ago, bytes, duration } from './format'
import { diskOf, findVdev, identity, leaves, troubled } from './pooldisks'
import { CircleCheck, Plus } from '@lucide/vue'
import { Button } from '@/components/ui/button'
import { Card, CardAction, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import Notice from './components/Notice.vue'
import PageHead from './components/PageHead.vue'
import StateBadge from './components/StateBadge.vue'
import UsageBar from './UsageBar.vue'
import DatasetsPanel from './DatasetsPanel.vue'
import VdevTree from './VdevTree.vue'
import PoolCreate from './PoolCreate.vue'
import PoolGrow from './PoolGrow.vue'
import PoolSchedule from './PoolSchedule.vue'
import PoolRemove from './PoolRemove.vue'
import PoolSettings from './PoolSettings.vue'
import { useLive } from './live'
import SubTabs from './SubTabs.vue'
import { useTab } from './nav'

// Pools in detail: layout, errors and scrubs. A scrub reads every block and
// checks it against its checksum, repairing from the other copies: the
// routine that keeps a pool's data trustworthy.

const emit = defineEmits<{ unauthorized: [] }>()

const pools = ref<ZPool[] | null>(null)
const disks = ref<Disk[]>([])
const schedules = ref<Schedule[]>([])
const error = ref('')
const busy = ref('')
const creating = ref(false)
const growing = ref('')
// The disk or group being taken out of a pool, chosen in its tree.
const removing = ref<{ pool: string; guid: string } | null>(null)
// The pool a zpool clear runs for, and what it said.
const clearing = ref('')
const cleared = ref<Record<string, string>>({})


function fail(e: unknown) {
  if (e instanceof Unauthorized) emit('unauthorized')
  else error.value = (e as Error).message
}

async function load() {
  try {
    pools.value = await getPools()
    error.value = ''
  } catch (e) {
    fail(e)
  }
}

async function toggleScrub(pool: ZPool, stop: boolean) {
  busy.value = pool.name
  error.value = ''
  try {
    await scrub(pool.name, stop)
    await load()
  } catch (e) {
    fail(e)
  } finally {
    busy.value = ''
  }
}

// zpool clear: forget the errors, and let a SUSPENDED pool go on. byonasd
// answers within 20 s, also when ZFS keeps waiting for the disks.
async function clear(pool: ZPool) {
  clearing.value = pool.name
  cleared.value = { ...cleared.value, [pool.name]: '' }
  try {
    await clearPool(pool.name)
    await load()
  } catch (e) {
    if (e instanceof Unauthorized) emit('unauthorized')
    else cleared.value = { ...cleared.value, [pool.name]: (e as Error).message }
  } finally {
    clearing.value = ''
  }
}

// The group or disk that is leaving its pool: ZFS copies its data to the
// rest of the pool first.
const leaving = (p: ZPool) => (p.removal?.state === 'SCANNING' ? p.removal : undefined)
function removalText(p: ZPool): string {
  const r = p.removal!
  const v = p.vdevs.find((x) => x.removing)
  const pct = r.to_copy ? Math.min(100, Math.floor((r.copied * 100) / r.to_copy)) : 0
  const spent = Date.now() / 1000 - r.start
  const togo = spent >= 30 && r.copied && r.copied < r.to_copy ? `, about ${duration(((r.to_copy - r.copied) * spent) / r.copied)} to go` : ''
  return `Moving the data off ${v?.name ?? 'a group'} before it leaves the pool: ${pct}% done${togo}.`
}
async function stopLeaving(pool: ZPool) {
  busy.value = pool.name
  error.value = ''
  try {
    await stopRemoval(pool.name)
    await load()
  } catch (e) {
    fail(e)
  } finally {
    busy.value = ''
  }
}
// After bigger disks replaced smaller ones with autoexpand off: take the
// space they have over what the pool uses.
async function expand(pool: ZPool) {
  busy.value = pool.name
  error.value = ''
  try {
    await expandPool(pool.name)
    await load()
  } catch (e) {
    fail(e)
  } finally {
    busy.value = ''
  }
}

const removingIn = (p: ZPool) => (removing.value?.pool === p.name ? findVdev(p, removing.value.guid) : undefined)
function removed() {
  removing.value = null
  changed()
}

const running = (s?: Scan) => s?.state === 'SCANNING'
const usedPercent = (p: ZPool) => (p.size ? Math.floor((p.alloc * 100) / p.size) : 0)
// As zpool counts it: what has been issued (read and checked, or written)
// of what is to be examined.
const done = (s: Scan) => s.issued || s.examined
const progress = (s: Scan) => (s.to_examine ? Math.min(100, Math.floor((done(s) * 100) / s.to_examine)) : 0)

// left estimates the time to go from the pace since this pass started.
function left(s: Scan): string {
  const spent = Date.now() / 1000 - (s.pass_start || s.start)
  const d = done(s)
  if (s.paused || spent < 30 || !d || d >= s.to_examine) return ''
  return `, about ${duration(((s.to_examine - d) * spent) / d)} to go`
}

function scanText(s?: Scan): string {
  if (!s) return 'Never scrubbed.'
  const what = s.function === 'RESILVER' ? 'Resilver' : 'Scrub'
  if (s.state === 'SCANNING') return `${what} running: ${progress(s)}% done${s.paused ? ' (paused)' : left(s)}.`
  if (s.state === 'CANCELED') return `${what} stopped ${ago(s.end || s.start)}.`
  const found = s.errors ? `found ${s.errors} errors` : 'no errors'
  return `${what} finished ${ago(s.end)}, ${found}.`
}

// The disks name each pool's members and offer the free ones for a new or
// a bigger pool; the page works without them.
function loadDisks() {
  getDisks()
    .then((d) => (disks.value = d))
    .catch(() => {})
}

// How often each pool is scrubbed and trimmed: read on opening and after a
// change, not every 5 s (it asks zfs and lsblk about every pool).
function loadSchedules() {
  getPoolSchedules()
    .then((s) => (schedules.value = s))
    .catch((e) => {
      if (e instanceof Unauthorized) emit('unauthorized')
    })
}
const scheduleOf = (p: ZPool) => schedules.value.find((s) => s.pool === p.name)

function changed() {
  creating.value = false
  growing.value = ''
  load()
  loadDisks()
  loadSchedules()
}

// The disks of a SUSPENDED pool, each connected or not: ZFS itself may
// still call a disk that is gone ONLINE.
const members = (p: ZPool) => leaves(p.vdevs).filter((v) => v.type === 'disk')
const backAgain = (v: Vdev) => !!diskOf(v, disks.value)

const tab = useTab('storage', ['pools', 'datasets'] as const)

// Every 5 s: a scrub or resilver moves along.
useLive(load, 5_000)
onMounted(() => {
  loadDisks()
  loadSchedules()
})
</script>

<template>
  <PageHead title="Storage">
    <p class="text-muted-foreground">
      A pool joins disks into one storage space; how they are joined decides how many may fail. Datasets are folders inside a pool, each with its own
      settings and snapshots, sharing the pool's space.
    </p>
    <template v-if="tab === 'pools'" #actions>
      <Button variant="outline" size="lg" :disabled="creating" @click="creating = true"><Plus />New pool</Button>
    </template>
  </PageHead>

  <SubTabs
    page="storage"
    :current="tab"
    :tabs="[
      { id: 'pools', label: 'Pools', count: pools?.length },
      { id: 'datasets', label: 'Datasets and snapshots' },
    ]"
  />

  <Notice v-if="error" kind="bad">{{ error }}</Notice>

  <template v-if="tab === 'pools'">
    <PoolCreate v-if="creating" :disks="disks" @done="changed" @cancel="creating = false" @unauthorized="emit('unauthorized')" />

    <Card v-if="pools && !pools.length && !creating">
      <CardContent class="text-muted-foreground">There are no ZFS pools on this machine yet: New pool makes one.</CardContent>
    </Card>

    <div v-if="pools?.length" class="grid grid-cols-[repeat(auto-fill,minmax(min(100%,28rem),1fr))] items-start gap-6">
      <Card v-for="p in pools" :key="p.name" class="gap-0">
        <CardHeader class="border-b">
          <CardTitle class="flex flex-wrap items-center gap-2.5 text-lg font-semibold">
            {{ p.name }} <StateBadge :kind="p.health === 'ONLINE' ? 'ok' : 'bad'">{{ p.health }}</StateBadge>
          </CardTitle>
          <CardAction class="flex items-center gap-3">
            <span class="text-sm whitespace-nowrap text-muted-foreground">{{ bytes(p.free) }} free</span>
            <Button v-if="growing !== p.name" variant="outline" size="sm" @click="growing = p.name"><Plus />Add disks</Button>
          </CardAction>
        </CardHeader>
        <PoolGrow v-if="growing === p.name" :pool="p" :disks="disks" @done="changed" @cancel="growing = ''" @unauthorized="emit('unauthorized')" />
        <CardContent class="grid gap-4 pt-4">
          <UsageBar :label="p.name" :percent="usedPercent(p)" :size="p.size" />
          <p v-if="p.layout">{{ p.layout }}</p>
          <div v-if="p.expandsize > 0 && p.health !== 'SUSPENDED'" class="flex flex-wrap items-center justify-between gap-3">
            <span>The disks have {{ bytes(p.expandsize) }} more than the pool uses: bigger disks took the place of smaller ones.</span>
            <Button size="sm" :disabled="busy === p.name" @click="expand(p)">Use the full space</Button>
          </div>

          <Notice v-if="p.health === 'SUSPENDED'" kind="bad">
            <div class="grid gap-2">
              <p>
                ZFS stopped this pool because it lost more disks than it can miss. What uses it waits. Connect the disks again, then resume the pool: it goes
                on where it was.
              </p>
              <ul class="grid gap-1">
                <li v-for="v in members(p)" :key="v.guid ?? v.name">
                  <strong>{{ backAgain(v) ? 'Connected' : 'Missing' }}:</strong>
                  {{ identity(v, disks) || (v.path ?? v.name).split('/').pop() }}<template v-if="backAgain(v)"> (disk {{ diskOf(v, disks)?.name }})</template>
                </li>
              </ul>
              <div class="flex flex-wrap items-center gap-3">
                <Button size="sm" :disabled="clearing === p.name" @click="clear(p)">{{ clearing === p.name ? 'Waiting for ZFS…' : 'Resume pool' }}</Button>
                <span v-if="clearing === p.name" class="text-sm">This takes up to 20 seconds.</span>
              </div>
              <p v-if="cleared[p.name]">{{ cleared[p.name] }}</p>
            </div>
          </Notice>
          <Notice v-else-if="p.message" kind="warn">{{ p.message }} <template v-if="p.action">{{ p.action }}</template></Notice>
          <div v-if="p.health !== 'SUSPENDED' && troubled(p.vdevs)" class="flex flex-wrap items-center justify-between gap-3">
            <span class="text-sm">Once the cause is gone, such as a loose cable or a disk that is back, ZFS can forget the errors and try the disks again.</span>
            <Button variant="outline" size="sm" :disabled="clearing === p.name" @click="clear(p)">{{ clearing === p.name ? 'Working…' : 'Clear errors' }}</Button>
            <p v-if="cleared[p.name]" class="text-sm text-bad">{{ cleared[p.name] }}</p>
          </div>
          <Notice v-if="p.errors" kind="bad">
            Permanent data errors: <code class="font-mono text-xs">zpool status -v {{ p.name }}</code> lists the damaged files.
          </Notice>

          <div class="flex flex-wrap items-center justify-between gap-3">
            <span>{{ scanText(p.scan) }}</span>
            <Button
              v-if="running(p.scan) && p.scan?.function === 'SCRUB'"
              variant="outline"
              size="sm"
              :disabled="busy === p.name"
              @click="toggleScrub(p, true)"
            >
              Stop scrub
            </Button>
            <Button v-else-if="!running(p.scan)" variant="outline" size="sm" :disabled="busy === p.name" @click="toggleScrub(p, false)">
              <CircleCheck />Scrub now
            </Button>
          </div>

          <div v-if="leaving(p)" class="flex flex-wrap items-center justify-between gap-3">
            <span>{{ removalText(p) }}</span>
            <Button variant="outline" size="sm" :disabled="busy === p.name" @click="stopLeaving(p)">Stop</Button>
          </div>

          <div v-if="scheduleOf(p)" class="grid gap-2">
            <h3 class="text-xs font-semibold tracking-wider text-muted-foreground uppercase">Schedule</h3>
            <PoolSchedule :schedule="scheduleOf(p)!" @changed="loadSchedules" @unauthorized="emit('unauthorized')" />
          </div>

          <div v-if="p.health !== 'SUSPENDED'" class="grid gap-2">
            <h3 class="text-xs font-semibold tracking-wider text-muted-foreground uppercase">Settings</h3>
            <PoolSettings :pool="p" :ssd="!!scheduleOf(p)?.ssd" @changed="load" @unauthorized="emit('unauthorized')" />
          </div>

          <div class="grid gap-2">
            <h3 class="text-xs font-semibold tracking-wider text-muted-foreground uppercase">Made of</h3>
            <VdevTree :vdevs="p.vdevs" :disks="disks" :pool="p" @remove="(v) => (removing = { pool: p.name, guid: v.guid! })" />
            <PoolRemove
              v-if="removingIn(p)"
              :key="removing!.guid"
              :pool="p"
              :vdev="removingIn(p)!"
              :disks="disks"
              @done="removed"
              @cancel="removing = null"
              @unauthorized="emit('unauthorized')"
            />
          </div>
        </CardContent>
      </Card>
    </div>
  </template>

  <template v-else>
    <DatasetsPanel v-if="pools?.length" @unauthorized="emit('unauthorized')" />
    <Card v-else-if="pools">
      <CardContent class="text-muted-foreground">Datasets live in a pool, and there is none yet: Pools, New pool makes one.</CardContent>
    </Card>
  </template>
</template>
