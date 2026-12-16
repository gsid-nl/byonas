<script setup lang="ts">
import { computed, ref } from 'vue'
import { encode } from 'uqr'
import { Copy, Download, Laptop, Monitor, Smartphone, Terminal } from '@lucide/vue'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import FormField from './components/FormField.vue'
import LogView from './components/LogView.vue'
import Notice from './components/Notice.vue'
import { addVpnDevice, allowVpnAgent, Unauthorized, type VpnAgent, type VpnDevice, type VpnServer } from './api'
import EditDialog from './EditDialog.vue'
import linuxSetup from './vpn-linux.sh?raw'

// A device's way in: a QR code for a phone, one setup file for Linux, the
// WireGuard file for the rest, each with the steps for that device only. It
// holds the device's private key, which the NAS does not keep: it is here
// now and never again.

const props = defineProps<{ renew: VpnDevice | null; server: VpnServer }>()
const emit = defineEmits<{ close: []; saved: []; unauthorized: [] }>()

const KINDS = [
  { id: 'phone', label: 'Phone or tablet', icon: Smartphone },
  { id: 'linux', label: 'Linux computer', icon: Laptop },
  { id: 'desktop', label: 'Windows or Mac', icon: Monitor },
  { id: 'other', label: 'Something else', icon: Terminal },
] as const
const kind = ref<(typeof KINDS)[number]['id']>('phone')

const name = ref(props.renew?.name ?? '')
const conf = ref('')
const error = ref('')
const busy = ref(false)
const copied = ref(false)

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

// Machines that back up with the byonas agent, and are not in yet: they
// need no code or file.
const machines = computed(() =>
  Object.entries(props.server.agents)
    .filter(([m]) => !props.server.devices.some((d) => d.agent === m))
    .map(([m, a]) => ({ name: m, able: a.able, why: a.able ? '' : why(a) }))
    .sort((a, b) => a.name.localeCompare(b.name)),
)
function why(a: VpnAgent): string {
  if (a.outdated) return 'its agent is older, and updates itself when the machine is on'
  if (a.os === 'darwin') return 'the agent cannot do this on a Mac yet: use the steps below'
  if (!a.seen) return 'not heard of since byonas started: is it on?'
  return a.os === 'linux' ? 'this needs NetworkManager on the machine' : 'the agent cannot do this here'
}

async function allow(machine: string) {
  busy.value = true
  error.value = ''
  try {
    await allowVpnAgent(machine)
    emit('saved')
    emit('close')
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

// The name of the tunnel on a computer, after the NAS: at most 15 plain
// characters. With -vpn behind it, it is a command there.
const tunnel = window.location.hostname.split('.')[0]!.toLowerCase().replace(/[^a-z0-9-]/g, '').replace(/^[\d-]+/, '').slice(0, 15) || 'nas'
const url = computed(() => `https://${props.server.address}${window.location.port ? `:${window.location.port}` : ''}/`)
const command = `sudo sh ~/Downloads/${tunnel}-vpn.sh`
const title = `VPN to ${tunnel}`

function save(file: string, text: string) {
  const a = document.createElement('a')
  a.href = URL.createObjectURL(new Blob([text], { type: 'application/octet-stream' }))
  a.download = file
  a.click()
  URL.revokeObjectURL(a.href)
}
const saveConf = () => save(`${tunnel}.conf`, conf.value)
function saveSetup() {
  const fill: Record<string, string> = { NAME: tunnel, TITLE: title, ADDRESS: props.server.address ?? '', URL: url.value, CONF: conf.value.trim() }
  save(`${tunnel}-vpn.sh`, linuxSetup.replace(/@([A-Z]+)@/g, (all, k: string) => fill[k] ?? all))
}
async function copy() {
  await navigator.clipboard.writeText(command)
  copied.value = true
}

function close() {
  if (conf.value && !window.confirm('Is the device set up? What is here is not shown again; with New code you can always make another.')) return
  emit('close')
}

const list = 'grid list-decimal gap-3 pl-5 marker:font-semibold marker:text-muted-foreground'
const link = 'font-medium text-primary underline-offset-4 hover:underline'
</script>

<template>
  <EditDialog :title="renew ? `New code for ${renew.name}` : conf ? name : 'Add a device'" @close="close">
    <form v-if="!conf" class="grid gap-4 p-5" @submit.prevent="make">
      <div v-if="!renew && machines.length" class="grid gap-3 border-b pb-5">
        <h3 class="font-semibold">A machine with the byonas agent</h3>
        <p>One click, nothing to do on the machine. The agent turns the VPN on when the machine is away, and off at home; the tray icon there has a switch for it.</p>
        <ul class="grid gap-2">
          <li v-for="m in machines" :key="m.name" class="flex flex-wrap items-center justify-between gap-x-4 gap-y-1">
            <span>
              <strong>{{ m.name }}</strong>
              <span v-if="m.why" class="block text-xs text-muted-foreground">{{ m.why }}</span>
            </span>
            <Button v-if="m.able" type="button" size="sm" :disabled="busy" @click="allow(m.name)">Give access</Button>
          </li>
        </ul>
        <p class="text-sm text-muted-foreground">On Windows the agent installs WireGuard for Windows, when it is not there yet.</p>
      </div>
      <h3 v-if="!renew && machines.length" class="font-semibold">A phone, or another device</h3>
      <p v-if="renew">This makes new keys for {{ renew.name }}. What it uses now stops working at once, so do this with the device at hand.</p>
      <template v-else>
        <p>One entry per device, so that a lost phone can be removed without touching the others. The steps for your device come next.</p>
        <FormField label="Name">
          <Input v-model="name" required maxlength="40" placeholder="for example: Phone of Anna" :autofocus="!machines.length" />
        </FormField>
      </template>
      <Notice v-if="error" kind="bad"><pre class="font-mono text-xs whitespace-pre-wrap">{{ error }}</pre></Notice>
      <div class="flex flex-wrap gap-3">
        <Button type="submit" :disabled="busy">{{ busy ? 'Making…' : 'Next' }}</Button>
        <Button variant="ghost" type="button" @click="emit('close')">Cancel</Button>
      </div>
    </form>

    <div v-else class="grid gap-5 p-5">
      <div class="grid gap-2">
        <h3 class="font-semibold">What is {{ name }}?</h3>
        <div class="flex flex-wrap gap-2">
          <Button v-for="k in KINDS" :key="k.id" type="button" :variant="kind === k.id ? 'default' : 'outline'" :aria-pressed="kind === k.id" @click="kind = k.id">
            <component :is="k.icon" />{{ k.label }}
          </Button>
        </div>
      </div>

      <div v-if="kind === 'phone'" class="grid items-start gap-5 md:grid-cols-[auto_minmax(0,1fr)]">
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
        <ol :class="list">
          <li>Install the app <strong>WireGuard</strong> from the Play Store or the App Store.</li>
          <li>In the app, tap <strong>+</strong>, then <strong>Scan from QR code</strong>, and scan this one. Give it a name, such as Home.</li>
          <li>
            Try it: turn the phone's Wi-Fi off, turn the VPN on in the app, and open <a :class="link" :href="url" target="_blank" rel="noopener">{{ url }}</a
            >. The browser warns about the certificate, as it is made for a name and not for this address.
          </li>
          <li>
            Turn it off at home. An iPhone can do that by itself: edit the tunnel, and under On-Demand choose Cellular, and Wi-Fi except your own network.
          </li>
        </ol>
      </div>

      <ol v-else-if="kind === 'linux'" :class="list">
        <li>
          On {{ name }}, save the setup file. Are you on another computer now, then copy the file over.
          <div class="mt-2"><Button type="button" @click="saveSetup"><Download />Save {{ tunnel }}-vpn.sh</Button></div>
        </li>
        <li>
          On {{ name }}, open a terminal and run this. Is your downloads folder called something else, then use that name.
          <div class="mt-2 grid gap-2">
            <LogView>{{ command }}</LogView>
            <div><Button variant="outline" size="sm" type="button" @click="copy"><Copy />{{ copied ? 'Copied' : 'Copy' }}</Button></div>
          </div>
        </li>
        <li>
          Done. <strong>{{ title }}</strong> is in your applications menu now: one click turns the VPN on, the next one off. In a terminal it is
          <code class="font-mono text-[0.9em]">{{ tunnel }}-vpn on</code> and <code class="font-mono text-[0.9em]">{{ tunnel }}-vpn off</code>.
        </li>
        <li>
          Try it away from home, or with your phone as a hotspot: turn it on and open <a :class="link" :href="url" target="_blank" rel="noopener">{{ url }}</a
          >. Forgot to turn it off at home? That does no harm.
        </li>
      </ol>

      <ol v-else-if="kind === 'desktop'" :class="list">
        <li>
          On {{ name }}, install WireGuard: on Windows from
          <a :class="link" href="https://www.wireguard.com/install/" target="_blank" rel="noopener">wireguard.com/install</a>, on a Mac from the App Store.
        </li>
        <li>
          Save the file. Are you on another computer now, then copy it over.
          <div class="mt-2"><Button type="button" @click="saveConf"><Download />Save {{ tunnel }}.conf</Button></div>
        </li>
        <li>In WireGuard, choose <strong>Import tunnel(s) from file</strong>, pick the file, and press <strong>Activate</strong>.</li>
        <li>
          Try it away from home, or with your phone as a hotspot: open <a :class="link" :href="url" target="_blank" rel="noopener">{{ url }}</a
          >.
        </li>
        <li>Turn it off at home: with it on, the computer looks for the home network through the VPN. After that, delete the file you saved.</li>
      </ol>

      <div v-else class="grid gap-3">
        <p>
          This is a normal WireGuard file, for a router or a Linux machine without a desktop, for example. With wireguard-tools, put it in /etc/wireguard and turn
          it on with <code class="font-mono text-[0.9em]">sudo wg-quick up {{ tunnel }}</code
          >. A desktop does not show tunnels from that folder: choose Linux computer for those.
        </p>
        <div><Button type="button" @click="saveConf"><Download />Save {{ tunnel }}.conf</Button></div>
      </div>

      <Notice kind="warn" title="Shown once">
        <p>Whoever has this code or file gets in as {{ name }}. The NAS does not keep it. Lost it, or lost the device? New code and Remove are on the VPN page.</p>
      </Notice>
      <div><Button type="button" variant="outline" @click="close">Done</Button></div>
    </div>
  </EditDialog>
</template>
