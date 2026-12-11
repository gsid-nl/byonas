<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { getDisks, getPools, scrub, Unauthorized, type Disk, type Scan, type ZPool } from './api'
import { ago, bytes } from './format'
import Icon from './Icon.vue'
import UsageBar from './UsageBar.vue'
import DatasetsPanel from './DatasetsPanel.vue'
import VdevTree from './VdevTree.vue'
import ChoiceHelp from './ChoiceHelp.vue'
import { dataDisks, layoutFacts, layoutKind, LAYOUTS, NOZFS } from './choices'

// Pools in detail: layout, errors and scrubs. A scrub reads every block and
// checks it against its checksum, repairing from the other copies: the
// routine that keeps a pool's data trustworthy.

const emit = defineEmits<{ unauthorized: [] }>()

const pools = ref<ZPool[] | null>(null)
const disks = ref<Disk[]>([])
const error = ref('')
const busy = ref('')

let timer: number | undefined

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

onMounted(() => {
  load()
  // Only to name the disks in each pool's layout; the page works without.
  getDisks()
    .then((d) => (disks.value = d))
    .catch(() => {})
  timer = window.setInterval(load, 15_000)
})
onBeforeUnmount(() => window.clearInterval(timer))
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
  </header>

  <p v-if="error" class="error" role="alert">{{ error }}</p>
  <section v-if="pools && !pools.length" class="card">
    <p class="empty">There are no ZFS pools on this machine.</p>
    <div class="card__body">
      <ChoiceHelp :topic="NOZFS" heading />
    </div>
  </section>

  <div v-if="pools?.length" class="grid grid--pools">
    <article v-for="p in pools" :key="p.name" class="card">
      <header class="card__head">
        <h2>{{ p.name }}</h2>
        <span :class="['badge', p.health === 'ONLINE' ? 'ok' : 'bad']">{{ p.health }}</span>
        <span class="actions muted small">{{ bytes(p.free) }} free</span>
      </header>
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

        <details class="help">
          <summary>Compare layouts</summary>
          <ChoiceHelp :topic="LAYOUTS" :current="layoutKind(p.vdevs)" current-label="this pool" :facts="layoutFacts(dataDisks(p.vdevs))" />
        </details>
      </div>
    </article>
  </div>

  <DatasetsPanel v-if="pools?.length" @unauthorized="emit('unauthorized')" />
</template>
