<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { getPools, scrub, Unauthorized, type Scan, type ZPool } from './api'
import { ago, bytes } from './format'
import UsageBar from './UsageBar.vue'
import DatasetsPanel from './DatasetsPanel.vue'
import VdevTree from './VdevTree.vue'

// Pools in detail: layout, errors and scrubs. A scrub reads every block and
// checks it against its checksum, repairing from the other copies: the
// routine that keeps a pool's data trustworthy.

const emit = defineEmits<{ unauthorized: [] }>()

const pools = ref<ZPool[] | null>(null)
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
  timer = window.setInterval(load, 15_000)
})
onBeforeUnmount(() => window.clearInterval(timer))
</script>

<template>
  <section class="block">
    <h2>ZFS pools</h2>
    <p v-if="error" class="login__error" role="alert">{{ error }}</p>
    <p v-if="pools && !pools.length" class="muted">There are no ZFS pools on this machine.</p>

    <article v-for="p in pools ?? []" :key="p.name" class="pool">
      <header class="pool__head">
        <h3>{{ p.name }}</h3>
        <span :class="['badge', p.health === 'ONLINE' ? 'ok' : 'bad']">{{ p.health }}</span>
        <span class="muted">{{ bytes(p.free) }} free of {{ bytes(p.size) }}</span>
      </header>
      <UsageBar :label="p.name" :percent="usedPercent(p)" :size="p.size" />

      <p v-if="p.message" class="pool__msg">{{ p.message }} <span v-if="p.action">{{ p.action }}</span></p>
      <p v-if="p.errors" class="pool__msg">Permanent data errors: <code>zpool status -v {{ p.name }}</code> lists the damaged files.</p>

      <div class="pool__scrub">
        <span>{{ scanText(p.scan) }}</span>
        <button v-if="running(p.scan) && p.scan?.function === 'SCRUB'" type="button" :disabled="busy === p.name" @click="toggleScrub(p, true)">
          Stop scrub
        </button>
        <button v-else-if="!running(p.scan)" type="button" :disabled="busy === p.name" @click="toggleScrub(p, false)">
          Scrub now
        </button>
      </div>

      <h4>Layout</h4>
      <VdevTree :vdevs="p.vdevs" />
    </article>
  </section>

  <DatasetsPanel v-if="pools?.length" @unauthorized="emit('unauthorized')" />
</template>
