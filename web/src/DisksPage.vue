<script setup lang="ts">
import { ref } from 'vue'
import { eraseDisk, getDiskActivity, getDisks, startSelfTest, Unauthorized, type Disk, type DiskLoad, type DiskUse } from './api'
import { ago, bytes, diskKind, hours, rate } from './format'
import { Button } from '@/components/ui/button'
import { Card, CardAction, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import MeterBar from './components/MeterBar.vue'
import Notice from './components/Notice.vue'
import PageHead from './components/PageHead.vue'
import StateBadge, { type StateKind } from './components/StateBadge.vue'
import ChoicePicker from './ChoicePicker.vue'
import SmartDetails from './SmartDetails.vue'
import { SELFTEST } from './choices'
import { useLive } from './live'

// Every physical disk: what it is, what it is used for, and what it says
// about its own health. SMART is read at most every 10 minutes, and a disk
// that is asleep is not woken up for it.

const emit = defineEmits<{ unauthorized: [] }>()

const disks = ref<Disk[] | null>(null)
const error = ref('')
const busy = ref('')
// The disk whose self-test is being chosen, and which test.
const testing = ref('')
const testKind = ref('short')
// The disk being erased, and its name as typed to confirm.
const erasing = ref('')
// The maker and product line, when SMART names them and the model does
// not say it already.
function maker(d: Disk): string {
  const x = d.smart?.details
  if (x?.family) return x.family
  if (x?.brand && !(d.model ?? '').toLowerCase().startsWith(x.brand.toLowerCase())) return x.brand
  return ''
}

// Disks whose full SMART details are open.
const open = ref<string[]>([])
function toggleDetails(name: string) {
  open.value = open.value.includes(name) ? open.value.filter((n) => n !== name) : [...open.value, name]
}
const eraseName = ref('')


function fail(e: unknown) {
  if (e instanceof Unauthorized) emit('unauthorized')
  else error.value = (e as Error).message
}

async function load() {
  try {
    disks.value = await getDisks()
    error.value = ''
  } catch (e) {
    fail(e)
  }
}

async function test(d: Disk, kind: 'short' | 'long') {
  testing.value = ''
  busy.value = d.name
  error.value = ''
  try {
    await startSelfTest(d.name, kind)
    await load()
  } catch (e) {
    fail(e)
  } finally {
    busy.value = ''
  }
}

function useText(u: DiskUse): string {
  switch (u.kind) {
    case 'pool':
      if (!u.imported) return u.name ? `Belongs to pool ${u.name}, which is not imported` : 'Belongs to a ZFS pool that is not imported'
      if (!u.role) return `In pool ${u.name}`
      if (u.role === 'cache') return `In pool ${u.name}, as cache`
      if (u.role === 'logs') return `In pool ${u.name}, as log device`
      if (u.role === 'spares') return `In pool ${u.name}, as spare`
      return `In pool ${u.name}, part of ${u.role}`
    case 'array':
      return `In RAID array ${u.name}`
    case 'mount':
      return `Mounted on ${u.name}`
    case 'mapper':
      return `Holds ${u.name} (LVM or an unlocked LUKS volume), not mounted`
    case 'swap':
      return 'Swap space'
    default:
      return `${u.name} filesystem, not mounted`
  }
}

const FS_WORDS: Record<string, string> = {
  LVM2_member: 'an LVM volume group member',
  crypto_LUKS: 'an encrypted volume (LUKS)',
  linux_raid_member: 'a member of a RAID array that is not running',
  vfat: 'a FAT file system (an EFI boot partition of another system?)',
}

// What erasing a disk takes away, in words.
function losses(d: Disk): string[] {
  const out: string[] = []
  for (const u of d.used_by) {
    if (u.kind === 'pool')
      out.push(
        `What is left of pool ${u.name || '(no name)'} on ${u.device}. As long as it is there, zpool import (zpool import -D for a destroyed pool) can still bring the pool back; after erasing it cannot.`,
      )
    else if (u.kind === 'filesystem') out.push(`${FS_WORDS[u.name] ?? `A ${u.name} file system`} on ${u.device}, with all that is in it.`)
  }
  if (d.partitions) out.push(`The partition table, with its ${d.partitions} ${d.partitions === 1 ? 'partition' : 'partitions'}.`)
  return out
}

async function erase(d: Disk) {
  busy.value = d.name
  error.value = ''
  try {
    await eraseDisk(d.name, eraseName.value)
    erasing.value = ''
    await load()
  } catch (e) {
    fail(e)
  } finally {
    busy.value = ''
  }
}

type Health = { text: string; cls: StateKind }

const eyebrow = 'text-xs font-semibold tracking-wider text-muted-foreground uppercase'
function health(d: Disk): Health {
  const s = d.smart
  if (!s || (!s.available && s.standby)) return { text: 'Asleep', cls: '' }
  if (!s.available) return { text: 'No SMART', cls: '' }
  if (!s.passed) return { text: 'Failing', cls: 'bad' }
  if (s.problems.length || (s.last_test && !s.last_test.passed && !s.testing)) return { text: 'Warning', cls: 'warn' }
  return { text: 'Healthy', cls: 'ok' }
}

// How long the disk itself says its self-tests take.
function minutes(n?: number): string {
  if (!n) return ''
  return n < 120 ? `${n} minutes` : `about ${Math.round(n / 60)} hours`
}
function testFacts(d: Disk): Record<string, string[]> {
  const s = d.smart
  const f = (n?: number) => (n ? [`This disk: ${minutes(n)}`] : [])
  return { short: f(s?.short_minutes), long: f(s?.long_minutes) }
}

// SMART is read at most every 10 minutes (byonasd keeps it), the rest is cheap.
useLive(load, 15_000)

// What each disk does now, by name. The kernel counts it, so asking does not
// wake a disk up.
const activity = ref<Record<string, DiskLoad>>({})
async function loadActivity() {
  try {
    activity.value = Object.fromEntries((await getDiskActivity()).disks.map((d) => [d.name, d]))
  } catch (e) {
    // The page works without it; only a lost session matters.
    if (e instanceof Unauthorized) emit('unauthorized')
    activity.value = {}
  }
}
useLive(loadActivity, 5_000)
</script>

<template>
  <PageHead title="Disks">
    <p class="text-muted-foreground">The physical disks in this machine: what each one is used for, and what it reports about its own health (SMART).</p>
  </PageHead>

  <Notice v-if="error" kind="bad">{{ error }}</Notice>
  <Card v-if="disks && !disks.length"><CardContent class="text-muted-foreground">No disks found.</CardContent></Card>
  <p v-else-if="!disks && !error" class="text-muted-foreground">Reading the disks…</p>

  <div v-if="disks?.length" class="grid grid-cols-[repeat(auto-fill,minmax(min(100%,28rem),1fr))] items-start gap-6">
    <Card v-for="d in disks" :key="d.name" class="gap-0">
      <CardHeader class="border-b">
        <CardTitle class="flex flex-wrap items-center gap-2.5 text-lg font-semibold">
          <span class="font-mono">{{ d.name }}</span> <StateBadge :kind="health(d).cls">{{ health(d).text }}</StateBadge>
        </CardTitle>
        <CardAction class="text-sm whitespace-nowrap text-muted-foreground">{{ bytes(d.size) }} {{ diskKind(d) }}</CardAction>
      </CardHeader>
      <CardContent class="grid gap-4 pt-4">
        <div v-if="maker(d) || d.model || d.serial">
          <p v-if="maker(d)" class="font-semibold">{{ maker(d) }}</p>
          <p v-if="d.model || d.serial" class="text-sm break-words text-muted-foreground">
            {{ d.model }}<template v-if="d.serial">, serial {{ d.serial }}</template>
          </p>
        </div>

        <div v-if="activity[d.name]" class="grid gap-2">
          <h3 :class="eyebrow">Now</h3>
          <MeterBar :value="activity[d.name].busy" :label="`${d.name} busy`" :full="d.rotational ? 90 : 101">
            {{ Math.round(activity[d.name].busy) }}% of the time busy<template v-if="!d.rotational">; an SSD does many things at once, so 100% is not its limit</template>
          </MeterBar>
          <dl class="grid grid-cols-3 gap-3">
            <div class="rounded-lg bg-muted px-3 py-2">
              <dt class="text-xs text-muted-foreground">Read</dt>
              <dd class="font-semibold tabular-nums">{{ rate(activity[d.name].read) }}</dd>
            </div>
            <div class="rounded-lg bg-muted px-3 py-2">
              <dt class="text-xs text-muted-foreground">Written</dt>
              <dd class="font-semibold tabular-nums">{{ rate(activity[d.name].write) }}</dd>
            </div>
            <div class="rounded-lg bg-muted px-3 py-2" title="How long a read or write took on average, its time in the queue included">
              <dt class="text-xs text-muted-foreground">Per request</dt>
              <dd class="font-semibold tabular-nums">{{ activity[d.name].wait === undefined ? '–' : `${activity[d.name].wait!.toFixed(activity[d.name].wait! < 10 ? 1 : 0)} ms` }}</dd>
            </div>
          </dl>
        </div>

        <div class="grid gap-2">
          <h3 :class="eyebrow">Used for</h3>
          <ul v-if="d.used_by.length" class="grid list-disc gap-1 pl-5 text-sm">
            <li v-for="u in d.used_by" :key="u.kind + u.name + u.device">{{ useText(u) }}</li>
          </ul>
          <p v-else class="text-muted-foreground">Not in use.</p>
          <div v-if="d.erasable && erasing !== d.name">
            <Button variant="ghost" size="sm" class="-ml-2.5" @click="(erasing = d.name), (eraseName = '')">Erase…</Button>
          </div>
        </div>

        <form v-if="erasing === d.name" class="grid gap-3 rounded-lg border border-bad/40 p-4" @submit.prevent="erase(d)">
          <p>Nothing uses this disk, but it still holds:</p>
          <ul class="grid list-disc gap-1 pl-5 text-sm">
            <li v-for="l in losses(d)" :key="l">{{ l }}</li>
          </ul>
          <p class="text-sm text-muted-foreground">
            Erasing wipes the ZFS labels, file system signatures and partition table, so the disk is free for a new pool. The data blocks themselves are not
            overwritten.
          </p>
          <label class="grid gap-1.5 text-sm font-medium">
            <span>Type <code class="font-mono">{{ d.name }}</code> to erase it</span>
            <Input v-model="eraseName" autocomplete="off" spellcheck="false" />
          </label>
          <div class="flex flex-wrap gap-2">
            <Button type="submit" variant="destructive" :disabled="busy === d.name || eraseName !== d.name">{{ busy === d.name ? 'Erasing…' : 'Erase' }}</Button>
            <Button type="button" variant="ghost" @click="erasing = ''">Cancel</Button>
          </div>
        </form>

        <template v-if="d.smart?.available">
          <dl class="grid grid-cols-[repeat(auto-fit,minmax(8rem,1fr))] gap-3">
            <div v-if="d.smart.temperature" class="rounded-lg bg-muted px-3 py-2">
              <dt class="text-xs text-muted-foreground">Temperature</dt>
              <dd class="font-semibold tabular-nums">{{ d.smart.temperature }} °C</dd>
            </div>
            <div v-if="d.smart.power_on_hours !== undefined" class="rounded-lg bg-muted px-3 py-2">
              <dt class="text-xs text-muted-foreground">Powered on</dt>
              <dd class="font-semibold">{{ hours(d.smart.power_on_hours) }}</dd>
            </div>
            <div class="rounded-lg bg-muted px-3 py-2">
              <dt class="text-xs text-muted-foreground">Last self-test</dt>
              <dd v-if="d.smart.last_test" class="font-semibold">
                {{ d.smart.last_test.type }}:
                <span :class="{ 'text-bad': !d.smart.last_test.passed }">{{ d.smart.last_test.status.toLowerCase() }}</span>
              </dd>
              <dd v-else class="text-muted-foreground">none yet</dd>
            </div>
          </dl>

          <Notice v-if="d.smart.problems.length" kind="bad">
            <ul class="grid list-disc gap-1 pl-4">
              <li v-for="p in d.smart.problems" :key="p">{{ p }}</li>
            </ul>
          </Notice>
          <Notice v-if="!d.smart.passed" kind="bad">The disk itself expects to fail. Copy what only it holds and replace it.</Notice>

          <div v-if="d.smart.details">
            <Button variant="ghost" size="sm" class="-ml-2.5" :aria-expanded="open.includes(d.name)" @click="toggleDetails(d.name)">
              {{ open.includes(d.name) ? 'Fewer details' : 'All details' }}
            </Button>
          </div>
          <SmartDetails
            v-if="d.smart.details && open.includes(d.name)"
            :details="d.smart.details"
            :power-on-hours="d.smart.power_on_hours"
            :nvme="d.transport === 'nvme'"
          />

          <div v-if="d.smart.can_test && (d.smart.testing || testing !== d.name)" class="flex flex-wrap items-center gap-3">
            <span v-if="d.smart.testing">Self-test running: {{ d.smart.testing }}% to go.</span>
            <Button v-else variant="outline" size="sm" :disabled="busy === d.name" @click="(testing = d.name), (testKind = 'short')">Self-test…</Button>
          </div>
          <form v-if="testing === d.name" class="grid gap-4" @submit.prevent="test(d, testKind as 'short' | 'long')">
            <ChoicePicker v-model="testKind" :topic="SELFTEST" label="Which test" :name="`test-${d.name}`" cards :facts="testFacts(d)" />
            <div class="flex flex-wrap gap-2">
              <Button type="submit" :disabled="busy === d.name">Start {{ testKind }} test</Button>
              <Button type="button" variant="ghost" @click="testing = ''">Cancel</Button>
            </div>
          </form>
          <p v-if="d.smart.standby" class="text-sm text-muted-foreground">Asleep now; these are the values from {{ ago(d.smart.read) }}.</p>
        </template>
        <p v-else-if="d.smart?.standby" class="text-muted-foreground">Asleep; byonas does not wake it up just to read its health.</p>
        <p v-else class="text-sm text-muted-foreground">
          This disk gives no health reports<template v-if="d.smart?.error">: {{ d.smart.error }}</template>. Virtual disks and some USB enclosures do not.
        </p>

        <p v-if="d.id" class="font-mono text-xs break-all text-muted-foreground">{{ d.id }}</p>
      </CardContent>
    </Card>
  </div>
</template>
