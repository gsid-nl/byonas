<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { importWireguard, setWireguard, Unauthorized, type WgTunnel } from './api'
import { WG_ROUTES } from './choices'
import ChoicePicker from './ChoicePicker.vue'
import HelpForm from './HelpForm.vue'
import HelpSection from './HelpSection.vue'
import Icon from './Icon.vue'

// A WireGuard tunnel in a dialog: a new one filled in, a wg-quick file
// imported, or one that exists changed. The private keys never come here:
// a new tunnel gets one made on the NAS.

const props = defineProps<{ tunnel: WgTunnel | null; mode: 'new' | 'import' | 'edit'; names: string[]; resolvconf: boolean }>()
const emit = defineEmits<{ close: []; saved: [name: string]; unauthorized: [] }>()

const dialog = ref<HTMLDialogElement | null>(null)
onMounted(() => dialog.value?.showModal())

const t = props.tunnel
const ALL = ['0.0.0.0/0', '::/0']
const split = (s: string) => s.split(/[\s,]+/).filter(Boolean)
const form = reactive({
  name: t?.name ?? nextName(),
  address: t?.address.join(' ') ?? '',
  dns: t?.dns.join(' ') ?? '',
  mtu: t?.mtu ? String(t.mtu) : '',
  privateKey: '',
  peerKey: t?.peer?.public_key ?? '',
  endpoint: t?.peer?.endpoint ?? '',
  routes: t?.peer?.full ? 'all' : 'some',
  networks: t?.peer && !t.peer.full ? t.peer.allowed_ips.join(' ') : '',
  keepalive: t?.peer ? String(t.peer.keepalive ?? '') : '25',
  psk: '',
  dropPsk: false,
  conf: '',
})
const error = ref('')
const busy = ref(false)
const copied = ref(false)

function nextName() {
  for (let i = 0; ; i++) if (!props.names.includes(`wg${i}`)) return `wg${i}`
}

const title = computed(() => (props.mode === 'edit' ? t!.name : props.mode === 'import' ? 'Import a WireGuard file' : 'New WireGuard tunnel'))

// A file chosen: its text, and its name as the tunnel's.
async function pick(e: Event) {
  const f = (e.target as HTMLInputElement).files?.[0]
  if (!f) return
  form.conf = await f.text()
  const n = f.name.replace(/\.conf$/i, '').replace(/[^A-Za-z0-9_.-]/g, '-').slice(0, 15)
  if (n && !props.names.includes(n)) form.name = n
}

async function copyKey() {
  await navigator.clipboard.writeText(t?.public_key ?? '')
  copied.value = true
}

async function save() {
  busy.value = true
  error.value = ''
  try {
    if (props.mode === 'import') {
      await importWireguard(form.name, form.conf)
    } else {
      const keep = t?.peer?.preshared && !form.psk && !form.dropPsk
      await setWireguard(form.name, {
        address: split(form.address),
        dns: split(form.dns),
        mtu: Number(form.mtu) || 0,
        private_key: form.privateKey.trim() || undefined,
        peer: {
          public_key: form.peerKey.trim(),
          endpoint: form.endpoint.trim(),
          allowed_ips: form.routes === 'all' ? ALL : split(form.networks),
          keepalive: Number(form.keepalive) || 0,
          preshared_key: keep ? undefined : form.psk.trim(),
        },
      })
    }
    emit('saved', form.name)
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
  <dialog ref="dialog" class="modal" aria-labelledby="wg-title" @close="emit('close')">
    <header class="modal__head">
      <div>
        <h2 id="wg-title" :class="{ mono: mode === 'edit' }">{{ title }}</h2>
        <p v-if="t?.file" class="muted small">In <span class="mono">{{ t.file }}</span>, brought up by wg-quick@{{ t.name }}.</p>
      </div>
      <button type="button" class="ghost compact" aria-label="Close" @click="dialog?.close()"><Icon name="cross" /></button>
    </header>

    <div v-if="t?.public_key" class="modal__body wg-key">
      <p class="small">
        Public key of this NAS, for the other end:
        <span class="mono">{{ t.public_key }}</span>
        <button type="button" class="ghost compact" @click="copyKey">{{ copied ? 'Copied' : 'Copy' }}</button>
      </p>
    </div>

    <div v-if="mode === 'edit' && !t?.editable" class="modal__body">
      <p class="callout callout--warn">byonas leaves this tunnel alone: {{ t?.why }}.</p>
      <div class="form-row">
        <button type="button" @click="dialog?.close()">Close</button>
      </div>
    </div>

    <form v-else class="modal__body" @submit.prevent="save">
      <HelpForm>
        <template #intro>
          <p v-if="mode === 'import'">
            A file from a VPN provider or the other end, as wg-quick reads it. byonas puts it in /etc/wireguard as it is, readable by root only.
            It takes files with one peer and without PreUp, PostUp and the like: those are commands that would run as root.
          </p>
          <p v-else-if="mode === 'new'">
            byonas makes a key pair for the tunnel; after saving, give the other end the public key, then turn the tunnel on.
          </p>
          <p v-else>Changing a tunnel that is on restarts it. Unless this page still gets an answer afterwards, the old settings come back by themselves.</p>
        </template>
        <HelpSection title="Name">
          <label class="field">
            Name
            <input v-model="form.name" class="mono" required pattern="[A-Za-z0-9_.\-]{1,15}" spellcheck="false" :disabled="mode === 'edit'" />
          </label>
          <template #help>
            <p>The name of the tunnel's interface and of its file, such as wg0. At most 15 letters, digits, _ . or -.</p>
          </template>
        </HelpSection>

        <template v-if="mode === 'import'">
          <HelpSection title="File">
            <label class="field">
              WireGuard file <span class="muted">(.conf)</span>
              <input type="file" accept=".conf,text/plain" @change="pick" />
            </label>
            <label class="field">
              Or paste it
              <textarea v-model="form.conf" class="mono" rows="10" required spellcheck="false" placeholder="[Interface]&#10;PrivateKey = …&#10;Address = 10.8.0.2/32&#10;&#10;[Peer]&#10;…" />
            </label>
            <template #help>
              <p>VPN providers offer such a file for a device, often as a download per server. It holds a private key: keep it to yourself.</p>
            </template>
          </HelpSection>
        </template>

        <template v-else>
          <HelpSection title="This NAS in the tunnel">
            <div class="form-row">
              <label class="field">
                Addresses
                <input v-model="form.address" class="mono" required placeholder="10.8.0.2/32" spellcheck="false" />
              </label>
              <label class="field">
                DNS servers <span class="muted">(optional)</span>
                <input v-model="form.dns" class="mono" placeholder="10.8.0.1" spellcheck="false" :disabled="!resolvconf && !form.dns" />
              </label>
            </div>
            <p v-if="!resolvconf" class="muted small">DNS servers for the tunnel need resolvconf, which wg-quick uses: install systemd-resolved or openresolv.</p>
            <div class="form-row">
              <label class="field">
                Private key <span class="muted">(optional)</span>
                <input v-model="form.privateKey" class="mono" type="password" autocomplete="off" :placeholder="mode === 'new' ? 'byonas makes one' : 'kept'" />
              </label>
              <label class="field">
                MTU <span class="muted">(optional)</span>
                <input v-model="form.mtu" inputmode="numeric" pattern="[0-9]*" placeholder="1420" />
              </label>
            </div>
            <template #help>
              <p>The addresses the other end gave this NAS inside the tunnel, separated by spaces; often one /32.</p>
              <p>DNS servers: those of the other end, when names should be looked up there too, as with a VPN provider.</p>
              <p class="muted">Leave the private key empty: a new tunnel gets one made on the NAS, a tunnel that exists keeps its own. Paste one only to move a tunnel from another machine.</p>
            </template>
          </HelpSection>

          <HelpSection title="The other end">
            <div class="form-row">
              <label class="field">
                Public key
                <input v-model="form.peerKey" class="mono" required spellcheck="false" placeholder="44 characters, ending in =" />
              </label>
              <label class="field">
                Endpoint
                <input v-model="form.endpoint" class="mono" required spellcheck="false" placeholder="vpn.example.com:51820" />
              </label>
            </div>
            <div class="form-row">
              <label class="field">
                Keepalive <span class="muted">(seconds, optional)</span>
                <input v-model="form.keepalive" inputmode="numeric" pattern="[0-9]*" placeholder="25" />
              </label>
              <label class="field">
                Preshared key <span class="muted">(optional)</span>
                <input v-model="form.psk" class="mono" type="password" autocomplete="off" :placeholder="t?.peer?.preshared ? 'kept' : ''" :disabled="form.dropPsk" />
              </label>
            </div>
            <label v-if="t?.peer?.preshared" class="check small"><input v-model="form.dropPsk" type="checkbox" /> Remove the preshared key</label>
            <template #help>
              <p>The public key and endpoint (host or address with its port) of the server or machine this NAS connects to.</p>
              <p>Keepalive sends a small packet every so many seconds, so a router on the way keeps the tunnel open. 25 is the usual value.</p>
              <p class="muted">A preshared key is an extra secret some setups add; leave it empty if the other end gave none.</p>
            </template>
          </HelpSection>

          <ChoicePicker v-model="form.routes" :topic="WG_ROUTES" label="Through the tunnel" name="wg-routes" />
          <HelpSection v-if="form.routes === 'some'" title="Networks">
            <label class="field">
              Networks <span class="muted">(separated by spaces)</span>
              <input v-model="form.networks" class="mono" required placeholder="10.8.0.0/24 192.168.20.0/24" spellcheck="false" />
            </label>
            <template #help>
              <p>The networks at the other end, such as its home network. Not your own network here: that would cut the NAS off from it.</p>
            </template>
          </HelpSection>
        </template>

        <pre v-if="error" class="error console">{{ error }}</pre>
        <div class="form-row">
          <button type="submit" class="primary" :disabled="busy">{{ busy ? 'Saving…' : mode === 'import' ? 'Import' : 'Save' }}</button>
          <button type="button" class="ghost" @click="dialog?.close()">Cancel</button>
        </div>
      </HelpForm>
    </form>
  </dialog>
</template>
