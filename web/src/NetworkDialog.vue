<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { setNetconf, Unauthorized, type NetConfig, type NetTry } from './api'
import { NET_V4, NET_V6 } from './choices'
import ChoicePicker from './ChoicePicker.vue'
import HelpForm from './HelpForm.vue'
import HelpSection from './HelpSection.vue'
import Icon from './Icon.vue'

// One port's settings in a dialog, as most systems have them: IPv4 and
// IPv6 from DHCP or fixed, DNS servers, MTU. Saving tries the change with a
// rollback armed; the card then asks to keep it.

const props = defineProps<{ config: NetConfig; via: boolean }>()
const emit = defineEmits<{ close: []; saved: [res: NetTry, next: string]; unauthorized: [] }>()

const dialog = ref<HTMLDialogElement | null>(null)
onMounted(() => dialog.value?.showModal())

const c = props.config
const fresh = !c.stack
const writer = c.writer ?? 'networkd'
const file = c.new_file ?? c.file ?? ''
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
const setBy = computed(() => {
  if (!c.stack) return 'Nothing sets this port up yet.'
  return `Set up by ${STACKS[c.stack] ?? c.stack}${c.file ? ` in ${c.file}` : ''}.`
})

// What ifupdown cannot do: IPv6 stays on, and an MTU needs a fixed address.
const V6_OFF_IFUPDOWN = { off: 'ifupdown has no way to switch IPv6 off for one port' }
const mtuBlocked = computed(() => writer === 'ifupdown' && form.value.v4 !== 'static' && form.value.v6 !== 'static')

async function save() {
  const f = form.value
  error.value = ''
  busy.value = true
  try {
    const res = await setNetconf(c.interface, {
      ipv4: { mode: f.v4, addresses: f.v4 === 'static' ? [f.v4addr.trim()] : [], gateway: f.v4 === 'static' ? f.v4gw.trim() : '' },
      ipv6: { mode: f.v6, addresses: f.v6 === 'static' ? [f.v6addr.trim()] : [], gateway: f.v6 === 'static' ? f.v6gw.trim() : '' },
      dns: f.dns.split(/[\s,]+/).filter(Boolean),
      mtu: f.mtu ? Number(f.mtu) : 0,
    })
    emit('saved', res, f.v4 === 'static' ? f.v4addr.split('/')[0] : '')
    dialog.value?.close()
  } catch (e) {
    if (e instanceof Unauthorized) emit('unauthorized')
    else error.value = (e as Error).message
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <dialog ref="dialog" class="modal" :aria-labelledby="`net-${c.interface}`" @close="emit('close')">
    <header class="modal__head">
      <div>
        <h2 :id="`net-${c.interface}`" class="mono">{{ c.interface }}</h2>
        <p class="muted small">{{ setBy }}<template v-if="c.mac"> MAC address <span class="mono">{{ c.mac }}</span>.</template></p>
      </div>
      <button type="button" class="ghost compact" aria-label="Close" @click="dialog?.close()"><Icon name="cross" /></button>
    </header>

    <div v-if="!c.editable" class="modal__body">
      <p class="callout callout--warn">byonas leaves this port alone: {{ c.why }}.</p>
      <div class="form-row">
        <button type="button" @click="dialog?.close()">Close</button>
      </div>
    </div>

    <form v-else class="modal__body" @submit.prevent="save">
      <p v-if="via" class="callout callout--warn">
        You reach byonas through this port. If the change cuts the connection, nothing is lost: unless you keep it, the old settings come
        back by themselves after two minutes.
      </p>
      <HelpForm>
        <template #intro>
          <p v-if="writer === 'ifupdown'">
            byonas rewrites this port's stanzas in <span class="mono">{{ file }}</span>, the rest of the file stays as it is. Two seconds
            after you save, ifdown takes the port down by the old stanzas and ifup brings it up by the new ones.
          </p>
          <template v-else-if="writer === 'netplan'">
            <p>
              byonas changes this port's entry in <span class="mono">{{ file }}</span>: other entries, comments and their order stay, the
              indentation may change. netplan generate checks the result first; two seconds after you save networkd loads it.
            </p>
            <p v-if="file.includes('cloud-init')" class="muted">
              cloud-init wrote this file. It writes it again only on a new instance, but to be sure it never does, put
              <span class="mono">network: {config: disabled}</span> in /etc/cloud/cloud.cfg.d/99-disable-network-config.cfg.
            </p>
          </template>
          <p v-else>byonas writes the port's file of systemd-networkd, and has networkd load it two seconds after you save.</p>
          <p class="muted">For two minutes the change waits: keep it from this page, or from the new address. Otherwise the old settings come back.</p>
        </template>
        <ChoicePicker v-model="form.v4" :topic="NET_V4" label="IPv4" :name="`v4-${c.interface}`" />
        <HelpSection v-if="form.v4 === 'static'" title="IPv4 address">
          <div class="form-row">
            <label class="field">
              Address with prefix length
              <input v-model="form.v4addr" class="mono" required placeholder="192.168.1.10/24" spellcheck="false" />
            </label>
            <label class="field">
              Gateway <span class="muted">(router)</span>
              <input v-model="form.v4gw" class="mono" placeholder="192.168.1.1" spellcheck="false" />
            </label>
          </div>
          <template #help>
            <p>/24 is the usual home network: the first three numbers are the network, the last one the machine. Pick one outside the router's DHCP range.</p>
            <p class="muted">The gateway is the router, which leads to the internet. Without it the NAS only reaches its own network.</p>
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
          <div class="form-row">
            <label class="field">
              Address with prefix length
              <input v-model="form.v6addr" class="mono" required placeholder="2001:db8::10/64" spellcheck="false" />
            </label>
            <label class="field">
              Gateway
              <input v-model="form.v6gw" class="mono" placeholder="fe80::1" spellcheck="false" />
            </label>
          </div>
          <template #help>
            <p>Almost always /64. The gateway is often the router's link-local address, starting with fe80::.</p>
          </template>
        </HelpSection>
        <HelpSection title="DNS servers">
          <label class="field">
            DNS servers <span class="muted">(optional, separated by spaces)</span>
            <input v-model="form.dns" class="mono" placeholder="192.168.1.1 9.9.9.9" spellcheck="false" />
          </label>
          <template #help>
            <p>The servers that turn names into addresses. With DHCP the router's come too; these are added to them.</p>
            <p class="muted">With a fixed address and no DNS servers, the NAS cannot look up names: updates and app images then fail.</p>
            <p v-if="writer === 'ifupdown'" class="muted">ifupdown hands them on through resolvconf or systemd-resolved; without either, byonas refuses them.</p>
          </template>
        </HelpSection>
        <HelpSection title="MTU">
          <label class="field">
            MTU <span class="muted">(optional, bytes)</span>
            <input v-model="form.mtu" inputmode="numeric" pattern="[0-9]*" placeholder="1500" :disabled="mtuBlocked && !form.mtu" />
          </label>
          <p v-if="mtuBlocked" class="muted small">ifupdown sets an MTU only together with a fixed address; with DHCP the DHCP server can hand one out.</p>
          <template #help>
            <p>The largest packet on the wire. Empty keeps the default, 1500.</p>
            <p>9000 (jumbo frames) lowers the CPU load of large transfers a little, but only when every switch and machine on the path is set to it too; otherwise large transfers stall while small ones work.</p>
          </template>
        </HelpSection>
        <pre v-if="error" class="error console">{{ error }}</pre>
        <div class="form-row">
          <button type="submit" class="primary" :disabled="busy">{{ busy ? 'Saving…' : 'Save and try' }}</button>
          <button type="button" class="ghost" @click="dialog?.close()">Cancel</button>
        </div>
      </HelpForm>
    </form>
  </dialog>
</template>
