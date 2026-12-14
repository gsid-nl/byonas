<script setup lang="ts">
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import FormField from './components/FormField.vue'
import LogView from './components/LogView.vue'
import ListCheck from './components/ListCheck.vue'
import Notice from './components/Notice.vue'
import EditDialog from './EditDialog.vue'
import { computed, ref } from 'vue'
import { setBond, setNetconf, unbondNetwork, Unauthorized, type NetConfig, type NetTry } from './api'
import { BOND_MODES, NET_V4, NET_V6 } from './choices'
import ChoicePicker from './ChoicePicker.vue'
import HelpForm from './HelpForm.vue'
import HelpSection from './HelpSection.vue'

// One port's settings in a dialog, as most systems have them: IPv4 and
// IPv6 from DHCP or fixed, DNS servers, MTU. A bond has the same, with its
// mode and ports on top; candidates are the ports it may have. Saving
// tries the change with a rollback armed; the card then asks to keep it.

const props = defineProps<{ config: NetConfig; via: boolean; candidates?: NetConfig[] }>()
const emit = defineEmits<{ close: []; saved: [res: NetTry, next: string, touched: string[]]; unauthorized: [] }>()


const c = props.config
const isBond = c.kind === 'bond'
const newBond = isBond && !c.stack
const fresh = !c.stack && !isBond
const bond = ref({ name: c.interface, mode: c.bond?.mode ?? 'active-backup', ports: [...(c.bond?.ports ?? [])] })
const portOf = (name: string) => props.candidates?.find((p) => p.interface === name)
// A bond is written in the stack of its ports; a port nothing sets up yet
// can join networkd or ifupdown.
const writer = computed(() => {
  if (c.writer) return c.writer
  const picked = bond.value.ports.map(portOf).filter((p): p is NetConfig => !!p)
  return picked.find((p) => p.stack)?.writer || picked[0]?.writer || 'networkd'
})
const file = c.new_file ?? c.file ?? ''
const portChoices = computed(() =>
  (props.candidates ?? []).map((p) => {
    const w = writer.value
    const fits = bond.value.ports.length === 0 || p.master === c.interface || p.writer === w || (!p.stack && w !== 'netplan')
    const picked = bond.value.ports.includes(p.interface)
    return { name: p.interface, note: p.master === c.interface ? 'in this bond' : portNote(p), blocked: !picked && !fits ? `set up by ${p.stack}, the bond by ${w}` : '' }
  }),
)
function portNote(p: NetConfig): string {
  if (!p.stack) return 'not set up'
  if (p.ipv4.mode === 'dhcp') return 'DHCP now'
  if (p.ipv4.mode === 'static') return `${p.ipv4.addresses[0]} now`
  return ''
}
const form = ref({
  v4: fresh ? 'dhcp' : c.ipv4.mode,
  v4addr: c.ipv4.addresses[0] ?? '',
  v4gw: c.ipv4.gateway ?? '',
  v6: fresh ? 'auto' : c.ipv6.mode,
  v6addr: c.ipv6.addresses[0] ?? '',
  v6gw: c.ipv6.gateway ?? '',
  dns: c.dns.join(' '),
  mtu: c.mtu ? String(c.mtu) : '',
})
const error = ref('')
const busy = ref(false)

const STACKS: Record<string, string> = { networkd: 'systemd-networkd', netplan: 'netplan', ifupdown: 'ifupdown', networkmanager: 'NetworkManager' }
const FAMILY_WORDS: Record<string, string> = { dhcp: 'by DHCP', static: 'fixed', auto: 'automatic', off: 'off' }
const setBy = computed(() => {
  if (!c.stack) return 'Nothing sets this port up yet.'
  return `Set up by ${STACKS[c.stack] ?? c.stack}${c.file ? ` in ${c.file}` : ''}.`
})

// What ifupdown cannot do: IPv6 stays on, and an MTU needs a fixed address.
const V6_OFF_IFUPDOWN = { off: 'ifupdown has no way to switch IPv6 off for one port' }
const mtuBlocked = computed(() => writer.value === 'ifupdown' && form.value.v4 !== 'static' && form.value.v6 !== 'static')

async function save() {
  const f = form.value
  error.value = ''
  if (isBond && bond.value.ports.length < 2) {
    error.value = 'A bond needs at least two ports.'
    return
  }
  busy.value = true
  try {
    const body = {
      ipv4: { mode: f.v4, addresses: f.v4 === 'static' ? [f.v4addr.trim()] : [], gateway: f.v4 === 'static' ? f.v4gw.trim() : '' },
      ipv6: { mode: f.v6, addresses: f.v6 === 'static' ? [f.v6addr.trim()] : [], gateway: f.v6 === 'static' ? f.v6gw.trim() : '' },
      dns: f.dns.split(/[\s,]+/).filter(Boolean),
      mtu: f.mtu ? Number(f.mtu) : 0,
    }
    const b = bond.value
    const res = isBond ? await setBond(b.name.trim(), { mode: b.mode, ports: b.ports, ...body }) : await setNetconf(c.interface, body)
    const touched = isBond ? [b.name.trim(), ...b.ports, ...(c.bond?.ports ?? [])] : [c.interface]
    emit('saved', res, f.v4 === 'static' ? f.v4addr.split('/')[0] : '', touched)
    emit('close')
  } catch (e) {
    if (e instanceof Unauthorized) emit('unauthorized')
    else error.value = (e as Error).message
  } finally {
    busy.value = false
  }
}

// Taking the bond apart: its first port takes its addresses.
async function unbond() {
  const first = c.bond?.ports[0]
  if (!window.confirm(`Take ${c.interface} apart? ${first} gets its addresses; the other ports are left without a setup.`)) return
  error.value = ''
  busy.value = true
  try {
    const res = await unbondNetwork(c.interface)
    emit('saved', res, c.ipv4.mode === 'static' ? (c.ipv4.addresses[0] ?? '').split('/')[0] : '', [c.interface, ...(c.bond?.ports ?? [])])
    emit('close')
  } catch (e) {
    if (e instanceof Unauthorized) emit('unauthorized')
    else error.value = (e as Error).message
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <EditDialog :title="newBond ? 'New bond' : c.interface" :mono="!newBond" @close="emit('close')">
    <template #subtitle>
      <template v-if="!newBond">{{ setBy }}<template v-if="c.mac"> MAC address <span class="font-mono">{{ c.mac }}</span>.</template></template>
      <template v-else>Two or more ports as one interface: a cable or switch port can fail without the NAS going offline.</template>
    </template>

    <div v-if="!c.editable" class="grid gap-4 p-5">
      <Notice kind="warn">byonas leaves this {{ isBond ? 'bond' : 'port' }} alone: {{ c.why }}.</Notice>
      <p v-for="x in [c, ...(c.also ?? [])].filter((x) => x.stack)" :key="x.stack">
        <strong>{{ STACKS[x.stack] ?? x.stack }}</strong>
        <template v-if="x.connection"> (connection “{{ x.connection }}”)</template>:
        IPv4 {{ FAMILY_WORDS[x.ipv4.mode] ?? x.ipv4.mode }}<template v-if="x.ipv4.addresses.length"> {{ x.ipv4.addresses.join(', ') }}</template><template v-if="x.ipv4.gateway">, gateway {{ x.ipv4.gateway }}</template>;
        IPv6 {{ FAMILY_WORDS[x.ipv6.mode] ?? x.ipv6.mode }}<template v-if="x.ipv6.addresses.length"> {{ x.ipv6.addresses.join(', ') }}</template><template v-if="x.ipv6.gateway">, gateway {{ x.ipv6.gateway }}</template>;
        DNS {{ x.dns.length ? x.dns.join(', ') : 'from the network' }}.
        <span v-if="x.file" class="text-sm text-muted-foreground"><br />In <span class="font-mono">{{ x.file }}</span></span>
      </p>
      <div class="flex flex-wrap items-end gap-3">
        <Button variant="outline" type="button" @click="emit('close')">Close</Button>
      </div>
    </div>

    <form v-else class="grid gap-4 p-5" @submit.prevent="save">
      <Notice v-if="via" kind="warn">
        You reach byonas through this {{ isBond ? 'bond' : 'port' }}. If the change cuts the connection, nothing is lost: unless you keep it, the old settings come
        back by themselves after two minutes.
      </Notice>
      <HelpForm>
        <template #intro>
          <template v-if="isBond">
            <p v-if="writer === 'ifupdown'">
              byonas writes the bond's stanza in <span class="font-mono">{{ file || '/etc/network/interfaces' }}</span>, where the ports' stanzas
              were, with the bond- options of ifenslave. Two seconds after you save, ifup brings the bond up.
            </p>
            <p v-else-if="writer === 'netplan'">
              byonas puts the bond under bonds in the netplan file of its ports, whose entries lose their addresses. netplan generate checks
              the result first.
            </p>
            <p v-else>byonas writes a .netdev and a .network for the bond and one per port, and has networkd load them two seconds after you save.</p>
            <p class="text-muted-foreground">The addresses below belong to the bond; the ports get none of their own. The bond takes the MAC address of its first port, so a fixed DHCP lease stays.</p>
            <p class="text-muted-foreground">For two minutes the change waits: keep it from this page, or from the new address. Otherwise the old settings come back.</p>
          </template>
          <p v-else-if="writer === 'ifupdown'">
            byonas rewrites this port's stanzas in <span class="font-mono">{{ file }}</span>, the rest of the file stays as it is. Two seconds
            after you save, ifdown takes the port down by the old stanzas and ifup brings it up by the new ones.
          </p>
          <template v-else-if="writer === 'netplan'">
            <p>
              byonas changes this port's entry in <span class="font-mono">{{ file }}</span>: other entries, comments and their order stay, the
              indentation may change. netplan generate checks the result first; two seconds after you save networkd loads it.
            </p>
            <p v-if="file.includes('cloud-init')" class="text-muted-foreground">
              cloud-init wrote this file. It writes it again only on a new instance, but to be sure it never does, put
              <span class="font-mono">network: {config: disabled}</span> in /etc/cloud/cloud.cfg.d/99-disable-network-config.cfg.
            </p>
          </template>
          <p v-else>byonas writes the port's file of systemd-networkd, and has networkd load it two seconds after you save.</p>
          <p class="text-muted-foreground">For two minutes the change waits: keep it from this page, or from the new address. Otherwise the old settings come back.</p>
        </template>
        <template v-if="isBond">
          <HelpSection title="Bond">
            <FormField v-if="newBond" label="Name">
              <Input v-model="bond.name" class="font-mono" required pattern="[A-Za-z0-9_.\-]{1,15}" spellcheck="false" />
            </FormField>
            <fieldset class="grid gap-2.5">
              <legend class="mb-2 text-sm font-medium">Ports</legend>
              <label v-for="p in portChoices" :key="p.name" class="flex flex-wrap items-center gap-2 text-sm" :title="p.blocked || undefined">
                <ListCheck v-model="bond.ports" :value="p.name" :disabled="!!p.blocked" />
                <span class="font-mono">{{ p.name }}</span>
                <span class="text-muted-foreground">{{ p.blocked || p.note }}</span>
              </label>
            </fieldset>
            <template #help>
              <p>The first port ticked gives the bond its MAC address. Ports already in use lose their own addresses: the bond has them.</p>
              <p class="text-muted-foreground">byonas only bonds ports set up by the same network stack.</p>
            </template>
          </HelpSection>
          <ChoicePicker v-model="bond.mode" :topic="BOND_MODES" label="Mode" :name="`mode-${c.interface}`" />
        </template>
        <ChoicePicker v-model="form.v4" :topic="NET_V4" label="IPv4" :name="`v4-${c.interface}`" />
        <HelpSection v-if="form.v4 === 'static'" title="IPv4 address">
          <div class="flex flex-wrap items-end gap-3">
            <FormField label="Address with prefix length">
              <Input v-model="form.v4addr" class="font-mono" required placeholder="192.168.1.10/24" spellcheck="false" />
            </FormField>
            <FormField label="Gateway (router)">
              <Input v-model="form.v4gw" class="font-mono" placeholder="192.168.1.1" spellcheck="false" />
            </FormField>
          </div>
          <template #help>
            <p>/24 is the usual home network: the first three numbers are the network, the last one the machine. Pick one outside the router's DHCP range.</p>
            <p class="text-muted-foreground">The gateway is the router, which leads to the internet. Without it the NAS only reaches its own network.</p>
          </template>
        </HelpSection>
        <ChoicePicker
          v-model="form.v6"
          :topic="NET_V6"
          label="IPv6"
          :name="`v6-${c.interface}`"
          :disabled="writer === 'ifupdown' ? V6_OFF_IFUPDOWN : undefined"
        />
        <HelpSection v-if="form.v6 === 'static'" title="IPv6 address">
          <div class="flex flex-wrap items-end gap-3">
            <FormField label="Address with prefix length">
              <Input v-model="form.v6addr" class="font-mono" required placeholder="2001:db8::10/64" spellcheck="false" />
            </FormField>
            <FormField label="Gateway">
              <Input v-model="form.v6gw" class="font-mono" placeholder="fe80::1" spellcheck="false" />
            </FormField>
          </div>
          <template #help>
            <p>Almost always /64. The gateway is often the router's link-local address, starting with fe80::.</p>
          </template>
        </HelpSection>
        <HelpSection title="DNS servers">
          <FormField label="DNS servers (optional, separated by spaces)">
            <Input v-model="form.dns" class="font-mono" placeholder="192.168.1.1 9.9.9.9" spellcheck="false" />
          </FormField>
          <p v-if="c.kept?.some((k) => k.endsWith('UseDNS=no'))" class="text-sm text-muted-foreground">
            The file says not to take DNS servers from DHCP (UseDNS=no, kept below): only the ones here and those set elsewhere on the NAS count.
          </p>
          <template #help>
            <p>The servers that turn names into addresses. With DHCP the router's come too; these are added to them.</p>
            <p class="text-muted-foreground">With a fixed address and no DNS servers, the NAS cannot look up names: updates and app images then fail.</p>
            <p v-if="writer === 'ifupdown'" class="text-muted-foreground">ifupdown hands them on through resolvconf or systemd-resolved; without either, byonas refuses them.</p>
          </template>
        </HelpSection>
        <HelpSection title="MTU">
          <FormField label="MTU (optional, bytes)">
            <Input v-model="form.mtu" inputmode="numeric" pattern="[0-9]*" placeholder="1500" :disabled="mtuBlocked && !form.mtu" />
          </FormField>
          <p v-if="mtuBlocked" class="text-sm text-muted-foreground">ifupdown sets an MTU only together with a fixed address; with DHCP the DHCP server can hand one out.</p>
          <template #help>
            <p>The largest packet on the wire. Empty keeps the default, 1500.</p>
            <p>9000 (jumbo frames) lowers the CPU load of large transfers a little, but only when every switch and machine on the path is set to it too; otherwise large transfers stall while small ones work.</p>
          </template>
        </HelpSection>
        <div v-if="c.kept?.length" class="text-sm text-muted-foreground">
          Kept as they are in {{ c.file }}, settings byonas does not change:
          <ul class="mt-1 grid list-disc gap-0.5 pl-5">
            <li v-for="k in c.kept" :key="k" class="font-mono">{{ k }}</li>
          </ul>
        </div>
        <LogView v-if="error" class="text-bad">{{ error }}</LogView>
        <div class="flex flex-wrap items-end gap-3">
          <Button type="submit" :disabled="busy">{{ busy ? 'Saving…' : 'Save and try' }}</Button>
          <Button variant="ghost" type="button" @click="emit('close')">Cancel</Button>
          <Button v-if="isBond && !newBond" variant="destructive" class="sm:ml-auto" type="button" :disabled="busy" @click="unbond">Take the bond apart</Button>
        </div>
      </HelpForm>
    </form>
  </EditDialog>
</template>
