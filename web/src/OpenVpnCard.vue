<script setup lang="ts">
import { computed, ref } from 'vue'
import { bootOpenvpn, deleteOpenvpn, getOpenvpn, getOpenvpnLogs, keepOpenvpn, turnOpenvpn, Unauthorized, type OvpnClient, type OvpnStatus } from './api'
import Icon from './Icon.vue'
import InstallButton from './InstallButton.vue'
import { useLive } from './live'
import OpenVpnDialog from './OpenVpnDialog.vue'

// The OpenVPN connections of the VPN tab: on or off, at boot or not, and
// the tunnel's address once connected. Turning one on or off waits for
// this page: the NAS undoes it when the answer does not come back.

const emit = defineEmits<{ unauthorized: [] }>()

const status = ref<OvpnStatus | null>(null)
const error = ref('')
const busy = ref('')
const open = ref<{ client: OvpnClient | null } | null>(null)
const logs = ref<Record<string, string>>({})

function fail(e: unknown) {
  if (e instanceof Unauthorized) emit('unauthorized')
  else error.value = (e as Error).message
}

async function load() {
  try {
    status.value = await getOpenvpn()
    for (const name of Object.keys(logs.value)) logs.value[name] = (await getOpenvpnLogs(name)).output
  } catch (e) {
    fail(e)
  }
}
const live = useLive(load, () => (busy.value || status.value?.clients.some((c) => c.pending || c.connecting) ? 2_000 : 5_000))

const names = computed(() => status.value?.clients.map((c) => c.name) ?? [])

function state(c: OvpnClient): { label: string; kind: string } {
  if (c.failed) return { label: 'Failed', kind: 'bad' }
  if (c.active) return { label: 'Connected', kind: 'ok' }
  if (c.connecting) return { label: 'Connecting', kind: 'warn' }
  return { label: 'Off', kind: '' }
}

async function step(name: string, fn: () => Promise<void>) {
  busy.value = name
  error.value = ''
  try {
    await fn()
  } catch (e) {
    fail(e)
  } finally {
    busy.value = ''
  }
  await live.now()
}

// The answer came back, so the page still reaches the NAS: keep it.
const turn = (c: OvpnClient, on: boolean) =>
  step(c.name, async () => {
    await turnOpenvpn(c.name, on)
    await keepOpenvpn(c.name)
  })
const boot = (c: OvpnClient, on: boolean) => step(c.name, () => bootOpenvpn(c.name, on))

function remove(c: OvpnClient) {
  if (!window.confirm(`Delete connection ${c.name}? Its file goes, with the login byonas kept for it.`)) return
  step(c.name, () => deleteOpenvpn(c.name))
}

async function toggleLog(c: OvpnClient) {
  if (c.name in logs.value) {
    delete logs.value[c.name]
    return
  }
  try {
    logs.value[c.name] = (await getOpenvpnLogs(c.name)).output
  } catch (e) {
    fail(e)
  }
}
</script>

<template>
  <section class="card">
    <header class="card__head">
      <h2>OpenVPN</h2>
      <div v-if="status?.installed" class="actions">
        <button type="button" class="compact" @click="open = { client: null }"><Icon name="download" />Import file</button>
      </div>
    </header>

    <div v-if="error || (status && !status.installed)" class="card__body">
      <pre v-if="error" class="error console" role="alert">{{ error }}</pre>
      <div v-if="status && !status.installed" class="callout">
        <p>OpenVPN is not installed. byonas needs it to connect to an OpenVPN server, such as a VPN provider's or your office's.</p>
        <InstallButton name="openvpn" @done="load">openvpn</InstallButton>
      </div>
    </div>

    <div v-if="status?.installed && !status.clients.length" class="card__body">
      <p class="muted">No connections yet. Import the .ovpn file a VPN provider or your office gave you: this NAS then connects to that server as a client.</p>
    </div>

    <div v-if="status?.clients.length" class="table-wrap">
      <table class="apps">
        <thead>
          <tr>
            <th scope="col">Connection</th>
            <th scope="col">State</th>
            <th scope="col">Tunnel</th>
            <th scope="col">At boot</th>
            <th scope="col"><span class="sr-only">Actions</span></th>
          </tr>
        </thead>
        <tbody>
          <template v-for="c in status.clients" :key="c.name">
            <tr>
              <th scope="row">
                <span class="mono">{{ c.name }}</span>
                <span class="sub">
                  <template v-if="c.why">{{ c.why }}</template>
                  <template v-else>{{ c.remotes[0] }}<template v-if="c.remotes.length > 1"> and {{ c.remotes.length - 1 }} more</template>{{ c.full ? ', all traffic' : '' }}{{ c.user ? `, as ${c.user}` : '' }}</template>
                </span>
              </th>
              <td>
                <span :class="['badge', state(c).kind]">{{ state(c).label }}</span>
                <span v-if="c.pending" class="muted small"> waiting for this page</span>
                <span v-if="c.connecting && c.problem" class="sub" :title="c.problem">Retrying: {{ c.problem }}</span>
              </td>
              <td>
                <template v-if="c.active && c.interface">
                  <span class="mono">{{ c.interface }}</span>
                  <span v-for="a in c.addresses" :key="a" class="sub mono">{{ a }}</span>
                </template>
                <span v-else class="muted">–</span>
              </td>
              <td>
                <label class="check small">
                  <input type="checkbox" :checked="c.boot" :disabled="!!busy || (!!c.why && !c.boot)" @change="boot(c, ($event.target as HTMLInputElement).checked)" />
                  <span class="sr-only">Start {{ c.name }} at boot</span>
                </label>
              </td>
              <td class="row-actions">
                <button v-if="!c.active && !c.connecting" type="button" class="compact" :disabled="!!busy || !!c.why" @click="turn(c, true)"><Icon name="play" />Turn on</button>
                <button v-else type="button" class="compact" :disabled="!!busy" @click="turn(c, false)"><Icon name="stop" />Turn off</button>
                <button v-if="c.auth" type="button" class="ghost compact" @click="open = { client: c }">Login</button>
                <button type="button" class="ghost compact" @click="toggleLog(c)">{{ c.name in logs ? 'Hide log' : 'Log' }}</button>
                <button v-if="!c.active && !c.connecting" type="button" class="ghost compact danger" :disabled="!!busy" @click="remove(c)">Delete</button>
              </td>
            </tr>
            <tr v-if="c.name in logs">
              <td colspan="5"><pre class="console">{{ logs[c.name] || 'Nothing logged yet.' }}</pre></td>
            </tr>
          </template>
        </tbody>
      </table>
    </div>

    <OpenVpnDialog v-if="open" :client="open.client" :names="names" @close="open = null" @saved="live.now()" @unauthorized="emit('unauthorized')" />
  </section>
</template>
