<script setup lang="ts">
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { NativeSelect } from '@/components/ui/native-select'
import { Checkbox } from '@/components/ui/checkbox'
import FormField from './components/FormField.vue'
import LogView from './components/LogView.vue'
import { Card, CardAction, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import Notice from './components/Notice.vue'
import StateBadge from './components/StateBadge.vue'
import { computed, reactive, ref } from 'vue'
import { getCerts, renewCert, setCerts, Unauthorized, type CertStatus } from './api'
import { ago } from './format'
import HelpForm from './HelpForm.vue'
import HelpSection from './HelpSection.vue'
import { useLive } from './live'

// The HTTPS tab: a certificate from Let's Encrypt for a name of the NAS,
// proven with a TXT record at the DNS provider, so browsers trust the page
// and passkeys work. byonasd renews it by itself.

const emit = defineEmits<{ unauthorized: [] }>()

const status = ref<CertStatus | null>(null)
const error = ref('')
const busy = ref('')
const saved = ref(false)
const showLog = ref(false)
const form = reactive({ host: '', email: '', kind: 'sub', id: '', password: '', staging: false })
let filled = false

function fail(e: unknown) {
  if (e instanceof Unauthorized) emit('unauthorized')
  else error.value = (e as Error).message
}

async function load() {
  try {
    status.value = await getCerts()
    if (!filled) {
      const s = status.value
      Object.assign(form, { host: s.host, email: s.email ?? '', kind: s.auth_id ? 'main' : 'sub', id: s.auth_id || s.sub_auth_id || '', staging: s.staging })
      filled = true
    }
  } catch (e) {
    fail(e)
  }
}
const live = useLive(load, () => (status.value?.running ? 2_000 : 30_000))

const days = computed(() => (status.value?.cert ? Math.floor((status.value.cert.not_after - Date.now() / 1000) / 86400) : 0))
const date = (unix: number) => new Date(unix * 1000).toLocaleDateString([], { day: 'numeric', month: 'long', year: 'numeric' })
const served = computed(() => !!status.value?.cert && status.value.cert.names.includes(status.value.host))

async function save() {
  busy.value = 'save'
  error.value = ''
  saved.value = false
  try {
    await setCerts({
      host: form.host.trim(),
      email: form.email.trim(),
      provider: 'cloudns',
      staging: form.staging,
      cloudns: { [form.kind === 'main' ? 'auth_id' : 'sub_auth_id']: form.id.trim(), password: form.password || undefined },
    })
    form.password = ''
    saved.value = true
    await live.now()
  } catch (e) {
    fail(e)
  } finally {
    busy.value = ''
  }
}

async function renew() {
  busy.value = 'renew'
  error.value = ''
  try {
    await renewCert()
    showLog.value = true
    await live.now()
  } catch (e) {
    fail(e)
  } finally {
    busy.value = ''
  }
}
</script>

<template>
  <Card class="gap-0 pb-0">
    <CardHeader class="border-b">
      <CardTitle class="font-semibold">HTTPS certificate</CardTitle>
      <CardAction v-if="status?.host">
        <Button variant="outline" size="sm" type="button" :disabled="!!busy || status.running || !status.has_password" @click="renew">
          {{ status.running ? 'Requesting…' : 'Request now' }}
        </Button>
      </CardAction>
    </CardHeader>

    <CardContent v-if="status" class="grid gap-3 border-b py-5">
      <Notice v-if="error" kind="bad">{{ error }}</Notice>
      <p v-if="served && status.cert">
        <StateBadge :kind="days < 7 ? 'bad' : days < 30 ? 'warn' : 'ok'" class="mr-1.5">{{ days < 0 ? 'Expired' : 'Valid' }}</StateBadge>
        <span class="font-mono break-all">{{ status.cert.names.join(', ') }}</span> from {{ status.cert.issuer }}, until {{ date(status.cert.not_after) }}
        <span class="text-muted-foreground">({{ days }} days)</span>.
        <template v-if="status.next"> byonasd renews it from {{ date(status.next) }}.</template>
      </p>
      <p v-else class="text-muted-foreground">
        byonas uses a self-signed certificate now: browsers warn about it, and passkeys do not work.
        <template v-if="status.host">Request one below.</template>
        If the browser refuses the page by name without a way to continue, the domain above it sends HSTS: open the NAS by its IP address until the certificate is in place.
      </p>
      <Notice v-if="status.host && status.resolves.length && !status.here" kind="warn">
        <span class="font-mono">{{ status.host }}</span> leads to {{ status.resolves.join(', ') }}, not to this NAS.
        Let your local DNS (router, Pi-hole, Technitium) answer it with the NAS's address; the certificate works without, but the browser cannot find the NAS by that name.
      </Notice>
      <p v-else-if="status.host && !status.here" class="text-sm text-muted-foreground">
        The NAS itself cannot look up <span class="font-mono">{{ status.host }}</span>: it asks its own DNS servers, which may not be your local DNS.
        That is fine as long as your devices find the NAS by that name; if they do not, let your local DNS (router, Pi-hole, Technitium) answer it with the NAS's address.
      </p>
      <p v-else-if="status.host" class="text-sm text-muted-foreground"><span class="font-mono">{{ status.host }}</span> leads to this NAS on this network.</p>
      <Notice v-if="status.last" :kind="status.running ? 'info' : status.last.ok ? 'ok' : 'warn'" role="status">
        <p>
          <template v-if="status.running">Requesting a certificate…</template>
          <template v-else>{{ status.last.ok ? 'Last request worked' : 'Last request failed' }} ({{ ago(status.last.at) }}): {{ status.last.message }}</template>
          <template v-if="!status.running && !status.last.ok && /authentication/i.test(status.last.message)">
            {{ ' ' }}ClouDNS refused the login itself: check the sub-user's password, that it is active, and its allowed IP addresses (API &amp; Resellers in ClouDNS).
          </template>
          {{ ' ' }}<Button v-if="status.last.log?.length" variant="link" class="h-auto p-0 text-sm" type="button" @click="showLog = !showLog">{{ showLog ? 'Hide' : 'Show' }} the steps</Button>
        </p>
        <LogView v-if="showLog && status.last.log?.length" class="mt-2">{{ status.last.log.join('\n') }}</LogView>
      </Notice>
    </CardContent>

    <form v-if="status" class="p-4" @submit.prevent="save">
      <HelpForm>
        <template #intro>
          <p>
            Let's Encrypt gives a certificate for a name in a domain you own, such as nas.home.example.com. byonasd proves the name with a
            TXT record it sets through your DNS provider's API, so the NAS need not be reachable from the internet.
          </p>
          <p class="text-muted-foreground">After that, open byonas by that name. Without internet the certificate keeps working; only renewing needs it, from 30 days before the end.</p>
        </template>
        <HelpSection title="Name">
          <div class="flex flex-wrap items-end gap-3">
            <FormField label="Name of the NAS">
              <Input v-model="form.host" class="font-mono" required placeholder="nas.home.example.com" spellcheck="false" />
            </FormField>
            <FormField label="Mail address (optional)">
              <Input v-model="form.email" type="email" placeholder="you@example.com" />
            </FormField>
          </div>
          <template #help>
            <p>A name under a domain you own. Not .local: Let's Encrypt only certifies public names. The name need not be in public DNS, only the TXT record is.</p>
            <p class="text-muted-foreground">Let's Encrypt mails this address only about your account.</p>
          </template>
        </HelpSection>
        <HelpSection title="ClouDNS">
          <div class="flex flex-wrap items-end gap-3">
            <FormField label="API user">
              <NativeSelect v-model="form.kind">
                <option value="sub">Sub-user (sub-auth-id)</option>
                <option value="main">Main account (auth-id)</option>
              </NativeSelect>
            </FormField>
            <FormField label="ID">
              <Input v-model="form.id" inputmode="numeric" pattern="[0-9]*" required />
            </FormField>
            <FormField label="Password">
              <Input v-model="form.password" type="password" autocomplete="off" :placeholder="status.has_password ? 'kept' : ''" :required="!status.has_password" />
            </FormField>
          </div>
          <template #help>
            <p>The API credentials of ClouDNS, under API &amp; Resellers. A sub-user limited to the domain's zone is the safer choice: byonas adds and removes a TXT record, and changes the address of one name when you ask for that under VPN.</p>
            <p class="text-muted-foreground">The password stays on the NAS, in a file only root reads; this page never gets it back.</p>
          </template>
        </HelpSection>
        <HelpSection title="Test first">
          <label class="flex items-center gap-2 text-sm"><Checkbox v-model="form.staging" /> Use Let's Encrypt's staging server</label>
          <template #help>
            <p>For trying the setup: staging has no rate limits, but browsers do not trust its certificates. Turn it off for the real one.</p>
          </template>
        </HelpSection>
        <div class="flex flex-wrap items-end gap-3">
          <Button type="submit" :disabled="!!busy || status.running">{{ busy === 'save' ? 'Saving…' : 'Save' }}</Button>
          <span v-if="saved" class="text-sm text-muted-foreground">Saved. byonasd requests a certificate within the hour, or now with Request now.</span>
        </div>
      </HelpForm>
    </form>
  </Card>
</template>
