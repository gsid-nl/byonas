<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { getDisks, getPools, scrub, Unauthorized, type Disk, type Scan, type ZPool } from './api'
import { ago, bytes } from './format'
import Icon from './Icon.vue'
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
  <header class="page__head">
    <div>
      <h1>Storage</h1>
      <p>
        A pool joins disks into one storage space; how they are joined decides how many may fail. Datasets are
        folders inside a pool, each with its own settings and snapshots, sharing the pool's space.
      </p>
    </div>
    <div v-if="tab === 'pools'" class="actions">
      <button type="button" :disabled="creating" @click="creating = true"><Icon name="plus" />New pool</button>
    </div>
  </header>

  <SubTabs
    page="storage"
    :current="tab"
    :tabs="[
      { id: 'pools', label: 'Pools', count: pools?.length },
      { id: 'datasets', label: 'Datasets and snapshots' },
    ]"
  />

  <p v-if="error" class="error" role="alert">{{ error }}</p>

  <template v-if="tab === 'pools'">
    <PoolCreate v-if="creating" :disks="disks" @done="changed" @cancel="creating = false" @unauthorized="emit('unauthorized')" />

    <p v-if="pools && !pools.length && !creating" class="card empty">There are no ZFS pools on this machine yet: New pool makes one.</p>

    <div v-if="pools?.length" class="cards cards--pools">
      <article v-for="p in pools" :key="p.name" class="card">
        <header class="card__head">
          <h2>{{ p.name }}</h2>
          <span :class="['badge', p.health === 'ONLINE' ? 'ok' : 'bad']">{{ p.health }}</span>
          <span class="actions">
            <span class="muted small">{{ bytes(p.free) }} free</span>
            <button v-if="growing !== p.name" type="button" class="compact" @click="growing = p.name"><Icon name="plus" />Add disks</button>
          </span>
        </header>
        <PoolGrow v-if="growing === p.name" :pool="p" :disks="disks" @done="changed" @cancel="growing = ''" @unauthorized="emit('unauthorized')" />
        <div class="card__body">
          <UsageBar :label="p.name" :percent="usedPercent(p)" :size="p.size" />
          <p v-if="p.layout">{{ p.layout }}</p>

          <p v-if="p.message" class="callout callout--warn">{{ p.message }} <span v-if="p.action">{{ p.action }}</span></p>
          <p v-if="p.errors" class="error">Permanent data errors: <code>zpool status -v {{ p.name }}</code> lists the damaged files.</p>

          <div class="scrub">
            <span>{{ scanText(p.scan) }}</span>
            <button
              v-if="running(p.scan) && p.scan?.function === 'SCRUB'"
              type="button"
              class="compact"
              :disabled="busy === p.name"
              @click="toggleScrub(p, true)"
            >
              Stop scrub
            </button>
            <button v-else-if="!running(p.scan)" type="button" class="compact" :disabled="busy === p.name" @click="toggleScrub(p, false)">
              <Icon name="check" />Scrub now
            </button>
          </div>

          <div>
            <h3 class="eyebrow">Made of</h3>
            <VdevTree :vdevs="p.vdevs" :disks="disks" />
          </div>
        </div>
      </article>
    </div>
  </template>

  <template v-else>
    <DatasetsPanel v-if="pools?.length" @unauthorized="emit('unauthorized')" />
    <p v-else-if="pools" class="card empty">Datasets live in a pool, and there is none yet: Pools, New pool makes one.</p>
  </template>
</template>
