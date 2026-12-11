<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { getOverview, type Overview } from './api'
import { bytes, clock, uptime } from './format'

// The first screen answers one question: is my data safe? Everything else on
// it is there to back up that answer.

const REFRESH_MS = 30_000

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
    error.value = (e as Error).message
  } finally {
    loading.value = false
  }
}

function healthClass(health: string): string {
  return health === 'ONLINE' ? 'ok' : 'bad'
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
  </header>

  <main>
    <section v-if="error" class="status status--down" role="alert">
      <h1>Cannot read the state of this NAS</h1>
      <p>{{ error }}</p>
    </section>

    <template v-if="overview">
      <section v-if="!error" :class="['status', overview.safe ? 'status--safe' : 'status--attention']">
        <h1 v-if="overview.safe">Your data is safe.</h1>
        <h1 v-else>Your data needs attention.</h1>
        <p v-if="overview.safe">All pools are healthy and have room to spare.</p>
        <ul v-else>
          <li v-for="item in overview.attention" :key="item">{{ item }}</li>
        </ul>
      </section>

      <p class="system">
        <span v-if="overview.system.debian">Debian {{ overview.system.debian }}</span>
        <span v-if="overview.system.kernel">kernel {{ overview.system.kernel }}</span>
        <span>up {{ uptime(overview.system.uptime_seconds) }}</span>
      </p>

      <section v-if="overview.pools.length" class="pools">
        <h2>Pools</h2>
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
              <td><span :class="['badge', healthClass(pool.health)]">{{ pool.health }}</span></td>
              <td class="wide">
                <div
                  class="bar"
                  role="meter"
                  :aria-valuenow="pool.used_percent"
                  aria-valuemin="0"
                  aria-valuemax="100"
                  :aria-label="`${pool.name} used`"
                >
                  <div :class="['bar__fill', { 'bar__fill--full': pool.used_percent >= 80 }]" :style="{ width: `${pool.used_percent}%` }" />
                </div>
                <span class="bar__text">{{ pool.used_percent }}% of {{ bytes(pool.size) }}</span>
              </td>
              <td class="num">{{ bytes(pool.free) }}</td>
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
