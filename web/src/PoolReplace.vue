<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { replaceDisk, Unauthorized, type Disk, type Vdev, type ZPool } from './api'
import { bytes } from './format'
import { gone, identity, replaceable, roleOf, spareNeeds } from './pooldisks'
import HelpForm from './HelpForm.vue'
import DiskPicker from './DiskPicker.vue'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import FormField from './components/FormField.vue'
import LogView from './components/LogView.vue'

// Replacing one disk of a pool, from its card on Disks: one that failed, or
// one that is to go (SMART warnings, or a bigger one). ZFS copies onto the
// new disk what belongs there (a resilver); the pool stays in use meanwhile.
// A cache or spare disk has nothing to copy: the new one is added and the
// old one removed. old is the guid of the disk to replace.
const props = defineProps<{ pool: ZPool; disks: Disk[]; old: string }>()
const emit = defineEmits<{ done: []; cancel: []; unauthorized: [] }>()

const leaf = computed<Vdev | undefined>(() => replaceable(props.pool.vdevs).find((v) => v.guid === props.old))
const role = computed(() => roleOf(props.pool.vdevs, props.old))
// A read cache of any size will do; a spare must be able to stand in for
// every disk of the pool.
const need = computed(() => (role.value === 'cache' ? 0 : role.value === 'spare' ? spareNeeds(props.pool.vdevs) : (leaf.value?.replace_size ?? 0)))
const who = computed(() => (leaf.value ? identity(leaf.value, props.disks) : ''))

const free = computed(() => props.disks.filter((d) => !d.used_by.length))
const fits = computed(() => free.value.filter((d) => d.size >= need.value))
const tooSmall = computed(() => free.value.length - fits.value.length)

const chosen = ref<string[]>([])
const typed = ref('')
const busy = ref(false)
const error = ref('')
watch(fits, () => (chosen.value = chosen.value.filter((n) => fits.value.some((d) => d.name === n))))
watch(chosen, () => (typed.value = ''))

async function apply() {
  if (!leaf.value?.guid) return
  busy.value = true
  error.value = ''
  try {
    await replaceDisk(props.pool.name, leaf.value.guid, chosen.value[0], typed.value)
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
  <form class="grid gap-3 rounded-lg border border-bad/40 p-4" @submit.prevent="apply">
    <HelpForm>
      <template #intro>
        <template v-if="role === 'cache'">
          <p>A cache disk holds copies of what is read often, so nothing is lost with it. byonas adds the new disk as cache, then removes the old one.</p>
          <p class="text-muted-foreground">The new cache starts empty and fills again as the pool is used.</p>
        </template>
        <template v-else-if="role === 'spare'">
          <p>A spare waits for a disk of the pool to fail, and then stands in for it. byonas adds the new disk as a spare, then removes the old one.</p>
          <p class="text-muted-foreground">A spare must be as large as the largest disk it may stand in for.</p>
        </template>
        <template v-else>
          <p>The new disk takes the place of the old one. ZFS copies onto it what belongs there: a resilver. The pool stays in use meanwhile.</p>
          <p class="text-muted-foreground">
            A resilver copies what the pool holds, not the whole disk; on large disks that still takes hours. The pool shows how far it is and how long it still
            takes.
          </p>
        </template>
      </template>

      <p v-if="!leaf" class="text-sm">This disk cannot be replaced now: it is being replaced already, or it is a spare standing in for a failed disk.</p>
      <p v-else-if="role !== 'data'" class="text-sm">
        Once it is removed, you can take the old disk out<template v-if="who"> ({{ who }})</template>. To use it again in this NAS, erase it here on Disks
        first: ZFS leaves its label on it.
      </p>
      <p v-else-if="gone(leaf)" class="text-sm">
        This disk is not working. <template v-if="who">Take out the one with {{ who }}, if it is still in.</template>
      </p>
      <p v-else class="text-sm">
        Leave this disk connected until the resilver is done: ZFS copies from it, so the pool keeps its redundancy meanwhile. Then it is free, and you can take
        it out<template v-if="who"> ({{ who }})</template>.
      </p>

      <DiskPicker v-model="chosen" :disks="fits" :max="1" />
      <p v-if="tooSmall" class="text-sm text-muted-foreground">
        {{ tooSmall }} free disk{{ tooSmall > 1 ? 's are' : ' is' }} smaller than the {{ bytes(need) }} this one needs.
      </p>

      <FormField v-if="chosen.length" :label="`Type ${chosen[0]} to erase it and use it`">
        <Input v-model="typed" autocomplete="off" spellcheck="false" />
      </FormField>

      <LogView v-if="error" class="text-bad">{{ error }}</LogView>
      <div class="flex flex-wrap items-center gap-3">
        <span v-if="!chosen.length" class="text-sm text-muted-foreground">Choose the new disk.</span>
        <div class="ml-auto flex gap-2">
          <Button type="button" variant="ghost" @click="emit('cancel')">Cancel</Button>
          <Button type="submit" variant="destructive" :disabled="!leaf || !chosen.length || typed !== chosen[0] || busy">
            {{ busy ? 'Working…' : 'Replace' }}
          </Button>
        </div>
      </div>
    </HelpForm>
  </form>
</template>
