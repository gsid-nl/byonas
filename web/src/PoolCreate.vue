<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { createPool, Unauthorized, type Disk } from './api'
import { ATIME, COMPRESSION, LAYOUTS, SNAPSHOTS } from './choices'
import { bytes } from './format'
import ChoicePicker from './ChoicePicker.vue'
import HelpForm from './HelpForm.vue'
import HelpSection from './HelpSection.vue'
import DiskPicker from './DiskPicker.vue'

// A new pool on free disks: which disks, how they are joined, and the
// settings its datasets start with.
const props = defineProps<{ disks: Disk[] }>()
const emit = defineEmits<{ done: []; cancel: []; unauthorized: [] }>()

const STANDARD = 'hourly=24,daily=14,weekly=8,monthly=12'
const MIN: Record<string, number> = { stripe: 1, mirror: 2, raidz1: 3, raidz2: 4, raidz3: 5 }
const PARITY: Record<string, number> = { raidz1: 1, raidz2: 2, raidz3: 3 }

const name = ref('')
const chosen = ref<string[]>([])
const layout = ref('mirror')
const compression = ref('lz4')
const atime = ref('off')
const snapshots = ref('standard')
const sure = ref(false)
const busy = ref(false)
const error = ref('')

const free = computed(() => props.disks.filter((d) => !d.used_by.length))
const n = computed(() => chosen.value.length)
const smallest = computed(() => Math.min(...props.disks.filter((d) => chosen.value.includes(d.name)).map((d) => d.size)))

const disabled = computed(() => {
  const out: Record<string, string> = {}
  for (const [l, min] of Object.entries(MIN)) {
    if (n.value < min) out[l] = `Needs at least ${min} disks`
    else if (l === 'mirror' && n.value % 2) out[l] = 'Needs an even number of disks'
  }
  return out
})

// What each layout gives with the chosen disks.
const facts = computed(() => {
  const out: Record<string, string[]> = {}
  if (!n.value) return out
  const space = (k: number) => `About ${bytes(k * smallest.value)} usable`
  for (const l of Object.keys(MIN)) {
    if (disabled.value[l]) continue
    if (l === 'stripe') out[l] = ['None may fail', space(n.value)]
    else if (l === 'mirror') out[l] = [n.value === 2 ? '1 may fail' : `1 per pair may fail (${n.value / 2} pairs)`, space(n.value / 2)]
    else out[l] = [`Any ${PARITY[l]} may fail`, space(n.value - PARITY[l])]
  }
  return out
})

// A layout that does not fit the disks makes way for one that does.
watch(n, (k) => {
  if (!disabled.value[layout.value]) return
  layout.value = k <= 1 ? 'stripe' : k === 2 ? 'mirror' : k <= 4 ? 'raidz1' : 'raidz2'
})

const ready = computed(() => name.value.trim() && n.value && !disabled.value[layout.value] && sure.value)

async function create() {
  busy.value = true
  error.value = ''
  try {
    await createPool({
      name: name.value.trim(),
      layout: layout.value,
      disks: chosen.value,
      compression: compression.value,
      atime: atime.value,
      snapshots: snapshots.value === 'standard' ? STANDARD : 'off',
    })
    emit('done')
  } catch (e) {
    if (e instanceof Unauthorized) emit('unauthorized')
    else error.value = (e as Error).message
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <section class="card">
    <header class="card__head">
      <h2>New pool</h2>
      <div class="actions">
        <button type="button" class="ghost compact" @click="emit('cancel')">Cancel</button>
      </div>
    </header>
    <form class="card__body" @submit.prevent="create">
      <HelpForm>
        <template #intro>
          <p>A pool joins disks into one storage space; how they are joined decides how many may fail, and how much space you get.</p>
          <p class="muted">Compression, access times and snapshots are what every dataset in the pool starts with; each can be changed later, per dataset.</p>
        </template>

        <HelpSection title="Name">
          <label class="field">
            Name
            <input v-model="name" required pattern="[A-Za-z][A-Za-z0-9_.:\-]*" maxlength="64" placeholder="for example: tank" spellcheck="false" />
            <span v-if="name.trim()" class="muted small">Mounted on /{{ name.trim() }}</span>
          </label>
          <template #help>
            <p>The pool is mounted on /name, and its datasets in folders under it.</p>
            <p class="muted">Letters, digits and _ . : -, starting with a letter. Renaming later means exporting the pool and importing it under the new name, with everything that uses its folders stopped.</p>
          </template>
        </HelpSection>

        <DiskPicker v-model="chosen" :disks="free" />

        <ChoicePicker v-model="layout" :topic="LAYOUTS" label="Layout" name="layout" cards :facts="facts" :disabled="disabled" />

        <ChoicePicker v-model="compression" :topic="COMPRESSION" label="Compression" name="compression" :only="['lz4', 'zstd', 'off']" />
        <ChoicePicker v-model="atime" :topic="ATIME" label="Access times" name="atime" />
        <ChoicePicker v-model="snapshots" :topic="SNAPSHOTS" label="Automatic snapshots" name="snapshots" :only="['standard', 'off']" />

        <pre v-if="error" class="error console">{{ error }}</pre>
        <div class="form-row">
          <label v-if="n" class="check">
            <input v-model="sure" type="checkbox" /> Erase everything on {{ chosen.join(', ') }}
          </label>
          <button type="submit" class="primary" :disabled="!ready || busy">{{ busy ? 'Creating…' : 'Create pool' }}</button>
        </div>
      </HelpForm>
    </form>
  </section>
</template>
