<script setup lang="ts">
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
  <section class="card">
    <header class="card__head">
      <h2>HTTPS certificate</h2>
      <div v-if="status?.host" class="actions">
        <button type="button" class="compact" :disabled="!!busy || status.running || !status.has_password" @click="renew">
          {{ status.running ? 'Requesting…' : 'Request now' }}
        </button>
      </div>
    </header>

    <div v-if="status" class="card__body cert">
      <p v-if="error" class="error" role="alert">{{ error }}</p>
      <p v-if="served && status.cert">
        <span :class="['badge', days < 7 ? 'bad' : days < 30 ? 'warn' : 'ok']">{{ days < 0 ? 'Expired' : 'Valid' }}</span>
        <span class="mono">{{ status.cert.names.join(', ') }}</span> from {{ status.cert.issuer }}, until {{ date(status.cert.not_after) }}
        <span class="muted">({{ days }} days)</span>.
        <template v-if="status.next"> byonasd renews it from {{ date(status.next) }}.</template>
      </p>
      <p v-else class="muted">
        byonas uses a self-signed certificate now: browsers warn about it, and passkeys do not work.
        <template v-if="status.host">Request one below.</template>
        If the browser refuses the page by name without a way to continue, the domain above it sends HSTS: open the NAS by its IP address until the certificate is in place.
      </p>
      <p v-if="status.host && status.resolves.length && !status.here" class="callout callout--warn">
        <span class="mono">{{ status.host }}</span> leads to {{ status.resolves.join(', ') }}, not to this NAS.
        Let your local DNS (router, Pi-hole, Technitium) answer it with the NAS's address; the certificate works without, but the browser cannot find the NAS by that name.
      </p>
      <p v-else-if="status.host && !status.here" class="muted small">
        The NAS itself cannot look up <span class="mono">{{ status.host }}</span>: it asks its own DNS servers, which may not be your local DNS.
        That is fine as long as your devices find the NAS by that name; if they do not, let your local DNS (router, Pi-hole, Technitium) answer it with the NAS's address.
      </p>
      <p v-else-if="status.host" class="muted small"><span class="mono">{{ status.host }}</span> leads to this NAS on this network.</p>
      <div v-if="status.last" :class="['callout', status.running ? '' : status.last.ok ? 'callout--ok' : 'callout--warn']" role="status">
        <p>
          <template v-if="status.running">Requesting a certificate…</template>
          <template v-else>{{ status.last.ok ? 'Last request worked' : 'Last request failed' }} ({{ ago(status.last.at) }}): {{ status.last.message }}</template>
          <template v-if="!status.running && !status.last.ok && /authentication/i.test(status.last.message)">
            {{ ' ' }}ClouDNS refused the login itself: check the sub-user's password, that it is active, and its allowed IP addresses (API &amp; Resellers in ClouDNS).
          </template>
          {{ ' ' }}<button v-if="status.last.log?.length" type="button" class="linklike small" @click="showLog = !showLog">{{ showLog ? 'Hide' : 'Show' }} the steps</button>
        </p>
        <pre v-if="showLog && status.last.log?.length" class="console">{{ status.last.log.join('\n') }}</pre>
      </div>
    </div>

    <form v-if="status" class="card__body" @submit.prevent="save">
      <HelpForm>
        <template #intro>
          <p>
            Let's Encrypt gives a certificate for a name in a domain you own, such as nas.home.example.com. byonasd proves the name with a
            TXT record it sets through your DNS provider's API, so the NAS need not be reachable from the internet.
          </p>
          <p class="muted">After that, open byonas by that name. Without internet the certificate keeps working; only renewing needs it, from 30 days before the end.</p>
        </template>
        <HelpSection title="Name">
          <div class="form-row">
            <label class="field">
              Name of the NAS
              <input v-model="form.host" class="mono" required placeholder="nas.home.example.com" spellcheck="false" />
            </label>
            <label class="field">
              Mail address <span class="muted">(optional)</span>
              <input v-model="form.email" type="email" placeholder="you@example.com" />
            </label>
          </div>
          <template #help>
            <p>A name under a domain you own. Not .local: Let's Encrypt only certifies public names. The name need not be in public DNS, only the TXT record is.</p>
            <p class="muted">Let's Encrypt mails this address only about your account.</p>
          </template>
        </HelpSection>
        <HelpSection title="ClouDNS">
          <div class="form-row">
            <label class="field">
              API user
              <select v-model="form.kind">
                <option value="sub">Sub-user (sub-auth-id)</option>
                <option value="main">Main account (auth-id)</option>
              </select>
            </label>
            <label class="field">
              ID
              <input v-model="form.id" inputmode="numeric" pattern="[0-9]*" required />
            </label>
            <label class="field">
              Password
              <input v-model="form.password" type="password" autocomplete="off" :placeholder="status.has_password ? 'kept' : ''" :required="!status.has_password" />
            </label>
          </div>
          <template #help>
            <p>The API credentials of ClouDNS, under API &amp; Resellers. A sub-user limited to the domain's zone is the safer choice: byonas only needs to add and remove a TXT record.</p>
            <p class="muted">The password stays on the NAS, in a file only root reads; this page never gets it back.</p>
          </template>
        </HelpSection>
        <HelpSection title="Test first">
          <label class="check"><input v-model="form.staging" type="checkbox" /> Use Let's Encrypt's staging server</label>
          <template #help>
            <p>For trying the setup: staging has no rate limits, but browsers do not trust its certificates. Turn it off for the real one.</p>
          </template>
        </HelpSection>
        <div class="form-row">
          <button type="submit" class="primary" :disabled="!!busy || status.running">{{ busy === 'save' ? 'Saving…' : 'Save' }}</button>
          <span v-if="saved" class="muted small">Saved. byonasd requests a certificate within the hour, or now with Request now.</span>
        </div>
      </HelpForm>
    </form>
  </section>
</template>
