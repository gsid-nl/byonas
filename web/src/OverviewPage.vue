<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { getOverview, Unauthorized, type Overview, type RaidArray } from './api'
import { bytes, clock, uptime } from './format'
import Icon from './Icon.vue'
import UsageBar from './UsageBar.vue'

// The first screen answers one question: is my data safe? Everything else on
// it is there to back up that answer. ZFS is recommended, not required: on a
// machine without it the same screen covers mdadm arrays and filesystems.

const REFRESH_MS = 30_000

const emit = defineEmits<{ unauthorized: [] }>()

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
  <header class="page__head">
    <h1>Overview</h1>
    <div class="actions">
      <span v-if="loadedAt" class="muted small">Updated {{ clock(loadedAt) }}</span>
      <button type="button" :disabled="loading" @click="load"><Icon name="refresh" />Refresh</button>
    </div>
  </header>

  <section v-if="error" class="status status--bad" role="alert">
    <Icon name="cross" class="status__icon" />
    <div>
      <h2>Cannot read the state of this NAS</h2>
      <p>{{ error }}</p>
    </div>
  </section>

  <template v-if="overview">
    <template v-if="!error">
      <section v-if="!overview.safe" class="status status--warn">
        <Icon name="alert" class="status__icon" />
        <div>
          <h2>Your data needs attention.</h2>
          <ul>
            <li v-for="item in overview.attention" :key="item">{{ item }}</li>
          </ul>
        </div>
      </section>
      <section v-else class="status status--ok">
        <Icon name="check" class="status__icon" />
        <div>
          <h2>{{ overview.notes.length ? 'Nothing needs attention.' : 'Your data is safe.' }}</h2>
          <p v-if="!overview.notes.length">All storage is healthy and has room to spare.</p>
        </div>
      </section>
    </template>

    <dl class="facts">
      <div class="fact">
        <dt>Host</dt>
        <dd>{{ overview.system.hostname }}</dd>
      </div>
      <div v-if="overview.system.debian" class="fact">
        <dt>System</dt>
        <dd>Debian {{ overview.system.debian }}</dd>
      </div>
      <div v-if="overview.system.kernel" class="fact">
        <dt>Kernel</dt>
        <dd>{{ overview.system.kernel }}</dd>
      </div>
      <div v-if="overview.apps" class="fact">
        <dt>Apps</dt>
        <dd>{{ overview.apps.running }} of {{ overview.apps.total }} running</dd>
      </div>
      <div class="fact">
        <dt>Up</dt>
        <dd>{{ uptime(overview.system.uptime_seconds) }}</dd>
      </div>
    </dl>

    <div class="grid">
      <section v-if="overview.pools.length" class="card">
        <header class="card__head"><h2>ZFS pools</h2></header>
        <div class="table-wrap">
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
        </div>
      </section>

      <section v-if="overview.arrays.length" class="card">
        <header class="card__head"><h2>RAID arrays</h2></header>
        <div class="table-wrap">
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
                <th scope="row" class="mono">{{ a.name }}</th>
                <td>{{ a.level || 'unknown' }}</td>
                <td>
                  <span :class="['badge', a.state === 'ok' && !a.failed ? 'ok' : 'bad']">{{ a.state }}</span>
                </td>
                <td class="wide">{{ disks(a) }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </section>

      <section v-if="overview.filesystems.length" class="card">
        <header class="card__head"><h2>Filesystems</h2></header>
        <div class="table-wrap">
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
                  <span class="mono">{{ fs.mount }}</span>
                  <span class="sub">{{ fs.type }} on {{ fs.device }}</span>
                </th>
                <td class="wide"><UsageBar :label="fs.mount" :percent="fs.used_percent" :size="fs.size" /></td>
                <td class="num">{{ bytes(fs.free) }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </section>

      <section v-if="!error && overview.notes.length" class="card">
        <header class="card__head"><h2>Good to know</h2></header>
        <div class="card__body">
          <ul class="notes">
            <li v-for="note in overview.notes" :key="note">{{ note }}</li>
          </ul>
        </div>
      </section>
    </div>
  </template>

  <p v-else-if="!error" class="muted">Reading the state of this NAS…</p>
</template>
