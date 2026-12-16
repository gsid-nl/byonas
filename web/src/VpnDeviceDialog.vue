<script setup lang="ts">
import { computed, ref } from 'vue'
import { encode } from 'uqr'
import { Download } from '@lucide/vue'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import FormField from './components/FormField.vue'
import LogView from './components/LogView.vue'
import Notice from './components/Notice.vue'
import { addVpnDevice, Unauthorized, type VpnDevice } from './api'
import EditDialog from './EditDialog.vue'

// A device's code for the WireGuard app. It holds the device's private key,
// which the NAS does not keep: it is here now and never again.

const props = defineProps<{ renew: VpnDevice | null }>()
const emit = defineEmits<{ close: []; saved: []; unauthorized: [] }>()

const name = ref(props.renew?.name ?? '')
const conf = ref('')
const error = ref('')
const busy = ref(false)

async function make() {
  busy.value = true
  error.value = ''
  try {
    const d = await addVpnDevice(name.value.trim(), !!props.renew)
    name.value = d.name
    conf.value = d.conf
    emit('saved')
  } catch (e) {
    if (e instanceof Unauthorized) emit('unauthorized')
    else error.value = (e as Error).message
  } finally {
    busy.value = false
  }
}

// One path with a square per dark module; the light border around it is
// part of the code.
const qr = computed(() => {
  if (!conf.value) return null
  const { size, data } = encode(conf.value, { ecc: 'L', border: 4 })
  let path = ''
  data.forEach((line, y) => line.forEach((dark, x) => dark && (path += `M${x} ${y}h1v1h-1z`)))
  return { size, path }
})

// The app names the tunnel after the file: at most 15 plain characters.
const tunnel = window.location.hostname.split('.')[0]!.replace(/[^A-Za-z0-9_-]/g, '').replace(/^\d+$/, '').slice(0, 15) || 'nas'
const fileName = `${tunnel}.conf`

function download() {
  const a = document.createElement('a')
  a.href = URL.createObjectURL(new Blob([conf.value], { type: 'text/plain' }))
  a.download = fileName
  a.click()
  URL.revokeObjectURL(a.href)
}

function close() {
  if (conf.value && !window.confirm('Did you scan or save it? The code is not shown again; a new one can be made.')) return
  emit('close')
}
</script>

<template>
  <EditDialog :title="renew ? `New code for ${renew.name}` : conf ? name : 'Add a device'" @close="close">
    <form v-if="!conf" class="grid gap-4 p-5" @submit.prevent="make">
      <p v-if="renew">This makes new keys for {{ renew.name }}. What it uses now stops working at once, so do this with the device at hand.</p>
      <template v-else>
        <p>One entry per device, so that a lost phone can be removed without touching the others.</p>
        <FormField label="Name">
          <Input v-model="name" required maxlength="40" placeholder="for example: Phone of Anna" autofocus />
        </FormField>
      </template>
      <Notice v-if="error" kind="bad"><pre class="font-mono text-xs whitespace-pre-wrap">{{ error }}</pre></Notice>
      <div class="flex flex-wrap gap-3">
        <Button type="submit" :disabled="busy">{{ busy ? 'Making…' : 'Make the code' }}</Button>
        <Button variant="ghost" type="button" @click="emit('close')">Cancel</Button>
      </div>
    </form>

    <div v-else class="grid gap-5 p-5">
      <div class="grid items-start gap-5 md:grid-cols-[auto_minmax(0,1fr)]">
        <svg
          v-if="qr"
          :viewBox="`0 0 ${qr.size} ${qr.size}`"
          class="w-full max-w-80 justify-self-center rounded-lg bg-white md:w-80"
          shape-rendering="crispEdges"
          role="img"
          :aria-label="`QR code for ${name}`"
        >
          <path :d="qr.path" fill="#000" />
        </svg>
        <div class="grid content-start gap-4">
          <Notice kind="warn" title="Shown once">
            <p>Whoever has this code gets in as {{ name }}. The NAS does not keep it: scan or save it now.</p>
          </Notice>
          <div class="grid gap-1.5">
            <h3 class="font-semibold">On a phone or tablet</h3>
            <p>Install WireGuard from the app store, tap +, choose Scan from QR code, and give it a name. Turn it on when you are away, and off at home. Only traffic for home goes through it.</p>
          </div>
          <div class="grid gap-1.5">
            <h3 class="font-semibold">On a laptop</h3>
            <p>On Windows and macOS: install WireGuard from wireguard.com/install, save the file and import it in the app. Turn it off at home.</p>
            <p>On Linux with a desktop, NetworkManager takes the file. In the folder it was saved in:</p>
            <LogView>{{ `sudo nmcli connection import type wireguard file ${fileName}\nsudo nmcli connection modify ${tunnel} connection.autoconnect no` }}</LogView>
            <p>
              Then <code class="font-mono text-[0.9em]">nmcli connection up {{ tunnel }}</code> turns it on and
              <code class="font-mono text-[0.9em]">nmcli connection down {{ tunnel }}</code> off. A file in /etc/wireguard works too, with wg-quick, but the desktop does
              not show it.
            </p>
            <div><Button variant="outline" type="button" @click="download"><Download />Save the file</Button></div>
          </div>
        </div>
      </div>
      <div><Button type="button" @click="close">Done</Button></div>
    </div>
  </EditDialog>
</template>
