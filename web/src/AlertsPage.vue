<script setup lang="ts">
import { TriangleAlert } from '@lucide/vue'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import FormField from './components/FormField.vue'
import LogView from './components/LogView.vue'
import Notice from './components/Notice.vue'
import PageHead from './components/PageHead.vue'
import StateBadge from './components/StateBadge.vue'
import { computed, ref } from 'vue'
import { getAlerts, getOverview, setMail, setScrubMail, smartdMail, smartdNVMe, testMail, Unauthorized, type AlertsStatus, type MailSettings, type Overview, type WatchedAlert } from './api'
import { ago, hours } from './format'
import { MAIL_SECURITY, SCRUB_MAIL } from './choices'
import ChoicePicker from './ChoicePicker.vue'
import HelpForm from './HelpForm.vue'
import HelpSection from './HelpSection.vue'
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

async function smartd(fix: 'mail' | 'nvme' = 'mail') {
  busy.value = 'smartd'
  try {
    await (fix === 'nvme' ? smartdNVMe() : smartdMail())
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
  <PageHead title="Alerts">
    <p class="text-muted-foreground">
      When ZFS, a disk or a scrub has something to say, it mails root. byonas sets up where that mail goes: msmtp sends it through your mail server to your
      address.
    </p>
  </PageHead>

  <SubTabs
    page="alerts"
    :current="tab"
    :tabs="[
      { id: 'open', label: 'Open alerts', count: (overview?.attention.length ?? 0) + (overview?.notes.length ?? 0), warn: !!overview?.attention.length },
      { id: 'mail', label: 'Mail' },
      { id: 'senders', label: 'Who mails', count: status?.senders.length },
    ]"
  />

  <Notice v-if="error" kind="bad">{{ error }}</Notice>

  <Card v-if="tab === 'open' && overview">
    <CardHeader>
      <CardTitle class="font-semibold">Open alerts</CardTitle>
      <CardDescription>These close by themselves once what they describe is fixed.</CardDescription>
    </CardHeader>
    <CardContent>
      <p v-if="!overview.attention.length && !overview.notes.length" class="text-muted-foreground">Nothing is wrong right now.</p>
      <ul v-else class="grid gap-2">
        <li v-for="a in overview.attention" :key="a" class="flex gap-2.5 rounded-lg border border-bad/40 bg-bad-bg p-3 text-sm">
          <TriangleAlert class="mt-px size-4 shrink-0 text-bad" aria-hidden="true" />{{ a }}
        </li>
        <li v-for="n in overview.notes" :key="n" class="flex gap-2.5 rounded-lg border border-warn/40 bg-warn-bg p-3 text-sm">
          <TriangleAlert class="mt-px size-4 shrink-0 text-warn" aria-hidden="true" />{{ n }}
        </li>
      </ul>
    </CardContent>
  </Card>

  <Card v-else-if="tab === 'mail' && status">
    <CardHeader>
      <CardTitle class="font-semibold">Mail</CardTitle>
    </CardHeader>
    <CardContent class="grid gap-4">
      <Notice v-if="!status.mail.installed || status.mail.sendmail === ''" kind="warn">
        <p>msmtp is not installed, so no mail leaves this machine. byonas installs it with bsd-mailx, the mail command zed and smartd use.</p>
        <InstallButton name="msmtp-mta" @done="load">msmtp-mta bsd-mailx</InstallButton>
      </Notice>
      <Notice v-else-if="status.mail.sendmail !== 'msmtp'" kind="warn">
        Mail goes through {{ status.mail.sendmail }}, not msmtp. byonas leaves it alone: send root's mail to your address
        there.
      </Notice>
      <template v-else-if="form">
        <form @submit.prevent="save">
          <HelpForm>
            <template #intro>
              <p>ZFS, smartd and mdadm mail root. These settings send that mail through your mail server to your addresses.</p>
              <p class="text-muted-foreground">They go into {{ status.mail.file }}, which only root can read as it holds the password; {{ status.mail.aliases }} sends mail for root, and any other user here, to your addresses.</p>
            </template>
            <HelpSection title="Mail server">
              <div class="flex flex-wrap items-end gap-3">
                <FormField class="min-w-48 flex-1" label="Mail server">
                  <Input v-model.trim="form.host" required spellcheck="false" placeholder="for example: smtp.gmail.com" />
                </FormField>
                <FormField label="Port">
                  <Input v-model.number="form.port" type="number" min="1" max="65535" class="w-28" />
                </FormField>
              </div>
              <template #help>
                <p>The server your mail program sends with (SMTP), as your provider names it: smtp.gmail.com for Gmail, smtp.office365.com for Microsoft 365.</p>
                <p class="text-muted-foreground">The port follows the security you pick; change it only when your provider names another.</p>
              </template>
            </HelpSection>
            <ChoicePicker :model-value="form.security" :topic="MAIL_SECURITY" label="Security" name="mail-security" @update:model-value="setSecurity" />
            <HelpSection title="Login">
              <div class="flex flex-wrap items-end gap-3">
                <FormField class="min-w-48 flex-1" label="Login">
                  <Input v-model.trim="form.user" autocomplete="off" spellcheck="false" placeholder="empty for none" />
                </FormField>
                <FormField v-if="form.user" class="min-w-48 flex-1" label="Password">
                  <Input
                    v-model="form.password"
                    type="password"
                    autocomplete="new-password"
                    :placeholder="status.mail.password_set && status.mail.user ? 'unchanged' : ''"
                    :required="!status.mail.password_set || !status.mail.user" />
                </FormField>
              </div>
              <template #help>
                <p>Usually your mail address and its password. Gmail and Microsoft 365 want an app password, not the one you log in with: make one in the security settings of the account.</p>
                <p class="text-muted-foreground">The password is never shown again; leave it empty to keep it. No login is only for a relay in your own network.</p>
              </template>
            </HelpSection>
            <HelpSection title="Addresses">
              <div class="flex flex-wrap items-end gap-3">
                <FormField class="min-w-48 flex-1" label="Sender">
                  <Input v-model.trim="form.from" type="email" required placeholder="for example: nas@example.com" />
                </FormField>
                <FormField class="min-w-48 flex-1" label="Send alerts to">
                  <Input v-model.trim="form.to" required placeholder="you@example.com, more separated by commas" />
                </FormField>
              </div>
              <template #help>
                <p>The sender the mails come from, and who gets them. Several addresses are separated by commas.</p>
                <p class="text-muted-foreground">Many servers only accept a sender that belongs to the login.</p>
              </template>
            </HelpSection>
            <LogView v-if="formError" class="text-bad">{{ formError }}</LogView>
            <Notice v-if="saved" kind="ok">{{ saved }}</Notice>
            <Notice v-if="testResult" :kind="testResult.ok ? 'ok' : 'warn'">
              <p v-if="testResult.ok">{{ testResult.text }}</p>
              <p v-else>The test mail failed. msmtp said: <span class="font-mono break-all">{{ testResult.text }}</span></p>
            </Notice>
            <div class="flex flex-wrap items-end gap-3">
              <Button type="submit" :disabled="!!busy">{{ busy === 'save' ? 'Saving…' : 'Save' }}</Button>
              <Button variant="outline" type="button" :disabled="!!busy || !configured" @click="test">{{ busy === 'test' ? 'Sending…' : 'Send test mail' }}</Button>
            </div>
          </HelpForm>
        </form>
      </template>
      <Notice v-if="canMail && !status.mail.mail_command" kind="warn">
        <p>zed and smartd mail with the mail command, which is not installed.</p>
        <InstallButton name="bsd-mailx" @done="load">bsd-mailx</InstallButton>
      </Notice>
    </CardContent>
  </Card>

  <Card v-else-if="tab === 'senders' && status?.senders.length" class="gap-0 py-0">
    <CardHeader class="border-b py-4">
      <CardTitle class="font-semibold">Who mails</CardTitle>
    </CardHeader>
    <ul class="divide-y">
      <li v-for="s in status.senders" :key="s.id" class="grid gap-x-4 gap-y-2 p-4 sm:grid-cols-[8rem_minmax(0,1fr)]">
        <div><StateBadge :kind="s.ok ? 'ok' : 'warn'">{{ s.ok ? 'Mails' : 'Not mailing' }}</StateBadge></div>
        <div class="grid min-w-0 gap-1.5">
          <strong>{{ SENDERS[s.id] }}</strong>
          <p class="text-sm">{{ s.text }}</p>
          <p v-if="s.fix" class="text-sm text-muted-foreground">To fix, as root: <code class="font-mono text-xs break-all">{{ s.fix }}</code></p>
          <p v-if="s.action === 'smartd-mail'" class="flex flex-wrap items-end gap-3">
            <Button variant="outline" size="sm" type="button" :disabled="busy === 'smartd'" @click="smartd()">{{ busy === 'smartd' ? 'Turning on…' : 'Mail from smartd' }}</Button>
            <span class="text-sm text-muted-foreground">Adds -m root to /etc/smartd.conf, as Debian's own file has it; smartd then mails root like zed does.</span>
          </p>
          <Notice v-if="s.note" kind="warn">
            <p>{{ s.note }}</p>
            <p v-if="s.action === 'smartd-nvme'" class="flex flex-wrap items-end gap-3">
              <Button variant="outline" size="sm" type="button" :disabled="busy === 'smartd'" @click="smartd('nvme')">
                {{ busy === 'smartd' ? 'Changing…' : 'Give the NVMe drives their own lines' }}
              </Button>
              <span class="text-muted-foreground">
                Adds a line per NVMe drive to /etc/smartd.conf, ahead of DEVICESCAN: the same checks and mail, without -W. DEVICESCAN then skips them.
              </span>
            </p>
          </Notice>
          <ul v-if="s.id === 'byonas' && status.open.length" class="grid list-disc gap-1 pl-5 text-sm">
            <li v-for="a in status.open" :key="a.key">
              <strong>{{ a.subject }}</strong> <span class="text-muted-foreground">{{ watched(a) }}</span>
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
  </Card>
  <Card v-else-if="tab === 'senders' && status">
    <CardContent class="text-center text-muted-foreground">Nothing on this machine has mailed yet.</CardContent>
  </Card>
</template>
