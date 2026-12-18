<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { offlineDisk, onlineDisk, replaceDisk, Unauthorized, type Disk, type Known, type Scan, type ZPool } from './api'
import { bytes, diskKind, duration } from './format'
import { copies, diskOf, gone, leaves, parentOf, roleOf, spareNeeds } from './pooldisks'
import { Check } from '@lucide/vue'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group'
import FormField from './components/FormField.vue'
import LogView from './components/LogView.vue'

// Replacing a disk of a pool, in the steps it takes in the NAS itself:
// take it out of the pool, take it out of the machine, put the new one in,
// add that one to the pool. Each step is read from the pool and the disks
// as they are now (a disk that is offline, gone, or being copied onto), so
// a reload, or a restart of the NAS between two steps, finds the same step.
// A disk whose pool keeps no other copy of it stays in until the new one
// has it all: there the new one goes in first.
const props = defineProps<{ pool: ZPool; guid: string; disks: Disk[]; seen: Record<string, Known> }>()
const emit = defineEmits<{ changed: []; cancel: []; unauthorized: [] }>()

const known = computed<Known | undefined>(() => props.seen[props.guid])
const leaf = computed(() => leaves(props.pool.vdevs).find((v) => v.guid === props.guid))
// A cache or spare disk that step 1 took out is no longer in the pool.
const out = computed(() => !leaf.value && !!known.value?.out)
const role = computed(() =>
  leaf.value ? roleOf(props.pool.vdevs, props.guid) : known.value?.role === 'cache' ? 'cache' : known.value?.role === 'spares' ? 'spare' : 'data',
)
// The old disk, while it is connected.
const disk = computed<Disk | undefined>(() =>
  leaf.value ? diskOf(leaf.value, props.disks) : props.disks.find((d) => !!known.value?.serial && d.serial === known.value.serial),
)
// Its kernel name only while it is connected: a new disk may get the same.
const name = computed(() => disk.value?.name || 'the old disk')
const label = computed(() => {
  const m = disk.value?.model || known.value?.model
  const s = disk.value?.serial || known.value?.serial
  return [m, s && `serial ${s}`].filter(Boolean).join(', ')
})
// First out, then in; or, when the pool keeps no other copy of it, first
// the new one in, and the old one out when everything is copied.
const outFirst = computed(() => role.value !== 'data' || copies(props.pool.vdevs, props.guid))
const copying = computed(() => parentOf(props.pool.vdevs, props.guid)?.type === 'replacing')
const takenOut = computed(() => out.value || leaf.value?.state === 'OFFLINE' || (!!leaf.value && gone(leaf.value)))

const need = computed(() =>
  role.value === 'cache' ? 0 : role.value === 'spare' ? spareNeeds(props.pool.vdevs) : (leaf.value?.replace_size ?? known.value?.size ?? 0),
)
const free = computed(() => props.disks.filter((d) => !d.used_by.length))
const fits = computed(() => free.value.filter((d) => d.size >= need.value))
// Disks that are in but not empty: a disk that was in a pool before, or
// held a file system. Erase on its card makes it free.
const notEmpty = computed(() => props.disks.filter((d) => d.erasable && d.size >= need.value))

type Step = { title: string; done: boolean }
const steps = computed<Step[]>(() => {
  const pool = props.pool.name
  if (!outFirst.value) {
    const added = copying.value
    return [
      { title: `Put the new disk in, next to ${name.value}`, done: added || fits.value.length > 0 },
      { title: `Add the new disk to pool ${pool}`, done: added },
      { title: 'Let ZFS copy everything onto it', done: false },
      { title: `Take ${name.value} out of the NAS`, done: false },
    ]
  }
  const removed = takenOut.value && !disk.value
  return [
    { title: `Take ${name.value} out of pool ${pool}`, done: takenOut.value || copying.value },
    { title: `Take ${name.value} out of the NAS`, done: removed || copying.value },
    { title: 'Put the new disk in', done: copying.value || (removed && fits.value.length > 0) },
    { title: `Add the new disk to pool ${pool}`, done: copying.value },
  ]
})
const current = computed(() => steps.value.findIndex((s) => !s.done))

const chosen = ref('')
const typed = ref('')
const busy = ref(false)
const error = ref('')
watch(fits, () => {
  if (chosen.value && !fits.value.some((d) => d.name === chosen.value)) chosen.value = ''
})
watch(chosen, () => (typed.value = ''))

async function run(f: () => Promise<void>) {
  busy.value = true
  error.value = ''
  try {
    await f()
    emit('changed')
  } catch (e) {
    if (e instanceof Unauthorized) emit('unauthorized')
    else error.value = (e as Error).message
  } finally {
    busy.value = false
  }
}
const takeOut = () => run(() => offlineDisk(props.pool.name, props.guid))
const putBack = () => run(() => onlineDisk(props.pool.name, props.guid))
const add = () => run(() => replaceDisk(props.pool.name, props.guid, chosen.value, typed.value))

// How far ZFS is with copying onto the new disk.
function progress(s?: Scan): string {
  if (!s || s.state !== 'SCANNING' || !s.to_examine) return ''
  const done = s.issued || s.examined
  const pct = Math.min(100, Math.floor((done * 100) / s.to_examine))
  const spent = Date.now() / 1000 - (s.pass_start || s.start)
  const left = spent > 30 && done && done < s.to_examine ? `, about ${duration(((s.to_examine - done) * spent) / done)} to go` : ''
  return `${pct}% done${left}`
}

const eyebrow = 'text-xs font-semibold tracking-wider text-muted-foreground uppercase'
</script>

<template>
  <div class="grid gap-4 rounded-lg border border-bad/40 p-4">
    <h3 class="font-semibold">Replace {{ name }}</h3>

    <p v-if="pool.health === 'SUSPENDED'" class="text-sm">
      Pool {{ pool.name }} is stopped because it lost more disks than it can miss. Resume it on Storage first, then replace this disk.
    </p>
    <template v-else>
      <ol class="grid gap-3">
        <li v-for="(s, i) in steps" :key="i" class="grid gap-2">
          <div :class="['flex items-center gap-2.5 text-sm', i === current ? 'font-semibold' : i > current && current >= 0 ? 'text-muted-foreground' : '']">
            <span
              :class="[
                'grid size-6 shrink-0 place-items-center rounded-full border text-xs',
                s.done ? 'border-ok bg-ok-bg text-ok' : i === current ? 'border-primary text-primary' : '',
              ]"
            >
              <Check v-if="s.done" class="size-3.5" /><template v-else>{{ i + 1 }}</template>
            </span>
            {{ s.title }}
          </div>

          <!-- What to do now, under the step it belongs to. -->
          <div v-if="i === current" class="grid gap-3 pl-8 text-sm">
            <!-- Out first: 1. out of the pool -->
            <template v-if="outFirst && i === 0">
              <p v-if="role === 'cache'">A cache only holds copies of what is read often, so nothing is lost: the pool reads from its disks meanwhile.</p>
              <p v-else-if="role === 'spare'">Until the new spare is added, the pool has no disk standing by.</p>
              <p v-else>
                ZFS stops using {{ name }}, and the pool goes on with its other disks. From now until the new disk is filled, the pool has one disk less to fall
                back on: in RAID-Z1 or a mirror of two, no other disk may fail meanwhile.
              </p>
              <div class="flex flex-wrap gap-2">
                <Button size="sm" variant="destructive" :disabled="busy" @click="takeOut">{{ busy ? 'Working…' : `Take ${name} out of the pool` }}</Button>
                <Button size="sm" variant="ghost" @click="emit('cancel')">Cancel</Button>
              </div>
            </template>

            <!-- Out first: 2. out of the NAS -->
            <template v-else-if="outFirst && i === 1">
              <p>
                Take {{ name }} out now<template v-if="label">: {{ label }}</template>. The serial number is on the label of the disk.
              </p>
              <p class="text-muted-foreground">
                Can the NAS not swap disks while it runs? Shut it down (System, Power), take the disk out, put the new one in, and start it again. This page sees
                by itself that the disk is gone.
              </p>
              <div v-if="role === 'data' && leaf?.state === 'OFFLINE'">
                <Button size="sm" variant="ghost" class="-ml-2.5" :disabled="busy" @click="putBack">Undo: put {{ name }} back in the pool</Button>
              </div>
            </template>

            <!-- 3. or 1.: the new disk in -->
            <template v-else-if="(outFirst && i === 2) || (!outFirst && i === 0)">
              <p>
                Put the new disk in<template v-if="outFirst"> where {{ name }} was</template><template v-if="need">, of at least {{ bytes(need) }}</template>.
                This page sees it by itself, within 15 seconds.
              </p>
              <p v-if="leaf && leaf.state !== 'OFFLINE' && gone(leaf) && !disk" class="text-muted-foreground">
                Or is it only a loose cable? Connect the old disk again, and ZFS brings it up to date by itself: then nothing needs replacing.
              </p>
              <p v-if="!outFirst" class="text-muted-foreground">
                Pool {{ pool.name }} keeps no other copy of what is on {{ name }}, so {{ name }} stays in until the new disk has everything. It needs a free
                connector next to it.
              </p>
              <p v-for="d in notEmpty" :key="d.name" class="text-muted-foreground">
                {{ d.name }} is in, but still holds an old pool or file system: erase it on its card first.
              </p>
            </template>

            <!-- 4. or 2.: add the new disk -->
            <template v-else-if="(outFirst && i === 3) || (!outFirst && i === 1)">
              <RadioGroup v-model="chosen" class="gap-2">
                <label
                  v-for="d in fits"
                  :key="d.name"
                  class="flex cursor-pointer flex-wrap items-center gap-x-3 gap-y-1 rounded-lg border px-3 py-2.5 hover:border-primary/60 has-[[data-state=checked]]:border-primary has-[[data-state=checked]]:bg-accent"
                >
                  <RadioGroupItem :value="d.name" />
                  <strong class="font-mono">{{ d.name }}</strong>
                  <span>{{ bytes(d.size) }} {{ diskKind(d) }}</span>
                  <span class="text-xs text-muted-foreground">{{ d.model }}<template v-if="d.serial">, serial {{ d.serial }}</template></span>
                </label>
              </RadioGroup>
              <p v-if="role === 'data'" class="text-muted-foreground">
                ZFS then copies onto it everything {{ name }} held for the pool (a resilver). For a large disk that takes hours; the pool stays in use.
              </p>
              <FormField v-if="chosen" :label="`Type ${chosen} to erase it and add it`">
                <Input v-model="typed" autocomplete="off" spellcheck="false" />
              </FormField>
              <div>
                <Button size="sm" variant="destructive" :disabled="!chosen || typed !== chosen || busy" @click="add">
                  {{ busy ? 'Working…' : chosen ? `Add ${chosen} to pool ${pool.name}` : 'Choose the new disk' }}
                </Button>
              </div>
            </template>

            <!-- In first: 3. copying -->
            <template v-else-if="!outFirst && i === 2">
              <p>ZFS copies everything onto the new disk: {{ progress(pool.scan) || 'starting' }}. The pool stays in use.</p>
              <p class="text-muted-foreground">When it is done, {{ name }} is free and this card says so: then it can come out.</p>
            </template>
          </div>
        </li>
      </ol>

      <div v-if="outFirst && copying" class="grid gap-1 text-sm">
        <h4 :class="eyebrow">Copying</h4>
        <p>ZFS copies onto the new disk what {{ name }} held: {{ progress(pool.scan) || 'starting' }}. The pool stays in use; this card goes away when it is done.</p>
      </div>
    </template>

    <LogView v-if="error" class="text-bad">{{ error }}</LogView>
  </div>
</template>
