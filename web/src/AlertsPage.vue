<script setup lang="ts">
import { computed, ref } from 'vue'
import { getAlerts, getOverview, setMail, setScrubMail, smartdMail, testMail, Unauthorized, type AlertsStatus, type MailSettings, type Overview, type WatchedAlert } from './api'
import { ago, hours } from './format'
import { MAIL_SECURITY, SCRUB_MAIL } from './choices'
import ChoicePicker from './ChoicePicker.vue'
import HelpForm from './HelpForm.vue'
import HelpSection from './HelpSection.vue'
import Icon from './Icon.vue'
import InstallButton from './InstallButton.vue'
import { useLive } from './live'
import SubTabs from './SubTabs.vue'
import { useTab } from './nav'

// Alerts: what is wrong now, where the mail about it goes, and who sends
// it. ZFS (zed), smartd and mdadm mail root; byonas sets up msmtp to send
// root's mail to you, in /etc/msmtprc and /etc/aliases.

const emit = defineEmits<{ unauthorized: [] }>()

const status = ref<AlertsStatus | null>(null)
const overview = ref<Overview | null>(null)
const error = ref('')
const busy = ref('')
const form = ref<MailSettings | null>(null)
const formError = ref('')
const saved = ref('')
const testResult = ref<{ ok: boolean; text: string } | null>(null)

function fail(e: unknown) {
  if (e instanceof Unauthorized) emit('unauthorized')
  else error.value = (e as Error).message
}

function fill(st: AlertsStatus) {
  const m = st.mail
  form.value = {
    host: m.host,
    port: m.port || 587,
    security: m.host ? m.security : 'starttls',
    user: m.user,
    password: '',
    from: m.from,
    to: m.to,
  }
}

async function load() {
  try {
    const [st, ov] = await Promise.all([getAlerts(), getOverview()])
    status.value = st
    overview.value = ov
    if (!form.value) fill(st)
    error.value = ''
  } catch (e) {
    fail(e)
  }
}

const PORTS: Record<string, number> = { starttls: 587, tls: 465, off: 25 }

function setSecurity(v: string) {
  const f = form.value!
  // A port that was the default of the old choice follows the new one.
  if (f.port === PORTS[f.security] || !f.port) f.port = PORTS[v]
  f.security = v
}

const canMail = computed(() => status.value?.mail.installed && status.value.mail.sendmail === 'msmtp')
const configured = computed(() => {
  const m = status.value?.mail
  return !!m && m.sendmail === 'msmtp' && !!m.host && !!m.to
})

async function save() {
  formError.value = ''
  saved.value = ''
  testResult.value = null
  busy.value = 'save'
  try {
    await setMail(form.value!)
    form.value!.password = ''
    saved.value = 'Saved. Send a test mail to see that it arrives.'
    status.value = await getAlerts()
  } catch (e) {
    if (e instanceof Unauthorized) emit('unauthorized')
    else formError.value = (e as Error).message
  } finally {
    busy.value = ''
  }
}

async function test() {
  testResult.value = null
  saved.value = ''
  busy.value = 'test'
  try {
    await testMail()
    testResult.value = { ok: true, text: `Sent to ${status.value!.mail.to}. If it does not arrive within a few minutes, look in the spam folder.` }
  } catch (e) {
    if (e instanceof Unauthorized) emit('unauthorized')
    else testResult.value = { ok: false, text: (e as Error).message }
  } finally {
    busy.value = ''
  }
}

async function scrubMail(v: string) {
  busy.value = 'scrubs'
  try {
    await setScrubMail(v === 'always')
    status.value = await getAlerts()
  } catch (e) {
    fail(e)
  } finally {
    busy.value = ''
  }
}

async function smartd() {
  busy.value = 'smartd'
  try {
    await smartdMail()
    status.value = await getAlerts()
  } catch (e) {
    fail(e)
  } finally {
    busy.value = ''
  }
}

const SENDERS: Record<string, string> = {
  zed: 'ZFS events (zed)',
  scrub: 'Scrubs',
  smartd: 'Disk health (smartd)',
  mdadm: 'RAID arrays (mdadm)',
  byonas: 'byonas itself',
}

function watched(a: WatchedAlert): string {
  if (a.solved) return 'solved; the mail that says so goes out with the next check'
  if (a.mailed) return `opened ${ago(a.since)}, mailed`
  const m = status.value?.mail
  if (!m || m.sendmail !== 'msmtp' || !m.host || !m.to) return `opened ${ago(a.since)}, mailed once the mail is set up`
  const left = a.since + a.after - Date.now() / 1000
  if (left > 3600) return `opened ${ago(a.since)}, mailed if it still is in ${hours(Math.ceil(left / 3600))}`
  return `opened ${ago(a.since)}, mailed with the next check`
}

const tab = useTab('alerts', ['open', 'mail', 'senders'] as const)

useLive(load, 15_000)
</script>

<template>
  <header class="page__head">
    <div>
      <h1>Alerts</h1>
      <p>
        When ZFS, a disk or a scrub has something to say, it mails root. byonas sets up where that mail goes: msmtp
        sends it through your mail server to your address.
      </p>
    </div>
  </header>

  <SubTabs
    page="alerts"
    :current="tab"
    :tabs="[
      { id: 'open', label: 'Open alerts', count: (overview?.attention.length ?? 0) + (overview?.notes.length ?? 0), warn: !!overview?.attention.length },
      { id: 'mail', label: 'Mail' },
      { id: 'senders', label: 'Who mails', count: status?.senders.length },
    ]"
  />

  <p v-if="error" class="error" role="alert">{{ error }}</p>

  <section v-if="tab === 'open' && overview" class="card">
    <header class="card__head">
      <h2>Open alerts</h2>
    </header>
    <div class="card__body">
      <p v-if="!overview.attention.length && !overview.notes.length" class="muted">Nothing is wrong right now.</p>
      <ul v-else class="alerts">
        <li v-for="a in overview.attention" :key="a" class="alerts__item alerts__item--bad"><Icon name="alert" />{{ a }}</li>
        <li v-for="n in overview.notes" :key="n" class="alerts__item"><Icon name="alert" />{{ n }}</li>
      </ul>
      <p class="muted small">These close by themselves once what they describe is fixed.</p>
    </div>
  </section>

  <section v-else-if="tab === 'mail' && status" class="card">
    <header class="card__head">
      <h2>Mail</h2>
    </header>
    <div class="card__body form-stack">
      <div v-if="!status.mail.installed || status.mail.sendmail === ''" class="callout callout--warn">
        <p>msmtp is not installed, so no mail leaves this machine. byonas installs it with bsd-mailx, the mail command zed and smartd use.</p>
        <InstallButton name="msmtp-mta" @done="load">msmtp-mta bsd-mailx</InstallButton>
      </div>
      <p v-else-if="status.mail.sendmail !== 'msmtp'" class="callout callout--warn">
        Mail goes through {{ status.mail.sendmail }}, not msmtp. byonas leaves it alone: send root's mail to your address
        there.
      </p>
      <template v-else-if="form">
        <form @submit.prevent="save">
          <HelpForm>
            <template #intro>
              <p>ZFS, smartd and mdadm mail root. These settings send that mail through your mail server to your addresses.</p>
              <p class="muted">They go into {{ status.mail.file }}, which only root can read as it holds the password; {{ status.mail.aliases }} sends mail for root, and any other user here, to your addresses.</p>
            </template>
            <HelpSection title="Mail server">
              <div class="form-row">
                <label class="field field--grow">
                  Mail server
                  <input v-model.trim="form.host" required spellcheck="false" placeholder="for example: smtp.gmail.com" />
                </label>
                <label class="field">
                  Port
                  <input v-model.number="form.port" type="number" min="1" max="65535" class="rowedit__port" />
                </label>
              </div>
              <template #help>
                <p>The server your mail program sends with (SMTP), as your provider names it: smtp.gmail.com for Gmail, smtp.office365.com for Microsoft 365.</p>
                <p class="muted">The port follows the security you pick; change it only when your provider names another.</p>
              </template>
            </HelpSection>
            <ChoicePicker :model-value="form.security" :topic="MAIL_SECURITY" label="Security" name="mail-security" @update:model-value="setSecurity" />
            <HelpSection title="Login">
              <div class="form-row">
                <label class="field field--grow">
                  Login
                  <input v-model.trim="form.user" autocomplete="off" spellcheck="false" placeholder="empty for none" />
                </label>
                <label v-if="form.user" class="field field--grow">
                  Password
                  <input
                    v-model="form.password"
                    type="password"
                    autocomplete="new-password"
                    :placeholder="status.mail.password_set && status.mail.user ? 'unchanged' : ''"
                    :required="!status.mail.password_set || !status.mail.user"
                  />
                </label>
              </div>
              <template #help>
                <p>Usually your mail address and its password. Gmail and Microsoft 365 want an app password, not the one you log in with: make one in the security settings of the account.</p>
                <p class="muted">The password is never shown again; leave it empty to keep it. No login is only for a relay in your own network.</p>
              </template>
            </HelpSection>
            <HelpSection title="Addresses">
              <div class="form-row">
                <label class="field field--grow">
                  Sender
                  <input v-model.trim="form.from" type="email" required placeholder="for example: nas@example.com" />
                </label>
                <label class="field field--grow">
                  Send alerts to
                  <input v-model.trim="form.to" required placeholder="you@example.com, more separated by commas" />
                </label>
              </div>
              <template #help>
                <p>The sender the mails come from, and who gets them. Several addresses are separated by commas.</p>
                <p class="muted">Many servers only accept a sender that belongs to the login.</p>
              </template>
            </HelpSection>
            <pre v-if="formError" class="error console">{{ formError }}</pre>
            <p v-if="saved" class="callout callout--ok">{{ saved }}</p>
            <p v-if="testResult" :class="['callout', testResult.ok ? 'callout--ok' : 'callout--warn']">
              <template v-if="testResult.ok">{{ testResult.text }}</template>
              <template v-else>The test mail failed. msmtp said: <span class="mono">{{ testResult.text }}</span></template>
            </p>
            <div class="form-row">
              <button type="submit" class="primary" :disabled="!!busy">{{ busy === 'save' ? 'Saving…' : 'Save' }}</button>
              <button type="button" :disabled="!!busy || !configured" @click="test">{{ busy === 'test' ? 'Sending…' : 'Send test mail' }}</button>
            </div>
          </HelpForm>
        </form>
      </template>
      <div v-if="canMail && !status.mail.mail_command" class="callout callout--warn">
        <p>zed and smartd mail with the mail command, which is not installed.</p>
        <InstallButton name="bsd-mailx" @done="load">bsd-mailx</InstallButton>
      </div>
    </div>
  </section>

  <section v-else-if="tab === 'senders' && status?.senders.length" class="card">
    <header class="card__head">
      <h2>Who mails</h2>
    </header>
    <ul class="senders">
      <li v-for="s in status.senders" :key="s.id" class="senders__item">
        <span :class="['badge', s.ok ? 'ok' : 'warn']">{{ s.ok ? 'Mails' : 'Not mailing' }}</span>
        <div class="senders__body">
          <strong>{{ SENDERS[s.id] }}</strong>
          <p class="small">{{ s.text }}</p>
          <p v-if="s.fix" class="small muted">To fix, as root: <code>{{ s.fix }}</code></p>
          <p v-if="s.action === 'smartd-mail'" class="form-row">
            <button type="button" class="compact" :disabled="busy === 'smartd'" @click="smartd">{{ busy === 'smartd' ? 'Turning on…' : 'Mail from smartd' }}</button>
            <span class="small muted">Adds -m root to /etc/smartd.conf, as Debian's own file has it; smartd then mails root like zed does.</span>
          </p>
          <ul v-if="s.id === 'byonas' && status.open.length" class="watched small">
            <li v-for="a in status.open" :key="a.key">
              <strong>{{ a.subject }}</strong> <span class="muted">{{ watched(a) }}</span>
            </li>
          </ul>
          <ChoicePicker
            v-if="s.id === 'scrub'"
            :model-value="status.scrubs_always ? 'always' : 'problems'"
            :topic="SCRUB_MAIL"
            label="Mail"
            name="scrub-mail"
            :disabled="busy === 'scrubs' ? { always: 'Saving…', problems: 'Saving…' } : undefined"
            @update:model-value="scrubMail"
          />
        </div>
      </li>
    </ul>
  </section>
  <p v-else-if="tab === 'senders' && status" class="card empty">Nothing on this machine has mailed yet.</p>
</template>
