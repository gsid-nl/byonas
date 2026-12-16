<script setup lang="ts">
import { computed, reactive, ref } from 'vue'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import FormField from './components/FormField.vue'
import Notice from './components/Notice.vue'
import { setVpnServer, Unauthorized, type VpnServer } from './api'
import ChoicePicker from './ChoicePicker.vue'
import { VPN_REACH } from './choices'
import EditDialog from './EditDialog.vue'
import HelpForm from './HelpForm.vue'
import HelpSection from './HelpSection.vue'

// How the NAS is reached from outside, and what devices may reach.

const props = defineProps<{ server: VpnServer }>()
const emit = defineEmits<{ close: []; saved: []; unauthorized: [] }>()

const s = props.server
const form = reactive({ endpoint: s.endpoint, port: String(s.port), reach: s.reach as string, lan: s.lan.join(' '), dns: s.dns.join(' ') })
const error = ref('')
const busy = ref(false)
const split = (v: string) => v.split(/[\s,]+/).filter(Boolean)

// An address of a home network: from outside nobody gets there.
const atHome = computed(() => /^(10\.|192\.168\.|172\.(1[6-9]|2\d|3[01])\.|127\.|f[cd][0-9a-f]{2}:|fe80:)|\.(local|lan|home|internal)$/i.test(form.endpoint.trim()))
// What is in the codes that devices have, so a change asks for new ones.
const stale = computed(
  () =>
    s.devices.some((d) => !d.agent) &&
    (form.endpoint.trim() !== s.endpoint || Number(form.port) !== s.port || form.reach !== s.reach || (form.reach === 'lan' && split(form.lan).join() !== s.lan.join()) || split(form.dns).join() !== s.dns.join()),
)

async function save() {
  busy.value = true
  error.value = ''
  try {
    await setVpnServer({ endpoint: form.endpoint.trim(), port: Number(form.port), reach: form.reach as VpnServer['reach'], lan: form.reach === 'lan' ? split(form.lan) : [], dns: split(form.dns) })
    emit('saved')
    emit('close')
  } catch (e) {
    if (e instanceof Unauthorized) emit('unauthorized')
    else error.value = (e as Error).message
    emit('saved')
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <EditDialog :title="s.set_up ? 'VPN settings' : 'Reach this NAS from outside'" @close="emit('close')">
    <form class="p-5" @submit.prevent="save">
      <HelpForm>
        <template #intro>
          <p>WireGuard is a VPN: an encrypted tunnel between a device outside and the NAS. Without a key the NAS does not even answer, so the open port tells a stranger nothing.</p>
          <p class="text-muted-foreground">byonas writes it to /etc/wireguard/byonas-vpn.conf, and it starts with the NAS.</p>
        </template>
        <HelpSection title="Your address on the internet">
          <div class="flex flex-wrap items-end gap-3">
            <FormField label="Name or address">
              <Input v-model="form.endpoint" class="font-mono" required maxlength="253" placeholder="home.example.com" spellcheck="false" autocapitalize="off" />
            </FormField>
            <FormField label="UDP port">
              <Input v-model="form.port" required inputmode="numeric" pattern="[0-9]{1,5}" />
            </FormField>
          </div>
          <Notice v-if="atHome" kind="warn">This is an address inside a home network: devices outside cannot find it.</Notice>
          <template #help>
            <p>Where devices find your house: a name that points to your address on the internet, or that address itself. Your router shows it, as its WAN or internet address.</p>
            <p>Does your provider change the address now and then, use a name that follows it (dynamic DNS, which many routers can keep up to date).</p>
            <p>
              The port has to come through your router: forward UDP {{ form.port || s.port }} to this NAS<template v-if="s.local">, <span class="font-mono">{{ s.local }}</span></template
              >. 51820 is the usual one.
            </p>
          </template>
        </HelpSection>

        <ChoicePicker v-model="form.reach" :topic="VPN_REACH" label="What devices reach" name="vpn-reach" />
        <HelpSection v-if="form.reach === 'lan'" title="Networks at home">
          <FormField label="Networks (separated by spaces)">
            <Input v-model="form.lan" class="font-mono" required placeholder="192.168.1.0/24" spellcheck="false" />
          </FormField>
          <template #help>
            <p>The networks devices reach through the NAS. Filled in is the one the NAS is in; add others your router connects, such as one for cameras.</p>
            <p class="text-muted-foreground">The NAS passes the traffic on (IP forwarding) and the machines at home see it come from the NAS.</p>
          </template>
        </HelpSection>

        <HelpSection title="DNS server">
          <FormField label="DNS server (optional)">
            <Input v-model="form.dns" class="font-mono" placeholder="none: devices keep their own" spellcheck="false" />
          </FormField>
          <template #help>
            <p>Only when you have names that work at home alone, such as nas.home: fill in the DNS server at home that knows them, often the router.</p>
            <p class="text-muted-foreground">A connected device then asks it for every name, also those on the internet. Empty is fine for most.</p>
          </template>
        </HelpSection>

        <Notice v-if="stale" kind="warn" title="Devices need a new code">
          <p>
            What you change here is in the code a device scanned. After saving, use New code for each device, or it keeps trying the old way. Machines with the
            byonas agent get it by themselves, as soon as they are home.
          </p>
        </Notice>
        <p v-if="s.active" class="text-sm text-muted-foreground">Saving restarts the VPN: connected devices are back by themselves within half a minute.</p>
        <Notice v-if="error" kind="bad"><pre class="font-mono text-xs whitespace-pre-wrap">{{ error }}</pre></Notice>
        <div class="flex flex-wrap items-end gap-3">
          <Button type="submit" :disabled="busy">{{ busy ? 'Saving…' : s.set_up ? 'Save' : 'Turn on' }}</Button>
          <Button variant="ghost" type="button" @click="emit('close')">Cancel</Button>
        </div>
      </HelpForm>
    </form>
  </EditDialog>
</template>
