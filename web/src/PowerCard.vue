<script setup lang="ts">
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import Notice from './components/Notice.vue'
import { ref } from 'vue'
import { getPower, setPower, Unauthorized, type PowerStatus } from './api'
import { POWER_BUTTON } from './choices'
import ChoicePicker from './ChoicePicker.vue'
import { useLive } from './live'

// The Power tab: what the power button of the NAS does.

const emit = defineEmits<{ unauthorized: [] }>()

const status = ref<PowerStatus | null>(null)
const error = ref('')
const busy = ref(false)

function fail(e: unknown) {
  if (e instanceof Unauthorized) emit('unauthorized')
  else error.value = (e as Error).message
}

async function load() {
  try {
    status.value = await getPower()
  } catch (e) {
    fail(e)
  }
}
useLive(load, 30_000)

async function choose(action: string) {
  busy.value = true
  error.value = ''
  try {
    await setPower(action)
  } catch (e) {
    fail(e)
  } finally {
    busy.value = false
  }
  await load()
}

const known = (a: string) => POWER_BUTTON.choices.some((c) => c.value === a)
const saving = Object.fromEntries(POWER_BUTTON.choices.map((c) => [c.value, 'Saving…']))
</script>

<template>
  <Card>
    <CardHeader>
      <CardTitle class="font-semibold">Power button</CardTitle>
      <CardDescription>{{ POWER_BUTTON.intro }}</CardDescription>
    </CardHeader>
    <CardContent class="grid gap-4">
      <Notice v-if="error" kind="bad">{{ error }}</Notice>
      <p v-if="!status && !error" class="text-muted-foreground">Asking logind…</p>
      <template v-if="status">
        <ChoicePicker
          :model-value="status.action"
          :topic="POWER_BUTTON"
          label="A short press"
          name="power-button"
          :disabled="busy ? saving : undefined"
          @update:model-value="choose"
        />
        <Notice v-if="!known(status.action)" kind="warn">
          Now a press does <code class="font-mono text-xs">{{ status.action }}</code>, set outside byonas in logind's config. Picking one of the above replaces that.
        </Notice>
        <p class="text-sm text-muted-foreground">{{ POWER_BUTTON.note }}</p>
      </template>
    </CardContent>
  </Card>
</template>
