<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { confirmNetwork, getNetconf, setNetconf, undoNetwork, Unauthorized, type NetConfig, type NetconfStatus, type NetInterface } from './api'
import { NET_V4, NET_V6 } from './choices'
import ChoicePicker from './ChoicePicker.vue'
import HelpForm from './HelpForm.vue'
import HelpSection from './HelpSection.vue'

// How each ethernet port gets its addresses, and changing that. A change
// goes in with a rollback armed: unless it is kept within two minutes, the
// old setup comes back by itself, so a mistake cannot lock you out.

const props = defineProps<{ interfaces: NetInterface[] }>()
const emit = defineEmits<{ unauthorized: []; changed: [] }>()

const status = ref<NetconfStatus | null>(null)
const error = ref('')
const busy = ref('')
const now = ref(Date.now() / 1000)
const TOKEN_KEY = 'byonas-net-token'
const token = ref(sessionStorage.getItem(TOKEN_KEY) ?? '')
// Where to keep the change when this address stops answering.
const newAddress = ref('')
const lost = ref(false)

interface Form {
  iface: string
  writer: string
  file: string
  v4: string
  v4addr: string
  v4gw: string
  v6: string
  v6addr: string
  v6gw: string
  dns: string
  mtu: string
}
const editing = ref<Form | null>(null)
const formError = ref('')

function fail(e: unknown) {
  if (e instanceof Unauthorized) emit('unauthorized')
  else error.value = (e as Error).message
}

async function load() {
  try {
    status.value = await getNetconf()
    error.value = ''
    lost.value = false
    if (!status.value.pending) forgetToken()
  } catch (e) {
    if (status.value?.pending) lost.value = true
    else fail(e)
  }
}

function forgetToken() {
  token.value = ''
  newAddress.value = ''
  sessionStorage.removeItem(TOKEN_KEY)
}

let timer = 0
onMounted(() => {
  load()
  timer = window.setInterval(() => {
    now.value = Date.now() / 1000
    if (status.value?.pending) load()
  }, 2000)
})
onBeforeUnmount(() => clearInterval(timer))

const left = computed(() => {
  const s = Math.max(0, Math.round((status.value?.pending?.deadline ?? 0) - now.value))
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')}`
})

const configs = computed(() => status.value?.configs ?? [])

// The port this browser reaches the NAS through, if it uses an address.
const host = window.location.hostname.replace(/^\[|\]$/g, '')
const viaPort = computed(() => props.interfaces.find((i) => i.addresses.some((a) => a.address === host))?.name ?? '')

function how(c: NetConfig): string {
  const v4 = { dhcp: 'IPv4 from DHCP', static: `IPv4 ${c.ipv4.addresses.join(', ')}`, off: 'no IPv4' }[c.ipv4.mode] ?? c.ipv4.mode
  const v6 = { auto: 'IPv6 automatic', static: `IPv6 ${c.ipv6.addresses.join(', ')}`, off: 'no IPv6' }[c.ipv6.mode] ?? c.ipv6.mode
  return `${v4}, ${v6}${c.mtu ? `, MTU ${c.mtu}` : ''}`
}

// What ifupdown cannot do: IPv6 stays on, and an MTU needs a fixed address.
const V6_OFF_IFUPDOWN = { off: 'ifupdown has no way to switch IPv6 off for one port' }
const mtuBlocked = computed(() => editing.value?.writer === 'ifupdown' && editing.value.v4 !== 'static' && editing.value.v6 !== 'static')

const STACKS: Record<string, string> = { networkd: 'systemd-networkd', netplan: 'netplan', ifupdown: 'ifupdown', networkmanager: 'NetworkManager' }

function startEdit(c: NetConfig) {
  const fresh = !c.stack
  editing.value = {
    iface: c.interface,
    writer: c.writer ?? 'networkd',
    file: c.new_file ?? c.file ?? '',
    v4: fresh ? 'dhcp' : c.ipv4.mode,
    v4addr: c.ipv4.addresses[0] ?? '',
    v4gw: c.ipv4.gateway ?? '',
    v6: fresh ? 'auto' : c.ipv6.mode,
    v6addr: c.ipv6.addresses[0] ?? '',
    v6gw: c.ipv6.gateway ?? '',
    dns: c.dns.join(' '),
    mtu: c.mtu ? String(c.mtu) : '',
  }
  formError.value = ''
}

async function save() {
  const f = editing.value!
  formError.value = ''
  busy.value = 'save'
  try {
    const res = await setNetconf(f.iface, {
      ipv4: { mode: f.v4, addresses: f.v4 === 'static' ? [f.v4addr.trim()] : [], gateway: f.v4 === 'static' ? f.v4gw.trim() : '' },
      ipv6: { mode: f.v6, addresses: f.v6 === 'static' ? [f.v6addr.trim()] : [], gateway: f.v6 === 'static' ? f.v6gw.trim() : '' },
      dns: f.dns.split(/[\s,]+/).filter(Boolean),
      mtu: f.mtu ? Number(f.mtu) : 0,
    })
    token.value = res.token
    sessionStorage.setItem(TOKEN_KEY, res.token)
    // Reached through this port on an address that is going away: the
    // change is kept from the new address.
    const next = f.v4 === 'static' ? f.v4addr.split('/')[0] : ''
    if (viaPort.value === f.iface && next && next !== host) {
      const port = window.location.port ? `:${window.location.port}` : ''
      newAddress.value = `${window.location.protocol}//${next}${port}/#confirm=${res.token}`
    }
    editing.value = null
    await load()
    // networkd loads the change two seconds from now.
    window.setTimeout(() => emit('changed'), 3500)
  } catch (e) {
    if (e instanceof Unauthorized) emit('unauthorized')
    else formError.value = (e as Error).message
  } finally {
    busy.value = ''
  }
}

async function keep() {
  busy.value = 'keep'
  try {
    await confirmNetwork(token.value)
    forgetToken()
    await load()
    emit('changed')
  } catch (e) {
    fail(e)
  } finally {
    busy.value = ''
  }
}

async function undo() {
  busy.value = 'undo'
  try {
    await undoNetwork()
    forgetToken()
    await load()
    emit('changed')
  } catch (e) {
    fail(e)
  } finally {
    busy.value = ''
  }
}
</script>

<template>
  <div class="card__body netsetup">
    <p v-if="error" class="error" role="alert">{{ error }}</p>

    <div v-if="status?.pending" class="callout callout--warn callout--stack" role="status">
      <strong>The change of {{ status.pending.interface }} goes back in {{ left }} unless you keep it.</strong>
      <span v-if="lost">
        This address no longer answers.
        <template v-if="newAddress">Open <a :href="newAddress">{{ newAddress.split('/#')[0] }}</a> to keep the change there.</template>
        <template v-else>Open byonas on the port's new address to keep the change, or wait: the old setup comes back by itself.</template>
      </span>
      <template v-else-if="status.pending.failed">
        <span>Loading the change failed, so it is not kept: undo it, or wait.</span>
        <pre class="console">{{ status.pending.failed }}</pre>
      </template>
      <span v-else-if="!token">It was made from another browser window; keep it there, or undo it here.</span>
      <span class="actions">
        <button v-if="token && !lost && !status.pending.failed" type="button" class="primary" :disabled="!!busy" @click="keep">Keep it</button>
        <button v-if="!lost" type="button" :disabled="!!busy" @click="undo">Undo now</button>
      </span>
    </div>

    <table v-if="configs.length" class="apps">
      <thead>
        <tr>
          <th scope="col">Port</th>
          <th scope="col">Set up by</th>
          <th scope="col">How</th>
          <th scope="col"><span class="sr-only">Actions</span></th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="c in configs" :key="c.interface">
          <th scope="row">
            <span class="mono">{{ c.interface }}</span>
            <span v-if="c.interface === viaPort" class="sub">you are connected through this port</span>
          </th>
          <td>
            {{ c.stack ? STACKS[c.stack] ?? c.stack : 'nothing' }}
            <span v-if="c.file" class="sub mono">{{ c.file }}</span>
          </td>
          <td>
            <template v-if="c.stack">{{ how(c) }}</template>
            <span v-else class="muted">no addresses</span>
            <span v-if="!c.editable && c.why" class="sub">{{ c.why }}</span>
          </td>
          <td class="row-actions">
            <button v-if="c.editable" type="button" class="ghost compact" :disabled="!!busy || !!status?.pending" @click="startEdit(c)">
              {{ c.stack ? 'Change' : 'Set up' }}
            </button>
          </td>
        </tr>
      </tbody>
    </table>

    <form v-if="editing" class="netform" @submit.prevent="save">
      <h3>{{ editing.iface }}</h3>
      <p v-if="editing.iface === viaPort" class="callout callout--warn">
        You reach byonas through this port. If the change cuts the connection, nothing is lost: unless you keep it, the old setup comes
        back by itself after two minutes.
      </p>
      <HelpForm>
        <template #intro>
          <p v-if="editing.writer === 'ifupdown'">
            byonas rewrites this port's stanzas in <span class="mono">{{ editing.file }}</span>, the rest of the file stays as it is. Two seconds
            after you save, ifdown takes the port down by the old stanzas and ifup brings it up by the new ones.
          </p>
          <template v-else-if="editing.writer === 'netplan'">
            <p>
              byonas changes this port's entry in <span class="mono">{{ editing.file }}</span>: other entries, comments and their order stay,
              the indentation may change. netplan generate checks the result first; two seconds after you save networkd loads it.
            </p>
            <p v-if="editing.file.includes('cloud-init')" class="muted">
              cloud-init wrote this file. It writes it again only on a new instance, but to be sure it never does, put
              <span class="mono">network: {config: disabled}</span> in /etc/cloud/cloud.cfg.d/99-disable-network-config.cfg.
            </p>
          </template>
          <p v-else>byonas writes the port's file of systemd-networkd, and has networkd load it two seconds after you save.</p>
          <p class="muted">For two minutes the change waits: keep it from this page, or from the new address. Otherwise the old file comes back.</p>
        </template>
        <ChoicePicker v-model="editing.v4" :topic="NET_V4" label="IPv4" :name="`v4-${editing.iface}`" />
        <HelpSection v-if="editing.v4 === 'static'" title="IPv4 address">
          <div class="form-row">
            <label class="field">
              Address with prefix length
              <input v-model="editing.v4addr" class="mono" required placeholder="192.168.1.10/24" spellcheck="false" />
            </label>
            <label class="field">
              Gateway <span class="muted">(router)</span>
              <input v-model="editing.v4gw" class="mono" placeholder="192.168.1.1" spellcheck="false" />
            </label>
          </div>
          <template #help>
            <p>/24 is the usual home network: the first three numbers are the network, the last one the machine. Pick one outside the router's DHCP range.</p>
            <p class="muted">The gateway is the router, which leads to the internet. Without it the NAS only reaches its own network.</p>
          </template>
        </HelpSection>
        <ChoicePicker
          v-model="editing.v6"
          :topic="NET_V6"
          label="IPv6"
          :name="`v6-${editing.iface}`"
          :disabled="editing.writer === 'ifupdown' ? V6_OFF_IFUPDOWN : undefined"
        />
        <HelpSection v-if="editing.v6 === 'static'" title="IPv6 address">
          <div class="form-row">
            <label class="field">
              Address with prefix length
              <input v-model="editing.v6addr" class="mono" required placeholder="2001:db8::10/64" spellcheck="false" />
            </label>
            <label class="field">
              Gateway
              <input v-model="editing.v6gw" class="mono" placeholder="fe80::1" spellcheck="false" />
            </label>
          </div>
          <template #help>
            <p>Almost always /64. The gateway is often the router's link-local address, starting with fe80::.</p>
          </template>
        </HelpSection>
        <HelpSection title="DNS servers">
          <label class="field">
            DNS servers <span class="muted">(optional, separated by spaces)</span>
            <input v-model="editing.dns" class="mono" placeholder="192.168.1.1 9.9.9.9" spellcheck="false" />
          </label>
          <template #help>
            <p>The servers that turn names into addresses. With DHCP the router's come too; these are added to them.</p>
            <p v-if="editing.writer === 'ifupdown'" class="muted">ifupdown hands them on through resolvconf or systemd-resolved; without either, byonas refuses them.</p>
            <p class="muted">With a fixed address and no DNS servers, the NAS cannot look up names: updates and app images then fail.</p>
          </template>
        </HelpSection>
        <HelpSection title="MTU">
          <label class="field">
            MTU <span class="muted">(optional, bytes)</span>
            <input v-model="editing.mtu" inputmode="numeric" pattern="[0-9]*" placeholder="1500" :disabled="mtuBlocked && !editing.mtu" />
          </label>
          <p v-if="mtuBlocked" class="muted small">ifupdown sets an MTU only together with a fixed address; with DHCP the DHCP server can hand one out.</p>
          <template #help>
            <p>The largest packet on the wire. Empty keeps the default, 1500.</p>
            <p>9000 (jumbo frames) lowers the CPU load of large transfers a little, but only when every switch and machine on the path is set to it too; otherwise large transfers stall while small ones work.</p>
          </template>
        </HelpSection>
        <pre v-if="formError" class="error console">{{ formError }}</pre>
        <div class="form-row">
          <button type="submit" class="primary" :disabled="busy === 'save'">{{ busy === 'save' ? 'Saving…' : 'Save and try' }}</button>
          <button type="button" class="ghost" @click="editing = null">Cancel</button>
        </div>
      </HelpForm>
    </form>
  </div>
</template>
