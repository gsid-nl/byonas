<script setup lang="ts">
import { Download } from '@lucide/vue'
import { Button } from '@/components/ui/button'
import LogView from './components/LogView.vue'
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { getPackageJob, installPackage, type AptJob } from './api'

// One click instead of "apt install X": byonasd installs one package of its
// own fixed list in the background, and this follows apt until it is done.
// done tells the page to read again what it could not show before.
// label is what the button calls it, when name is not a package; confirm is
// a question to ask first. The slot is what to give apt by hand.
const props = defineProps<{ name: string; label?: string; confirm?: string }>()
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
  if (props.confirm && !window.confirm(props.confirm)) return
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
  <div class="grid gap-2">
    <div class="flex flex-wrap items-end gap-3">
      <Button size="sm" type="button" :disabled="busy" @click="start">
        <Download />{{ busy ? `Installing ${label ?? name}…` : `Install ${label ?? name}` }}
      </Button>
      <span class="text-sm text-muted-foreground">apt installs it in the background; this page goes on once it is there.</span>
    </div>
    <p v-if="error" class="text-sm text-bad" role="alert">{{ error }}</p>
    <p v-if="job && !job.running && !job.ok" class="text-sm text-bad">apt could not install {{ label ?? name }}:</p>
    <LogView v-if="job && (job.running || !job.ok)">{{ tail(job.output) || 'Starting apt…' }}</LogView>
    <p v-if="$slots.default" class="text-sm text-muted-foreground">Or on the NAS, as root: <code class="font-mono text-xs">apt install <slot /></code></p>
  </div>
</template>
