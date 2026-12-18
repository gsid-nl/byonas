<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { replaceDisk, Unauthorized, type Disk, type Vdev, type ZPool } from './api'
import { bytes, diskKind } from './format'
import { diskOf, gone, replaceable, roleOf, spareNeeds } from './pooldisks'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group'
import FormField from './components/FormField.vue'
import LogView from './components/LogView.vue'

// Replacing one disk of a pool, on its card on Disks, which already shows
// which disk it is. In steps, in plain words: what happens, the new disk
// (or how to connect one, also when every connector is taken), and when the
// old one may come out. The free disks come with the page, which reads them
// every 15 seconds, so a disk connected meanwhile shows up by itself. old is
// the guid of the disk to replace.
const props = defineProps<{ pool: ZPool; disks: Disk[]; old: string }>()
const emit = defineEmits<{ done: []; cancel: []; unauthorized: [] }>()

const leaf = computed<Vdev | undefined>(() => replaceable(props.pool.vdevs).find((v) => v.guid === props.old))
const role = computed(() => roleOf(props.pool.vdevs, props.old))
// A read cache of any size will do; a spare must be able to stand in for
// every disk of the pool.
const need = computed(() => (role.value === 'cache' ? 0 : role.value === 'spare' ? spareNeeds(props.pool.vdevs) : (leaf.value?.replace_size ?? 0)))
const name = computed(() => (leaf.value && diskOf(leaf.value, props.disks)?.name) || 'this disk')
const broken = computed(() => !!leaf.value && gone(leaf.value))

const free = computed(() => props.disks.filter((d) => !d.used_by.length))
const fits = computed(() => free.value.filter((d) => d.size >= need.value))
const tooSmall = computed(() => free.value.length - fits.value.length)

const chosen = ref('')
const typed = ref('')
const busy = ref(false)
const error = ref('')
watch(fits, () => {
  if (chosen.value && !fits.value.some((d) => d.name === chosen.value)) chosen.value = ''
})
watch(chosen, () => (typed.value = ''))

const eyebrow = 'text-xs font-semibold tracking-wider text-muted-foreground uppercase'

async function apply() {
  if (!leaf.value?.guid || !chosen.value) return
  busy.value = true
  error.value = ''
  try {
    await replaceDisk(props.pool.name, leaf.value.guid, chosen.value, typed.value)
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
  <form class="grid gap-4 rounded-lg border border-bad/40 p-4" @submit.prevent="apply">
    <h3 class="font-semibold">Replace {{ name }}</h3>

    <p v-if="!leaf" class="text-sm">This disk cannot be replaced now: it is being replaced already, or it is a spare standing in for a failed disk.</p>
    <template v-else>
      <p v-if="role === 'cache'" class="text-sm">
        A cache disk only holds copies of what is read often, so nothing has to be copied: byonas adds the new disk as cache and then removes this one. The new
        cache fills up again as the pool is used.
      </p>
      <p v-else-if="role === 'spare'" class="text-sm">
        byonas adds the new disk as a spare and then removes this one. A spare must be as large as the largest disk it may stand in for.
      </p>
      <p v-else class="text-sm">
        A new disk takes over from {{ name }}. ZFS copies onto it everything {{ name }} holds for pool {{ pool.name }}; this copying is called a resilver. For
        a large disk it takes hours. The pool stays in use meanwhile, and Storage shows how far it is.
      </p>

      <div class="grid gap-2">
        <h4 :class="eyebrow">1. The new disk</h4>
        <RadioGroup v-if="fits.length" v-model="chosen" class="gap-2">
          <label
            v-for="d in fits"
            :key="d.name"
            class="flex cursor-pointer flex-wrap items-center gap-x-3 gap-y-1 rounded-lg border px-3 py-2.5 text-sm hover:border-primary/60 has-[[data-state=checked]]:border-primary has-[[data-state=checked]]:bg-accent"
          >
            <RadioGroupItem :value="d.name" />
            <strong class="font-mono">{{ d.name }}</strong>
            <span>{{ bytes(d.size) }} {{ diskKind(d) }}</span>
            <span class="text-xs text-muted-foreground">{{ d.model }}<template v-if="d.serial">, serial {{ d.serial }}</template></span>
          </label>
        </RadioGroup>
        <template v-else>
          <p class="text-sm">
            Connect a new disk<template v-if="need"> of at least {{ bytes(need) }}</template>. It shows up here by itself, within 15 seconds; everything on it
            will be erased.
          </p>
          <p v-if="role === 'data' && !broken" class="text-sm text-muted-foreground">
            No free connector? Then {{ name }} comes out first. Shut the NAS down if it cannot swap disks while running, put the new disk in the place of
            {{ name }}, and start it again. The pool goes on without it, and this card becomes Missing disk, with Replace. Until the new disk is done, the pool
            has one disk less to fall back on.
          </p>
        </template>
        <p v-if="tooSmall" class="text-sm text-muted-foreground">
          {{ tooSmall }} free disk{{ tooSmall > 1 ? 's are' : ' is' }} smaller than the {{ bytes(need) }} needed.
        </p>
      </div>

      <div class="grid gap-2">
        <h4 :class="eyebrow">2. The old disk</h4>
        <p v-if="role !== 'data'" class="text-sm">
          Once byonas has removed it, {{ name }} is free and can come out. To use it again in this NAS, erase it first: ZFS leaves its label on it.
        </p>
        <p v-else-if="broken" class="text-sm">{{ name === 'this disk' ? 'This disk' : name }} does not work anymore. If it is still in the NAS, take it out.</p>
        <p v-else class="text-sm">
          Leave {{ name }} connected until the copying is done: ZFS reads from it too, so the pool stays protected meanwhile. After that it is free, and you
          can take it out.
        </p>
      </div>

      <FormField v-if="chosen" :label="`Type ${chosen} to erase it and use it`">
        <Input v-model="typed" autocomplete="off" spellcheck="false" />
      </FormField>
    </template>

    <LogView v-if="error" class="text-bad">{{ error }}</LogView>
    <div class="flex flex-wrap justify-end gap-2">
      <Button type="button" variant="ghost" @click="emit('cancel')">{{ fits.length && leaf ? 'Cancel' : 'Close' }}</Button>
      <Button v-if="leaf && fits.length" type="submit" variant="destructive" :disabled="!chosen || typed !== chosen || busy">
        {{ busy ? 'Working…' : `Replace ${name}` }}
      </Button>
    </div>
  </form>
</template>
