<script setup lang="ts">
import { Download, RotateCw } from '@lucide/vue'
import { Button } from '@/components/ui/button'
import { Card, CardAction, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { computed, ref } from 'vue'
import { checkByonas, getByonas, getPackageJob, setByonasAuto, Unauthorized, updateByonas, type AptJob, type ByonasStatus } from './api'
import ChoicePicker from './ChoicePicker.vue'
import { BYONAS_CHECK } from './choices'
import LogView from './components/LogView.vue'
import Notice from './components/Notice.vue'
import { ago } from './format'
import { useLive } from './live'

// byonas's own updates: a newer signed release, and the button that installs
// it. Half way byonasd and byonas-web restart, so the page loses its server
// for a moment; it loads itself again in the new version.

const emit = defineEmits<{ unauthorized: [] }>()

const status = ref<ByonasStatus | null>(null)
const job = ref<AptJob | null>(null)
const busy = ref('')
const error = ref('')
const away = ref(false) // byonas restarts
const updating = ref('') // the version this page asked for

const version = computed(() => (job.value?.what.startsWith('byonas:') ? job.value.what.slice(7) : ''))
const running = computed(() => !!updating.value || (!!version.value && !!job.value?.running))

async function load() {
  try {
    const [s, j] = await Promise.all([getByonas(), getPackageJob()])
    status.value = s
    job.value = 'what' in j ? (j as AptJob) : null
    away.value = false
    // Started from another page, or before this one was loaded again.
    if (version.value && job.value?.running) updating.value = version.value
    if (!updating.value || version.value !== updating.value || job.value?.running) return
    const ok = job.value?.ok
    updating.value = ''
    // The page itself is still the old version.
    if (ok) window.location.reload()
  } catch (e) {
    if (e instanceof Unauthorized) emit('unauthorized')
    else if (running.value) away.value = true
    else error.value = (e as Error).message
  }
}
const live = useLive(load, () => (running.value ? 2_000 : 60_000))

async function step(name: string, fn: () => Promise<void>) {
  busy.value = name
  error.value = ''
  try {
    await fn()
  } catch (e) {
    if (e instanceof Unauthorized) emit('unauthorized')
    else error.value = (e as Error).message
  } finally {
    busy.value = ''
  }
  await live.now()
}

const check = () => step('check', checkByonas)
const setAuto = (v: string) => step('auto', () => setByonasAuto(v === 'on'))
const update = (v: string) =>
  step('update', async () => {
    await updateByonas(v)
    updating.value = v
  })
</script>

<template>
  <Card v-if="status">
    <CardHeader class="border-b">
      <CardTitle class="font-semibold">byonas</CardTitle>
      <CardAction class="flex flex-wrap items-center justify-end gap-3">
        <span class="text-xs text-muted-foreground">{{ status.checked ? `Checked ${ago(status.checked)}` : 'Not checked yet' }}</span>
        <Button variant="outline" size="sm" :disabled="!!busy || running" @click="check"><RotateCw />{{ busy === 'check' ? 'Checking…' : 'Check for updates' }}</Button>
      </CardAction>
    </CardHeader>
    <CardContent class="grid gap-5">
      <Notice v-if="error" kind="bad">{{ error }}</Notice>

      <div v-if="running" class="grid gap-2" role="status">
        <p class="text-sm font-medium">
          {{ away ? 'byonas restarts. This page loads again by itself.' : `Updating byonas to ${updating || version}…` }}
        </p>
        <LogView>{{ job?.what.startsWith('byonas:') && job.output ? job.output : 'Starting…' }}</LogView>
      </div>
      <template v-else>
        <details v-if="version && job && !job.ok" open>
          <summary class="cursor-pointer text-sm font-medium text-bad">The update to byonas {{ version }} failed {{ ago(job.started) }}.</summary>
          <LogView class="mt-2">{{ job.output }}</LogView>
        </details>
        <Notice v-if="status.newest" kind="info" :title="`byonas ${status.newest} is available`">
          <p>
            This NAS runs {{ status.version }}.
            <a class="font-medium text-primary underline-offset-4 hover:underline" :href="status.notes" target="_blank" rel="noopener">What is new</a>
          </p>
          <p>
            Every setting stays as it is. Shares and apps keep running; only byonas itself restarts. The agents on your other machines follow by
            themselves.
          </p>
          <div>
            <Button size="sm" :disabled="!!busy || job?.running" @click="update(status.newest)"><Download />Update byonas</Button>
          </div>
        </Notice>
        <p v-else-if="status.checked && !status.error" class="text-muted-foreground">byonas {{ status.version }} is the newest version.</p>
        <p v-else class="text-muted-foreground">This NAS runs byonas {{ status.version }}.</p>
        <Notice v-if="status.error" kind="warn" title="byonas could not look for a new version">
          <p class="break-words">{{ status.error }}</p>
        </Notice>
      </template>

      <ChoicePicker
        :model-value="status.auto ? 'on' : 'off'"
        :topic="BYONAS_CHECK"
        label="Look for a new byonas"
        name="byonas-check"
        :disabled="busy === 'auto' ? { on: 'Saving…', off: 'Saving…' } : undefined"
        @update:model-value="setAuto"
      />
    </CardContent>
  </Card>
</template>
