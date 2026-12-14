<script setup lang="ts">
import { ref } from 'vue'
import { getGpu, rebootNow, Unauthorized, type GpuChip, type GpuStatus } from './api'
import InstallButton from './InstallButton.vue'
import { useLive } from './live'

// The Graphics tab: per chip, whether the driver, its firmware and video in
// hardware work, and one click for the Debian packages it still needs.

const emit = defineEmits<{ unauthorized: [] }>()

const status = ref<GpuStatus | null>(null)
const error = ref('')
const busy = ref(false)

function fail(e: unknown) {
  if (e instanceof Unauthorized) emit('unauthorized')
  else error.value = (e as Error).message
}

async function load() {
  try {
    status.value = await getGpu()
    error.value = ''
  } catch (e) {
    fail(e)
  }
}
useLive(load, 30_000)

const BADGES: Record<GpuChip['state'], { label: string; kind: string }> = {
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
  <section class="card">
    <header class="card__head">
      <h2>Graphics</h2>
    </header>
    <div class="card__body form-stack">
      <p class="muted">
        What the graphics chips of this NAS need to convert video in hardware, for apps such as Jellyfin, Plex and Immich. Without it
        they convert on the processor: slower, warmer and fewer streams at once.
      </p>
      <p v-if="error" class="error" role="alert">{{ error }}</p>
      <p v-if="!status && !error" class="muted">Asking the chips…</p>
      <p v-if="status && !status.chips.length" class="muted">No graphics chip found: apps convert video on the processor.</p>

      <div v-for="c in status?.chips ?? []" :key="c.slot" class="hw gpu">
        <div class="gpu__head">
          <p class="hw__name">
            {{ c.name }}
            <span class="sub">{{ sub(c) }}</span>
          </p>
          <span :class="['badge', BADGES[c.state].kind]">{{ BADGES[c.state].label }}</span>
        </div>

        <dl v-if="c.kind" class="hw__facts">
          <div>
            <dt>Driver</dt>
            <dd>
              <span :class="{ 'warn-text': !!driverNote(c) }">{{ c.driver || 'none' }}</span>
              <span v-if="driverNote(c)" class="muted small"> {{ driverNote(c) }}</span>
            </dd>
          </div>
          <div>
            <dt>Firmware</dt>
            <dd>
              <span v-if="c.firmware?.length" class="bad-text">
                not found: <span class="mono">{{ c.firmware.join(', ') }}</span>
              </span>
              <span v-else-if="c.driver">loaded</span>
              <span v-else class="muted">–</span>
            </dd>
          </div>
          <div v-if="c.decode?.length">
            <dt>Plays</dt>
            <dd>{{ c.decode.join(', ') }}</dd>
          </div>
          <div v-if="c.decode?.length">
            <dt>Converts to</dt>
            <dd>
              <template v-if="c.encode?.length">{{ c.encode.join(', ') }}</template>
              <span v-else class="warn-text">nothing: it only decodes</span>
            </dd>
          </div>
          <div v-if="c.kind === 'nvidia' && c.video">
            <dt>Video</dt>
            <dd>NVENC and NVDEC; what they handle depends on the card's generation</dd>
          </div>
          <div v-if="c.video">
            <dt>Video driver</dt>
            <dd>{{ c.video }}</dd>
          </div>
          <div v-if="c.render">
            <dt>For apps</dt>
            <dd class="mono">{{ c.render }}</dd>
          </div>
        </dl>

        <p v-if="c.video_error" class="muted small">The chip did not answer about video: {{ c.video_error }}</p>

        <div v-if="c.state === 'setup' && c.bundle" class="callout callout--stack">
          <p>
            byonas installs what this chip needs from Debian: <span class="mono">{{ c.missing?.join(' ') }}</span>.
            <template v-if="nonFree(c)">Some of it is in Debian's non-free section, which byonas adds to the package sources first.</template>
            <template v-else>Its firmware is in Debian's non-free-firmware section, which byonas adds to the package sources first if needed.</template>
            <template v-if="c.kind === 'nvidia'"> The NVIDIA driver is built for this kernel, which takes a few minutes.</template>
          </p>
          <InstallButton :name="c.bundle" label="the packages" @done="load">{{ c.missing?.join(' ') }}</InstallButton>
        </div>

        <div v-if="c.state === 'reboot'" class="callout callout--warn callout--stack">
          <p>
            The packages are in. The {{ c.drivers?.[0] }} driver
            <template v-if="c.firmware?.length">and its firmware</template> load at the next restart.
          </p>
          <button type="button" class="compact" :disabled="busy" @click="reboot">Restart now</button>
        </div>

        <div v-if="c.kind === 'nvidia' && status?.secure_boot && status.key_enrolled === false" class="callout callout--bad callout--stack">
          <p>
            Secure Boot is on, and the firmware does not know the key the NVIDIA driver is signed with, so it will not load. Run this on the
            NAS as root and choose a one-time password; at the next restart a blue screen (MokManager) asks to enroll the key: choose Enroll
            MOK and type that password.
          </p>
          <pre class="console">mokutil --import /var/lib/dkms/mok.pub</pre>
        </div>

        <p v-if="c.kind === 'nvidia' && !status?.toolkit" class="muted small">
          Giving this card to an app also needs NVIDIA's container toolkit, which Debian does not have. byonas does not add NVIDIA's own
          package source yet.
        </p>
        <p v-if="c.state === 'virtual'" class="muted small">The emulated card of a virtual machine: it converts no video.</p>
        <p v-if="c.state === 'other'" class="muted small">byonas has no packages for chips of this maker.</p>
      </div>
    </div>
  </section>
</template>
