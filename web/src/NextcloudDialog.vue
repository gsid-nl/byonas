<script setup lang="ts">
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { NativeSelect } from '@/components/ui/native-select'
import FormField from './components/FormField.vue'
import LogView from './components/LogView.vue'
import Notice from './components/Notice.vue'
import { computed, onMounted, ref } from 'vue'
import { getCerts, getDatasets, getNextcloud, installNextcloud, Unauthorized, type CertStatus, type Dataset } from './api'
import EditDialog from './EditDialog.vue'
import HelpForm from './HelpForm.vue'
import HelpSection from './HelpSection.vue'
import { bytes } from './format'

// Nextcloud in a few questions: where its files go, its address, and its
// first admin. byonasd writes a plain compose stack and starts it.

const props = defineProps<{ usedPorts: Record<string, string> }>()
const emit = defineEmits<{ close: []; installed: []; unauthorized: [] }>()

const datasets = ref<Dataset[] | null>(null)
const cert = ref<CertStatus | null>(null)
const form = ref({ parent: '', host: '', port: 8443, user: '', password: '', again: '' })
const error = ref('')
const busy = ref(false)

const filesystems = computed(() => (datasets.value ?? []).filter((d) => d.type === 'filesystem' && d.mounted && d.mountpoint))
const parent = computed(() => filesystems.value.find((d) => d.name === form.value.parent))
// Let's Encrypt is set up for the NAS itself: the same account gets
// Nextcloud's name a certificate.
const letsEncrypt = computed(() => !!cert.value?.has_password && !!cert.value.host)
const lanName = computed(() => /\.(local|lan|home\.arpa|internal|localdomain)$/.test(form.value.host))
// The app that publishes port p already: the keys are [address:]port.
const publisher = (p: number) => Object.entries(props.usedPorts).find(([k]) => k === String(p) || k.endsWith(`:${p}`))?.[1]
const portTaken = computed(() => publisher(form.value.port))
const url = computed(() => `https://${form.value.host || 'cloud.example.com'}:${form.value.port}`)

onMounted(async () => {
  try {
    const [ds, c, nc] = await Promise.all([getDatasets(), getCerts().catch(() => null), getNextcloud()])
    datasets.value = ds
    cert.value = c
    // An apps dataset if there is one, else the first pool.
    const fs = filesystems.value
    form.value.parent = (fs.find((d) => /(^|\/)apps$/.test(d.name)) ?? fs.find((d) => !d.name.includes('/')) ?? fs[0])?.name ?? ''
    // nas.home.example.com: cloud.home.example.com.
    if (c?.host && c.host.split('.').length > 2) form.value.host = 'cloud.' + c.host.split('.').slice(1).join('.')
    // byonasd knows what listens; a stopped app's port it cannot see.
    form.value.port = [nc.free_port ?? 8443, 9443, 10443, 11443].find((p) => !publisher(p)) ?? 8443
  } catch (e) {
    if (e instanceof Unauthorized) emit('unauthorized')
    else error.value = (e as Error).message
  }
})

async function install() {
  error.value = ''
  if (form.value.password !== form.value.again) {
    error.value = 'The two passwords differ.'
    return
  }
  busy.value = true
  try {
    await installNextcloud({
      parent: form.value.parent,
      host: form.value.host,
      port: form.value.port,
      admin_user: form.value.user,
      admin_password: form.value.password,
    })
    emit('installed')
  } catch (e) {
    if (e instanceof Unauthorized) emit('unauthorized')
    else error.value = (e as Error).message
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <EditDialog title="Add Nextcloud" subtitle="Your own cloud for files, calendars and contacts, on the NAS" @close="emit('close')">
    <form class="p-5" @submit.prevent="install">
      <p v-if="!datasets && !error" class="text-muted-foreground">Reading the datasets…</p>
      <HelpForm v-else-if="datasets">
        <HelpSection title="Where">
          <FormField label="Dataset">
            <NativeSelect v-model="form.parent" required>
              <option v-for="d in filesystems" :key="d.name" :value="d.name">{{ d.name }} ({{ bytes(d.available) }} free)</option>
            </NativeSelect>
          </FormField>
          <p v-if="parent" class="font-mono text-sm text-muted-foreground">{{ form.parent }}/nextcloud: html, data, db</p>
          <template #help>
            <p>
              byonas makes a dataset <span class="font-mono">nextcloud</span> in the one you choose, with one inside it for Nextcloud's program files, one for
              everyone's files and one for its database (with a record size that suits a database).
            </p>
            <p>
              Snapshots come with it: the schedule of the dataset you choose, or, when it has none, every hour for a day, every day for two weeks, every
              week for two months and every month for half a year.
            </p>
          </template>
        </HelpSection>

        <HelpSection title="Address">
          <div class="flex flex-wrap items-end gap-3">
            <FormField class="min-w-48 flex-1" label="Name">
              <Input v-model.trim="form.host" class="font-mono" required placeholder="cloud.home.example.com" spellcheck="false" autocapitalize="off" />
            </FormField>
            <FormField label="Port">
              <Input v-model.number="form.port" type="number" min="1024" max="65535" required />
            </FormField>
          </div>
          <p class="font-mono text-sm text-muted-foreground">{{ url }}</p>
          <Notice v-if="portTaken" kind="warn">Port {{ form.port }} is published by {{ portTaken }} already.</Notice>
          <template #help>
            <p>
              Nextcloud gets a name and a port of its own: port 443 is byonas's. The name must lead to the NAS on your network: add it to your local DNS (or
              the router's), pointing at the NAS's address.
            </p>
            <p v-if="letsEncrypt && !lanName">
              byonas asks Let's Encrypt for a certificate for this name, the same way as for {{ cert!.host }}, and renews it. Until it comes, Nextcloud has
              a self-signed one.
            </p>
            <p v-else-if="lanName">A name like this cannot get a certificate from Let's Encrypt: browsers and the Nextcloud apps warn about the self-signed one.</p>
            <p v-else>
              Without Let's Encrypt (System, certificate) Nextcloud gets a self-signed certificate: browsers and the Nextcloud apps warn about it. Set up
              Let's Encrypt first to avoid that; byonas then certifies this name too.
            </p>
            <p>
              From outside the house, use a VPN, or forward port 443 on the router to port {{ form.port }} on the NAS: that opens Nextcloud only, never
              this panel.
            </p>
          </template>
        </HelpSection>

        <HelpSection title="Admin">
          <FormField label="User name">
            <Input v-model.trim="form.user" class="font-mono" required pattern="[A-Za-z0-9][A-Za-z0-9_.@\-]*" maxlength="64" autocomplete="off" spellcheck="false" />
          </FormField>
          <div class="flex flex-wrap items-end gap-3">
            <FormField class="min-w-48 flex-1" label="Password">
              <Input v-model="form.password" type="password" required minlength="10" autocomplete="new-password" />
            </FormField>
            <FormField class="min-w-48 flex-1" label="Again">
              <Input v-model="form.again" type="password" required minlength="10" autocomplete="new-password" />
            </FormField>
          </div>
          <template #help>
            <p>
              Nextcloud's first account, apart from the logins of the NAS: with it you add the people in the house in Nextcloud. At least 10 characters.
            </p>
            <p>byonas hands the password to Nextcloud once, and empties the file it was in as soon as Nextcloud has installed itself.</p>
          </template>
        </HelpSection>

        <HelpSection title="What happens">
          <p class="text-sm text-muted-foreground">Nextcloud, MariaDB, Redis and Caddy, as the app <span class="font-mono">nextcloud</span>.</p>
          <template #help>
            <p>
              byonas writes a plain compose stack to <span class="font-mono">/opt/stacks/nextcloud</span> and starts it: Nextcloud, MariaDB for its database,
              Redis as its cache, a container for its background jobs and Caddy for HTTPS. Downloading the images takes a while; then Nextcloud installs
              itself, a few minutes more. The Nextcloud tab shows how it goes.
            </p>
            <p>After that it is an app like any other: its compose file is yours to read and change, and it runs without byonas too.</p>
          </template>
        </HelpSection>

        <LogView v-if="error" class="text-bad">{{ error }}</LogView>
        <div class="flex flex-wrap items-end gap-3">
          <Button type="submit" :disabled="busy || !filesystems.length">{{ busy ? 'Setting up…' : 'Add Nextcloud' }}</Button>
          <Button variant="ghost" type="button" @click="emit('close')">Cancel</Button>
        </div>
      </HelpForm>
      <LogView v-else class="text-bad">{{ error }}</LogView>
    </form>
  </EditDialog>
</template>
