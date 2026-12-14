<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { growPool, Unauthorized, type Disk, type Vdev, type ZPool } from './api'
import { growTopic, layoutKind } from './choices'
import { bytes } from './format'
import ChoicePicker from './ChoicePicker.vue'
import HelpForm from './HelpForm.vue'
import DiskPicker from './DiskPicker.vue'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { NativeSelect } from '@/components/ui/native-select'
import FormField from './components/FormField.vue'
import LogView from './components/LogView.vue'

// Growing a pool: the ways its layout allows, each with what it costs and
// gives, then the disks to use.
const props = defineProps<{ pool: ZPool; disks: Disk[] }>()
const emit = defineEmits<{ done: []; cancel: []; unauthorized: [] }>()

const data = computed(() => props.pool.vdevs.filter((v) => !['logs', 'cache', 'spares', 'special', 'dedup'].includes(v.type)))
const kind = computed(() => layoutKind(props.pool.vdevs))
const width = computed(() => data.value[0]?.children?.length ?? 1)
const topic = computed(() => growTopic(kind.value, width.value))
const parity = computed(() => Number(/^raidz(\d)/.exec(data.value[0]?.name ?? '')?.[1] ?? 1))

const how = ref(topic.value.choices[0]?.value ?? 'cache')
const chosen = ref<string[]>([])
const target = ref('')
const sure = ref(false)
const busy = ref(false)
const error = ref('')

const free = computed(() => props.disks.filter((d) => !d.used_by.length))
const n = computed(() => chosen.value.length)
const smallest = computed(() => Math.min(...props.disks.filter((d) => chosen.value.includes(d.name)).map((d) => d.size)))

// How many disks each way takes: [at least, at most].
const need = computed<Record<string, [number, number]>>(() => ({
  disk: [1, 99],
  attach: [1, 1],
  expand: [1, 1],
  pair: [width.value, width.value],
  group: [width.value, width.value],
  cache: [1, 99],
  log: [1, 2],
  spare: [1, 99],
}))

// The groups or disks a disk can be attached to.
const targets = computed<Vdev[]>(() => {
  if (how.value === 'attach') return data.value.filter((v) => (kind.value === 'mirror' ? v.type === 'mirror' : !v.children?.length))
  if (how.value === 'expand') return data.value.filter((v) => v.name.startsWith('raidz'))
  return []
})
watch(
  targets,
  (t) => {
    if (!t.some((v) => v.name === target.value)) target.value = t[0]?.name ?? ''
  },
  { immediate: true },
)
watch(how, () => {
  const [, max] = need.value[how.value]
  chosen.value = chosen.value.slice(0, max)
})
watch([how, chosen, target], () => (sure.value = false))

const facts = computed(() => {
  const out: Record<string, string[]> = {}
  for (const c of topic.value.choices) {
    const [min, max] = need.value[c.value]
    out[c.value] = [min === max ? `Takes ${min} disk${min > 1 ? 's' : ''}` : c.value === 'log' ? 'Takes 1 or 2 disks' : 'Takes 1 or more disks']
  }
  if (n.value) {
    const s = smallest.value
    const add = (k: number) => `Adds about ${bytes(k * s)}`
    out.disk.push(add(n.value))
    if (out.pair) out.pair.push(add(1))
    if (out.group) out.group.push(add(width.value - parity.value))
    if (out.expand) out.expand.push(add(1))
  }
  for (const w of ['attach', 'cache', 'log', 'spare']) out[w]?.push('Adds no space')
  return out
})

const problem = computed(() => {
  const [min, max] = need.value[how.value]
  if (n.value < min) return min === max ? `Choose ${min} disk${min > 1 ? 's' : ''}.` : `Choose at least ${min} disk.`
  if (n.value > max) return `Choose at most ${max}.`
  if (targets.value.length === 0 && (how.value === 'attach' || how.value === 'expand')) return 'Nothing to attach to.'
  return ''
})

async function apply() {
  busy.value = true
  error.value = ''
  try {
    await growPool(props.pool.name, how.value, chosen.value, target.value)
    emit('done')
  } catch (e) {
    if (e instanceof Unauthorized) emit('unauthorized')
    else error.value = (e as Error).message
  } finally {
    busy.value = false
  }
}

const targetName = (v: Vdev) => (v.children?.length ? `${v.name} (${v.children.length} disks)` : v.name)
</script>

<template>
  <form class="border-b bg-muted/30 p-4" @submit.prevent="apply">
    <HelpForm>
      <template #intro>
        <p>A pool grows in the ways its layout allows.</p>
        <p class="text-muted-foreground">
          Not everything comes out again: a RAID-Z group added to a pool stays for good, and in a pool with RAID-Z so does any other group. Cache, log and
          spare devices can always be removed.
        </p>
      </template>
      <ChoicePicker v-model="how" :topic="topic" label="How to grow it" :name="`grow-${pool.name}`" cards :facts="facts" />

      <FormField v-if="targets.length > 1" :label="how === 'expand' ? 'Group to expand' : 'Attach to'">
        <NativeSelect v-model="target" class="w-full">
          <option v-for="v in targets" :key="v.name" :value="v.name">{{ targetName(v) }}</option>
        </NativeSelect>
      </FormField>

      <DiskPicker v-model="chosen" :disks="free" :max="need[how][1]" />

      <LogView v-if="error" class="text-bad">{{ error }}</LogView>
      <div class="flex flex-wrap items-center gap-3">
        <span v-if="problem" class="text-sm text-muted-foreground">{{ problem }}</span>
        <label v-else class="flex items-center gap-2 text-sm"><Checkbox v-model="sure" /> Erase everything on {{ chosen.join(', ') }}</label>
        <div class="ml-auto flex gap-2">
          <Button type="button" variant="ghost" @click="emit('cancel')">Cancel</Button>
          <Button type="submit" :disabled="!!problem || !sure || busy">{{ busy ? 'Working…' : 'Add to pool' }}</Button>
        </div>
      </div>
    </HelpForm>
  </form>
</template>
