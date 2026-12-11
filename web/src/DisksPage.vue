<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { getDisks, startSelfTest, Unauthorized, type Disk, type DiskUse } from './api'
import { ago, bytes, hours } from './format'
import ChoiceHelp from './ChoiceHelp.vue'
import { SELFTEST } from './choices'

// Every physical disk: what it is, what it is used for, and what it says
// about its own health. SMART is read at most every 10 minutes, and a disk
// that is asleep is not woken up for it.

const emit = defineEmits<{ unauthorized: [] }>()

const disks = ref<Disk[] | null>(null)
const error = ref('')
const busy = ref('')

let timer: number | undefined

function fail(e: unknown) {
  if (e instanceof Unauthorized) emit('unauthorized')
  else error.value = (e as Error).message
}

async function load() {
  try {
    disks.value = await getDisks()
    error.value = ''
  } catch (e) {
    fail(e)
  }
}

async function test(d: Disk, kind: 'short' | 'long') {
  busy.value = d.name
  error.value = ''
  try {
    await startSelfTest(d.name, kind)
    await load()
  } catch (e) {
    fail(e)
  } finally {
    busy.value = ''
  }
}

function kind(d: Disk): string {
  const t = d.transport
  const what = d.rotational ? 'hard disk' : 'SSD'
  if (t === 'nvme') return 'NVMe SSD'
  if (t === 'sata' || t === 'sas' || t === 'usb') return `${t.toUpperCase()} ${what}`
  if (t === 'virtio') return 'virtual disk'
  return what
}

function useText(u: DiskUse): string {
  switch (u.kind) {
    case 'pool':
      if (!u.imported) return u.name ? `Belongs to pool ${u.name}, which is not imported` : 'Belongs to a ZFS pool that is not imported'
      if (!u.role) return `In pool ${u.name}`
      if (u.role === 'cache') return `In pool ${u.name}, as cache`
      if (u.role === 'logs') return `In pool ${u.name}, as log device`
      if (u.role === 'spares') return `In pool ${u.name}, as spare`
      return `In pool ${u.name}, part of ${u.role}`
    case 'array':
      return `In RAID array ${u.name}`
    case 'mount':
      return `Mounted on ${u.name}`
    case 'swap':
      return 'Swap space'
    default:
      return `${u.name} filesystem, not mounted`
  }
}

type Health = { text: string; cls: string }
function health(d: Disk): Health {
  const s = d.smart
  if (!s || (!s.available && s.standby)) return { text: 'Asleep', cls: '' }
  if (!s.available) return { text: 'No SMART', cls: '' }
  if (!s.passed) return { text: 'Failing', cls: 'bad' }
  if (s.problems.length || (s.last_test && !s.last_test.passed && !s.testing)) return { text: 'Warning', cls: 'warn' }
  return { text: 'Healthy', cls: 'ok' }
}

// How long the disk itself says its self-tests take.
function minutes(n?: number): string {
  if (!n) return ''
  return n < 120 ? `${n} minutes` : `about ${Math.round(n / 60)} hours`
}
function testFacts(d: Disk): Record<string, string[]> {
  const s = d.smart
  const f = (n?: number) => (n ? [`This disk: ${minutes(n)}`] : [])
  return { short: f(s?.short_minutes), long: f(s?.long_minutes) }
}

onMounted(() => {
  load()
  timer = window.setInterval(load, 60_000)
})
onBeforeUnmount(() => window.clearInterval(timer))
</script>

<template>
  <header class="page__head">
    <div>
      <h1>Disks</h1>
      <p>The physical disks in this machine: what each one is used for, and what it reports about its own health (SMART).</p>
    </div>
  </header>

  <p v-if="error" class="error" role="alert">{{ error }}</p>
  <p v-if="disks && !disks.length" class="card empty">No disks found.</p>
  <p v-else-if="!disks && !error" class="muted">Reading the disks…</p>

  <div v-if="disks?.length" class="grid grid--pools">
    <article v-for="d in disks" :key="d.name" class="card">
      <header class="card__head">
        <h2>{{ d.name }}</h2>
        <span :class="['badge', health(d).cls]">{{ health(d).text }}</span>
        <span class="actions muted small">{{ bytes(d.size) }} {{ kind(d) }}</span>
      </header>
      <div class="card__body">
        <p v-if="d.model || d.serial" class="muted small">
          {{ d.model }}<template v-if="d.serial">, serial {{ d.serial }}</template>
        </p>

        <div>
          <h3 class="eyebrow">Used for</h3>
          <ul v-if="d.used_by.length" class="uses">
            <li v-for="u in d.used_by" :key="u.kind + u.name + u.device">{{ useText(u) }}</li>
          </ul>
          <p v-else class="muted">Not in use.</p>
        </div>

        <template v-if="d.smart?.available">
          <dl class="minifacts">
            <div v-if="d.smart.temperature">
              <dt>Temperature</dt>
              <dd>{{ d.smart.temperature }} °C</dd>
            </div>
            <div v-if="d.smart.power_on_hours !== undefined">
              <dt>Powered on</dt>
              <dd>{{ hours(d.smart.power_on_hours) }}</dd>
            </div>
            <div>
              <dt>Last self-test</dt>
              <dd v-if="d.smart.last_test">
                {{ d.smart.last_test.type }}:
                <span :class="d.smart.last_test.passed ? '' : 'bad-text'">{{ d.smart.last_test.status.toLowerCase() }}</span>
              </dd>
              <dd v-else class="muted">none yet</dd>
            </div>
          </dl>

          <ul v-if="d.smart.problems.length" class="error problems">
            <li v-for="p in d.smart.problems" :key="p">{{ p }}</li>
          </ul>
          <p v-if="!d.smart.passed" class="error">The disk itself expects to fail. Copy what only it holds and replace it.</p>

          <div v-if="d.smart.can_test" class="scrub">
            <span v-if="d.smart.testing">Self-test running: {{ d.smart.testing }}% to go.</span>
            <details v-else class="help">
              <summary>Short or long?</summary>
              <ChoiceHelp :topic="SELFTEST" :facts="testFacts(d)" />
            </details>
            <span v-if="!d.smart.testing" class="actions">
              <button type="button" class="compact" :disabled="busy === d.name" :title="minutes(d.smart.short_minutes)" @click="test(d, 'short')">Short test</button>
              <button type="button" class="compact" :disabled="busy === d.name" :title="minutes(d.smart.long_minutes)" @click="test(d, 'long')">Long test</button>
            </span>
          </div>
          <p v-if="d.smart.standby" class="muted small">Asleep now; these are the values from {{ ago(d.smart.read) }}.</p>
        </template>
        <p v-else-if="d.smart?.standby" class="muted">Asleep; byonas does not wake it up just to read its health.</p>
        <p v-else class="muted small">
          This disk gives no health reports<template v-if="d.smart?.error">: {{ d.smart.error }}</template>. Virtual disks and
          some USB enclosures do not.
        </p>

        <p v-if="d.id" class="mono muted small">{{ d.id }}</p>
      </div>
    </article>
  </div>
</template>
