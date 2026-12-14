<script setup lang="ts">
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Textarea } from '@/components/ui/textarea'
import FormField from './components/FormField.vue'
import Notice from './components/Notice.vue'
import EditDialog from './EditDialog.vue'
import { computed, reactive, ref } from 'vue'
import { importOpenvpn, loginOpenvpn, Unauthorized, type OvpnClient } from './api'
import HelpForm from './HelpForm.vue'
import HelpSection from './HelpSection.vue'

// An OpenVPN connection in a dialog: the provider's file imported, with
// the login it asks for, or the login of one that exists changed. The
// password goes to the NAS and never comes back.

const props = defineProps<{ client: OvpnClient | null; names: string[] }>()
const emit = defineEmits<{ close: []; saved: [name: string]; unauthorized: [] }>()


const c = props.client
const form = reactive({ name: nextName(), conf: '', user: c?.user ?? '', password: '' })
const error = ref('')
const busy = ref(false)

function nextName() {
  for (let i = 0; ; i++) if (!props.names.includes(i ? `vpn${i}` : 'vpn')) return i ? `vpn${i}` : 'vpn'
}

// The file asks for a login: auth-user-pass in it.
const asksLogin = computed(() => (c ? c.auth : /^[ \t]*-{0,2}auth-user-pass\b/m.test(form.conf)))

async function pick(e: Event) {
  const f = (e.target as HTMLInputElement).files?.[0]
  if (!f) return
  form.conf = await f.text()
  const n = f.name.replace(/\.(ovpn|conf)$/i, '').replace(/[^A-Za-z0-9_.-]/g, '-').replace(/^[^A-Za-z0-9]+/, '').slice(0, 32)
  if (n && !props.names.includes(n)) form.name = n
}

async function save() {
  busy.value = true
  error.value = ''
  try {
    if (c) await loginOpenvpn(c.name, form.user.trim(), form.password)
    else await importOpenvpn(form.name, form.conf, asksLogin.value ? form.user.trim() : '', asksLogin.value ? form.password : '')
    emit('saved', c?.name ?? form.name)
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
  <EditDialog :title="c ? c.name : 'Import an OpenVPN file'" :mono="!!c" @close="emit('close')">
    <template v-if="c" #subtitle>In <span class="font-mono">{{ c.file }}</span>, started by openvpn-client@{{ c.name }}.</template>

    <form class="grid gap-4 p-5" @submit.prevent="save">
      <HelpForm>
        <template #intro>
          <p v-if="!c">
            The file a VPN provider or your office gives you (.ovpn), with the certificates in it. byonas puts it in /etc/openvpn/client, readable by root only.
            It refuses options that run programs or write files on the NAS (up, down, plugin, log and the like), apart from Debian's script for DNS.
          </p>
          <p v-else>The username and password this connection logs in with. A connection that is on starts again with them.</p>
        </template>
        <template v-if="!c">
          <HelpSection title="Name">
            <FormField label="Name">
              <Input v-model="form.name" class="font-mono" required pattern="[A-Za-z0-9][A-Za-z0-9_.\-]{0,31}" spellcheck="false" />
            </FormField>
            <p v-if="names.includes(form.name)" class="text-sm text-bad">There is a connection {{ form.name }} already.</p>
            <template #help>
              <p>For you and for the unit that starts it: openvpn-client@name. Letters, digits and _ . -.</p>
            </template>
          </HelpSection>
          <HelpSection title="File">
            <FormField label="OpenVPN file (.ovpn)">
              <Input type="file" accept=".ovpn,.conf,text/plain" @change="pick" />
            </FormField>
            <FormField label="Or paste it">
              <Textarea v-model="form.conf" class="font-mono" rows="10" required spellcheck="false" placeholder="client&#10;dev tun&#10;remote vpn.example.net 1194&#10;<ca>&#10;…&#10;</ca>" />
            </FormField>
            <template #help>
              <p>VPN providers offer such a file per server or per country. When it holds a key, keep it to yourself.</p>
            </template>
          </HelpSection>
        </template>
        <HelpSection v-if="asksLogin" title="Login">
          <FormField label="Username">
            <Input v-model="form.user" autocomplete="off" required spellcheck="false" />
          </FormField>
          <FormField label="Password">
            <Input v-model="form.password" type="password" autocomplete="new-password" :required="!c" :placeholder="c ? 'unchanged' : undefined" />
          </FormField>
          <template #help>
            <p>The file asks for a login (auth-user-pass). byonas keeps it next to the file, readable by root only; the page never gets the password back.</p>
            <p class="text-muted-foreground">Many providers have a separate username and password for OpenVPN, not the ones of your account on their site.</p>
          </template>
        </HelpSection>
      </HelpForm>
      <Notice v-if="error" kind="bad">{{ error }}</Notice>
      <div class="flex flex-wrap items-end gap-3">
        <Button type="submit" :disabled="busy || (!c && names.includes(form.name))">{{ busy ? 'Saving…' : c ? 'Save' : 'Import' }}</Button>
        <Button variant="outline" type="button" @click="emit('close')">Cancel</Button>
      </div>
    </form>
  </EditDialog>
</template>
