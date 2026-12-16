<script setup lang="ts">
import { Button } from '@/components/ui/button'
import LogView from './components/LogView.vue'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import Notice from './components/Notice.vue'
import StateBadge, { type StateKind } from './components/StateBadge.vue'
import { ref } from 'vue'
import { getGpu, getStacks, rebootNow, Unauthorized, type GpuChip, type GpuStatus, type Stack } from './api'
import { appChips, uses } from './graphics'
import InstallButton from './InstallButton.vue'
import { useLive } from './live'

// The Graphics tab: per chip, whether the driver, its firmware and video in
// hardware work, and one click for the Debian packages it still needs.

const emit = defineEmits<{ unauthorized: [] }>()

const status = ref<GpuStatus | null>(null)
const stacks = ref<Stack[] | null>(null) // null without Docker
const error = ref('')
const busy = ref(false)

function fail(e: unknown) {
  if (e instanceof Unauthorized) emit('unauthorized')
  else error.value = (e as Error).message
}

async function load() {
  try {
    const apps = getStacks().catch(() => null)
    status.value = await getGpu()
    stacks.value = await apps
    error.value = ''
  } catch (e) {
    fail(e)
  }
}
useLive(load, 30_000)

const BADGES: Record<GpuChip['state'], { label: string; kind: StateKind }> = {
  ok: { label: 'Ready', kind: 'ok' },
  setup: { label: 'Needs packages', kind: 'warn' },
  reboot: { label: 'Restart needed', kind: 'warn' },
  virtual: { label: 'Virtual', kind: 'info' },
  other: { label: 'Not supported', kind: '' },
}

function sub(c: GpuChip): string {
  return [c.vendor, c.slot].filter(Boolean).join(', ')
}

// The driver it has, and the one it wants when that is another.
function driverNote(c: GpuChip): string {
  if (!c.drivers?.length || (c.driver && c.drivers.includes(c.driver))) return ''
  return `wants ${c.drivers.join(' or ')}`
}

// The apps whose compose file gives them this chip: a service is named
// when it is not called after its app.
function apps(c: GpuChip): string[] {
  const chips = appChips(status.value!.chips)
  return (stacks.value ?? []).flatMap((s) => {
    const names = new Set((s.graphics ?? []).filter((g) => uses(g.device, c, chips)).map((g) => g.service))
    return [...names].map((n) => (n === s.name || names.size === 1 ? s.name : `${s.name} (${n})`))
  })
}
const canGive = (c: GpuChip) => appChips([c]).length > 0

const nonFree = (c: GpuChip) => c.kind === 'intel' || c.kind === 'nvidia'

async function reboot() {
  if (!window.confirm('Restart the NAS now? Shares, apps and this page are gone until it is back, usually a minute or two.')) return
  busy.value = true
  error.value = ''
  try {
    await rebootNow()
    error.value = 'The NAS is restarting. Reload this page in a minute or two.'
  } catch (e) {
    fail(e)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <Card>
    <CardHeader>
      <CardTitle class="font-semibold">Graphics</CardTitle>
      <CardDescription>
        What the graphics chips of this NAS need to convert video in hardware, for apps such as Jellyfin, Plex and Immich. Without it
        they convert on the processor: slower, warmer and fewer streams at once.
      </CardDescription>
    </CardHeader>
    <CardContent class="grid gap-4">
      <Notice v-if="error" kind="bad">{{ error }}</Notice>
      <p v-if="!status && !error" class="text-muted-foreground">Asking the chips…</p>
      <p v-if="status && !status.chips.length" class="text-muted-foreground">No graphics chip found: apps convert video on the processor.</p>

      <div v-for="c in status?.chips ?? []" :key="c.slot" class="grid gap-4 rounded-lg border p-4">
        <div class="flex flex-wrap items-start justify-between gap-x-4 gap-y-2">
          <p class="grid min-w-0 font-semibold">
            {{ c.name }}
            <span class="text-sm font-normal text-muted-foreground">{{ sub(c) }}</span>
          </p>
          <StateBadge :kind="BADGES[c.state].kind">{{ BADGES[c.state].label }}</StateBadge>
        </div>

        <dl v-if="c.kind" class="grid grid-cols-[repeat(auto-fill,minmax(min(100%,13rem),1fr))] gap-x-6 gap-y-3 text-sm">
          <div>
            <dt class="text-xs text-muted-foreground">Driver</dt>
            <dd>
              <span :class="{ 'text-warn': !!driverNote(c) }">{{ c.driver || 'none' }}</span>
              <span v-if="driverNote(c)" class="text-sm text-muted-foreground"> {{ driverNote(c) }}</span>
            </dd>
          </div>
          <div>
            <dt class="text-xs text-muted-foreground">Firmware</dt>
            <dd>
              <span v-if="c.firmware?.length" class="text-bad">
                not found: <span class="font-mono">{{ c.firmware.join(', ') }}</span>
              </span>
              <span v-else-if="c.driver">loaded</span>
              <span v-else class="text-muted-foreground">–</span>
            </dd>
          </div>
          <div v-if="c.decode?.length">
            <dt class="text-xs text-muted-foreground">Plays</dt>
            <dd>{{ c.decode.join(', ') }}</dd>
          </div>
          <div v-if="c.decode?.length">
            <dt class="text-xs text-muted-foreground">Converts to</dt>
            <dd>
              <template v-if="c.encode?.length">{{ c.encode.join(', ') }}</template>
              <span v-else class="text-warn">nothing: it only decodes</span>
            </dd>
          </div>
          <div v-if="c.kind === 'nvidia' && c.video">
            <dt class="text-xs text-muted-foreground">Video</dt>
            <dd>NVENC and NVDEC; what they handle depends on the card's generation</dd>
          </div>
          <div v-if="c.video">
            <dt class="text-xs text-muted-foreground">Video driver</dt>
            <dd>{{ c.video }}</dd>
          </div>
          <div v-if="c.render">
            <dt class="text-xs text-muted-foreground">For apps</dt>
            <dd class="font-mono break-all">{{ c.render }}</dd>
          </div>
          <div v-if="stacks && canGive(c)">
            <dt class="text-xs text-muted-foreground">Used by</dt>
            <dd>
              <template v-if="apps(c).length">{{ apps(c).join(', ') }}</template>
              <span v-else class="text-muted-foreground">no app; give it to one in its compose file, under <a href="#apps" class="text-primary underline">Apps</a></span>
            </dd>
          </div>
        </dl>

        <p v-if="c.video_error" class="text-sm text-muted-foreground">The chip did not answer about video: {{ c.video_error }}</p>

        <Notice v-if="c.state === 'setup' && c.bundle">
          <p>
            byonas installs what this chip needs from Debian: <span class="font-mono">{{ c.missing?.join(' ') }}</span>.
            <template v-if="nonFree(c)">Some of it is in Debian's non-free section, which byonas adds to the package sources first.</template>
            <template v-else>Its firmware is in Debian's non-free-firmware section, which byonas adds to the package sources first if needed.</template>
            <template v-if="c.kind === 'nvidia'"> The NVIDIA driver is built for this kernel, which takes a few minutes.</template>
          </p>
          <InstallButton :name="c.bundle" label="the packages" @done="load">{{ c.missing?.join(' ') }}</InstallButton>
        </Notice>

        <Notice v-if="c.state === 'reboot'" kind="warn">
          <p>
            The packages are in. The {{ c.drivers?.[0] }} driver
            <template v-if="c.firmware?.length">and its firmware</template> load at the next restart.
          </p>
          <div><Button variant="outline" size="sm" type="button" :disabled="busy" @click="reboot">Restart now</Button></div>
        </Notice>

        <Notice v-if="c.kind === 'nvidia' && status?.secure_boot && status.key_enrolled === false" kind="bad">
          <p>
            Secure Boot is on, and the firmware does not know the key the NVIDIA driver is signed with, so it will not load. Run this on the
            NAS as root and choose a one-time password; at the next restart a blue screen (MokManager) asks to enroll the key: press a key within
            10 seconds, choose Enroll MOK and type that password.
          </p>
          <LogView>mokutil --import /var/lib/dkms/mok.pub</LogView>
        </Notice>

        <Notice v-if="c.driver === 'nvidia' && !status?.toolkit">
          <p>
            To give this card to an app, Docker needs NVIDIA's container toolkit, which Debian does not have. byonas adds NVIDIA's own
            package source, for the toolkit only, and installs it from there. Docker then restarts: every app stops and starts again.
          </p>
          <InstallButton
            name="nvidia-container-toolkit"
            label="the toolkit"
            confirm="Install NVIDIA's container toolkit? Docker restarts after it: every app stops and starts again."
            @done="load"
          />
        </Notice>
        <p v-if="c.state === 'virtual'" class="text-sm text-muted-foreground">The emulated card of a virtual machine: it converts no video.</p>
        <p v-if="c.state === 'other'" class="text-sm text-muted-foreground">byonas has no packages for chips of this maker.</p>
      </div>
    </CardContent>
  </Card>
</template>
