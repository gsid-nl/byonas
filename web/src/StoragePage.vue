<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { getDisks, getPools, scrub, Unauthorized, type Disk, type Scan, type ZPool } from './api'
import { ago, bytes } from './format'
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
import { useLive } from './live'
import SubTabs from './SubTabs.vue'
import { useTab } from './nav'

// Pools in detail: layout, errors and scrubs. A scrub reads every block and
// checks it against its checksum, repairing from the other copies: the
// routine that keeps a pool's data trustworthy.

const emit = defineEmits<{ unauthorized: [] }>()

const pools = ref<ZPool[] | null>(null)
const disks = ref<Disk[]>([])
const error = ref('')
const busy = ref('')
const creating = ref(false)
const growing = ref('')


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

const running = (s?: Scan) => s?.state === 'SCANNING'
const usedPercent = (p: ZPool) => (p.size ? Math.floor((p.alloc * 100) / p.size) : 0)
const progress = (s: Scan) => (s.to_examine ? Math.floor((s.examined * 100) / s.to_examine) : 0)

function scanText(s?: Scan): string {
  if (!s) return 'Never scrubbed.'
  const what = s.function === 'RESILVER' ? 'Resilver' : 'Scrub'
  if (s.state === 'SCANNING') return `${what} running: ${progress(s)}% done${s.paused ? ' (paused)' : ''}.`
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

function changed() {
  creating.value = false
  growing.value = ''
  load()
  loadDisks()
}

const tab = useTab('storage', ['pools', 'datasets'] as const)

// Every 5 s: a scrub or resilver moves along.
useLive(load, 5_000)
onMounted(loadDisks)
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

          <Notice v-if="p.message" kind="warn">{{ p.message }} <template v-if="p.action">{{ p.action }}</template></Notice>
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

          <div class="grid gap-2">
            <h3 class="text-xs font-semibold tracking-wider text-muted-foreground uppercase">Made of</h3>
            <VdevTree :vdevs="p.vdevs" :disks="disks" />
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
