<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { getPackageJob, installPackage, type AptJob } from './api'
import Icon from './Icon.vue'

// One click instead of "apt install X": byonasd installs one package of its
// own fixed list in the background, and this follows apt until it is done.
// done tells the page to read again what it could not show before.
// label is what the button calls it, when name is not a package.
const props = defineProps<{ name: string; label?: string }>()
const emit = defineEmits<{ done: [] }>()

const busy = ref(false)
const error = ref('')
const job = ref<AptJob | null>(null)
let timer: number | undefined
let stopped = false

const mine = (j: AptJob | Record<string, never>): j is AptJob => 'what' in j && j.what === `install:${props.name}`
const tail = (s: string) => s.split('\n').slice(-12).join('\n')

async function follow() {
  try {
    const j = await getPackageJob()
    if (!mine(j)) return
    job.value = j
    busy.value = j.running
    if (j.running) {
      if (!stopped) timer = window.setTimeout(follow, 1500)
    } else if (j.ok) {
      emit('done')
    }
  } catch (e) {
    busy.value = false
    error.value = (e as Error).message
  }
}

async function start() {
  busy.value = true
  error.value = ''
  job.value = null
  try {
    await installPackage(props.name)
    timer = window.setTimeout(follow, 800)
  } catch (e) {
    busy.value = false
    error.value = (e as Error).message
  }
}

// A reload during the install picks it up again.
onMounted(async () => {
  try {
    const j = await getPackageJob()
    if (mine(j) && j.running) {
      job.value = j
      busy.value = true
      timer = window.setTimeout(follow, 1500)
    }
  } catch {
    // the button still works; start shows the error
  }
})
onBeforeUnmount(() => {
  stopped = true
  window.clearTimeout(timer)
})
</script>

<template>
  <div class="install">
    <div class="form-row">
      <button type="button" class="primary compact" :disabled="busy" @click="start">
        <Icon name="download" />{{ busy ? `Installing ${label ?? name}…` : `Install ${label ?? name}` }}
      </button>
      <span class="muted small">apt installs it in the background; this page goes on once it is there.</span>
    </div>
    <p v-if="error" class="error small" role="alert">{{ error }}</p>
    <p v-if="job && !job.running && !job.ok" class="bad-text small">apt could not install {{ label ?? name }}:</p>
    <pre v-if="job && (job.running || !job.ok)" class="console">{{ tail(job.output) || 'Starting apt…' }}</pre>
    <p class="muted small">Or on the NAS, as root: <code>apt install <slot /></code></p>
  </div>
</template>
