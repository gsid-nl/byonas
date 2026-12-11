<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { getOverview, Unauthorized, type Overview, type RaidArray } from './api'
import { bytes, clock, uptime } from './format'
import UsageBar from './UsageBar.vue'

// The first screen answers one question: is my data safe? Everything else on
// it is there to back up that answer. ZFS is recommended, not required: on a
// machine without it the same screen covers mdadm arrays and filesystems.

const REFRESH_MS = 30_000

defineProps<{ user: string }>()
const emit = defineEmits<{ logout: []; unauthorized: [] }>()

const overview = ref<Overview | null>(null)
const error = ref('')
const loadedAt = ref<Date | null>(null)
const loading = ref(false)

let timer: number | undefined
let inflight: AbortController | undefined

async function load() {
  inflight?.abort()
  inflight = new AbortController()
  loading.value = true
  try {
    overview.value = await getOverview(inflight.signal)
    error.value = ''
    loadedAt.value = new Date()
  } catch (e) {
    if ((e as Error).name === 'AbortError') return
    if (e instanceof Unauthorized) {
      emit('unauthorized')
      return
    }
    error.value = (e as Error).message
  } finally {
    loading.value = false
  }
}

function disks(a: RaidArray): string {
  if (!a.disks) return '' // raid0 and linear report no member count
  let s = `${a.working} of ${a.disks}`
  if (a.sync) s += `, ${a.sync} ${a.progress?.toFixed(1)}%`
  return s
}

onMounted(() => {
  load()
  timer = window.setInterval(load, REFRESH_MS)
})
onBeforeUnmount(() => {
  window.clearInterval(timer)
  inflight?.abort()
})
</script>

<template>
  <header class="top">
    <span class="brand">byonas</span>
    <span v-if="overview" class="host">{{ overview.system.hostname }}</span>
    <span class="who">
      {{ user }}
      <button type="button" class="link" @click="emit('logout')">Log out</button>
    </span>
  </header>

  <main>
    <section v-if="error" class="status status--down" role="alert">
      <h1>Cannot read the state of this NAS</h1>
      <p>{{ error }}</p>
    </section>

    <template v-if="overview">
      <template v-if="!error">
        <section v-if="!overview.safe" class="status status--attention">
          <h1>Your data needs attention.</h1>
          <ul>
            <li v-for="item in overview.attention" :key="item">{{ item }}</li>
          </ul>
        </section>
        <section v-else-if="overview.notes.length" class="status status--safe">
          <h1>Nothing needs attention.</h1>
        </section>
        <section v-else class="status status--safe">
          <h1>Your data is safe.</h1>
          <p>All storage is healthy and has room to spare.</p>
        </section>

        <section v-if="overview.notes.length" class="notes">
          <h2>Good to know</h2>
          <ul>
            <li v-for="note in overview.notes" :key="note">{{ note }}</li>
          </ul>
        </section>
      </template>

      <p class="system">
        <span v-if="overview.system.debian">Debian {{ overview.system.debian }}</span>
        <span v-if="overview.system.kernel">kernel {{ overview.system.kernel }}</span>
        <span>up {{ uptime(overview.system.uptime_seconds) }}</span>
      </p>

      <section v-if="overview.pools.length" class="block">
        <h2>ZFS pools</h2>
        <table>
          <thead>
            <tr>
              <th scope="col">Pool</th>
              <th scope="col">Health</th>
              <th scope="col" class="wide">Used</th>
              <th scope="col" class="num">Free</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="pool in overview.pools" :key="pool.name">
              <th scope="row">{{ pool.name }}</th>
              <td>
                <span :class="['badge', pool.health === 'ONLINE' ? 'ok' : 'bad']">{{ pool.health }}</span>
              </td>
              <td class="wide"><UsageBar :label="pool.name" :percent="pool.used_percent" :size="pool.size" /></td>
              <td class="num">{{ bytes(pool.free) }}</td>
            </tr>
          </tbody>
        </table>
      </section>

      <section v-if="overview.arrays.length" class="block">
        <h2>RAID arrays</h2>
        <table>
          <thead>
            <tr>
              <th scope="col">Array</th>
              <th scope="col">Level</th>
              <th scope="col">State</th>
              <th scope="col" class="wide">Disks</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="a in overview.arrays" :key="a.name">
              <th scope="row">{{ a.name }}</th>
              <td>{{ a.level || 'unknown' }}</td>
              <td>
                <span :class="['badge', a.state === 'ok' && !a.failed ? 'ok' : 'bad']">{{ a.state }}</span>
              </td>
              <td class="wide">{{ disks(a) }}</td>
            </tr>
          </tbody>
        </table>
      </section>

      <section v-if="overview.filesystems.length" class="block">
        <h2>Filesystems</h2>
        <table>
          <thead>
            <tr>
              <th scope="col">Mounted on</th>
              <th scope="col" class="wide">Used</th>
              <th scope="col" class="num">Free</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="fs in overview.filesystems" :key="fs.mount">
              <th scope="row">
                {{ fs.mount }}
                <span class="sub">{{ fs.type }} on {{ fs.device }}</span>
              </th>
              <td class="wide"><UsageBar :label="fs.mount" :percent="fs.used_percent" :size="fs.size" /></td>
              <td class="num">{{ bytes(fs.free) }}</td>
            </tr>
          </tbody>
        </table>
      </section>
    </template>

    <p v-else-if="!error" class="loading">Reading the state of this NAS…</p>
  </main>

  <footer class="foot">
    <span v-if="loadedAt">Updated {{ clock(loadedAt) }}</span>
    <button type="button" :disabled="loading" @click="load">Refresh</button>
  </footer>
</template>
