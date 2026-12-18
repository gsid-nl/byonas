<script setup lang="ts">
import { computed, ref } from 'vue'
import { setPoolSchedule, Unauthorized, type Every, type Plan, type PoolSchedule } from './api'

// How often a pool is scrubbed and, with SSDs in it, trimmed. byonasd keeps
// to what Debian ships: monthly is its cron job, weekly a zfsutils timer.
const props = defineProps<{ schedule: PoolSchedule }>()
const emit = defineEmits<{ changed: []; unauthorized: [] }>()

type Kind = 'scrub' | 'trim'
const KINDS: { kind: Kind; label: string; help: string; off: string }[] = [
  {
    kind: 'scrub',
    label: 'Scrub',
    help: 'Monthly suits most pools. Weekly finds a failing disk sooner, but keeps the disks busy for hours every week.',
    off: 'Errors on data that is rarely read stay unnoticed until it is needed.',
  },
  {
    kind: 'trim',
    label: 'TRIM',
    help: 'Tells the SSDs which blocks ZFS freed, so they stay fast as they fill. Monthly suits most pools, weekly a pool that is written to a lot.',
    off: 'The SSDs are not told which blocks ZFS freed, and slow down as they fill.',
  },
]
const kinds = computed(() => KINDS.filter((k) => k.kind === 'scrub' || props.schedule.ssd))
const OPTIONS: { value: Every; name: string }[] = [
  { value: 'off', name: 'Off' },
  { value: 'weekly', name: 'Weekly' },
  { value: 'monthly', name: 'Monthly' },
]

const saving = ref<Kind | null>(null)
const error = ref('')

async function set(kind: Kind, every: Every) {
  if (props.schedule[kind].every === every) return
  saving.value = kind
  error.value = ''
  try {
    await setPoolSchedule(props.schedule.pool, kind, every)
    emit('changed')
  } catch (e) {
    if (e instanceof Unauthorized) emit('unauthorized')
    else error.value = (e as Error).message
  } finally {
    saving.value = null
  }
}

const day = (unix: number) => new Date(unix * 1000).toLocaleDateString([], { weekday: 'short', day: 'numeric', month: 'short' })

function when(p: Plan, off: string): string {
  if (p.every === 'off') return p.note ? `${off} (${p.note}.)` : off
  const w = p.when ? p.when[0].toUpperCase() + p.when.slice(1) : ''
  return `${w}${p.next ? `; next on ${day(p.next)}` : ''}.`
}
</script>

<template>
  <div class="grid gap-3">
    <div v-for="k in kinds" :key="k.kind" class="grid gap-1.5">
      <div class="flex flex-wrap items-center gap-3">
        <span class="w-14 text-sm font-medium">{{ k.label }}</span>
        <div class="flex flex-wrap gap-1.5" role="radiogroup" :aria-label="`${k.label} of ${schedule.pool}`">
          <label
            v-for="o in OPTIONS"
            :key="o.value"
            :class="[
              'cursor-pointer rounded-full border px-3 py-1 text-sm font-medium transition-colors hover:border-primary/60 has-checked:border-primary has-checked:bg-accent has-checked:text-accent-foreground has-focus-visible:ring-3 has-focus-visible:ring-ring/50',
              { 'cursor-wait opacity-55': saving === k.kind },
            ]"
          >
            <input
              type="radio"
              class="sr-only"
              :name="`${k.kind}-${schedule.pool}`"
              :value="o.value"
              :checked="schedule[k.kind].every === o.value"
              :disabled="saving !== null"
              @change="set(k.kind, o.value)"
            />
            {{ o.name }}
          </label>
        </div>
      </div>
      <p :class="['text-sm', { 'text-warn': schedule[k.kind].every === 'off' && k.kind === 'scrub' }]" :title="schedule[k.kind].by">
        {{ when(schedule[k.kind], k.off) }}
      </p>
      <p class="text-sm text-muted-foreground">{{ k.help }}</p>
    </div>
    <p v-if="error" class="text-sm text-bad">{{ error }}</p>
  </div>
</template>
