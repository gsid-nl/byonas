<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { getAbout, Unauthorized, type About } from './api'
import BrandName from './BrandName.vue'

// What byonas is, who makes it, and the open source it stands on.

const emit = defineEmits<{ unauthorized: [] }>()
const about = ref<About | null>(null)
const error = ref('')

onMounted(async () => {
  try {
    about.value = await getAbout()
  } catch (e) {
    if (e instanceof Unauthorized) emit('unauthorized')
    else error.value = (e as Error).message
  }
})

// 0.1.0+git20261214100632.f4732a0 is a build after 0.1.0: shown as the
// release, with the commit and day under it.
const release = computed(() => {
  const v = about.value?.version ?? ''
  const m = /^(.*)\+git(\d{4})(\d{2})(\d{2})\d*\.([0-9a-f]+)$/.exec(v)
  return m ? { name: m[1], build: `build ${m[5]} of ${m[2]}-${m[3]}-${m[4]}` } : { name: v, build: '' }
})

const REPO = 'https://github.com/gsid-nl/byonas'

// The programs byonas drives; it adds a panel, they do the work.
const BUILT_ON: { name: string; url: string; what: string }[] = [
  { name: 'Debian', url: 'https://www.debian.org/', what: 'the system, its packages and updates' },
  { name: 'OpenZFS', url: 'https://openzfs.org/', what: 'pools, datasets and snapshots' },
  { name: 'Docker', url: 'https://www.docker.com/', what: 'apps, as Compose stacks' },
  { name: 'Samba', url: 'https://www.samba.org/', what: 'SMB shares and Time Machine' },
  { name: 'Linux NFS server', url: 'https://linux-nfs.org/', what: 'NFS shares' },
  { name: 'restic', url: 'https://restic.net/', what: 'backups of other machines and the off-site copy' },
  { name: 'rclone', url: 'https://rclone.org/', what: 'cloud sync' },
  { name: 'WireGuard', url: 'https://www.wireguard.com/', what: 'VPN' },
  { name: 'OpenVPN', url: 'https://openvpn.net/community/', what: 'VPN' },
  { name: 'smartmontools', url: 'https://www.smartmontools.org/', what: 'disk health' },
  { name: 'msmtp', url: 'https://marlam.de/msmtp/', what: 'mail for alerts' },
  { name: 'systemd', url: 'https://systemd.io/', what: 'services, timers and the network' },
  { name: 'Go', url: 'https://go.dev/', what: 'byonasd and byonas-web' },
  { name: 'Vue', url: 'https://vuejs.org/', what: 'this web app' },
]
</script>

<template>
  <header class="page__head">
    <div>
      <h1>About</h1>
      <p>Build Your Own NAS: a control panel for a NAS on plain Debian.</p>
    </div>
  </header>
  <p v-if="error" class="callout callout--warn" role="alert">{{ error }}</p>

  <section class="card about">
    <div class="card__body about__intro">
      <BrandName large />
      <p>
        A NAS has one job: keep your data safe and available. byonas makes a self-built NAS good at that, and easy to run. Settings stay where Debian
        keeps them: take byonas away and you still have a normal Debian machine with normal ZFS pools.
      </p>
      <dl v-if="about" class="facts">
        <div class="fact">
          <dt>Version</dt>
          <dd>
            {{ release.name }}
            <span v-if="release.build" class="sub">{{ release.build }}</span>
          </dd>
        </div>
        <div v-if="about.os" class="fact">
          <dt>System</dt>
          <dd>{{ about.os }}</dd>
        </div>
        <div v-if="about.kernel" class="fact">
          <dt>Linux</dt>
          <dd>{{ about.kernel }}</dd>
        </div>
        <div v-if="about.zfs" class="fact">
          <dt>OpenZFS</dt>
          <dd>{{ about.zfs }}</dd>
        </div>
      </dl>
    </div>
  </section>

  <section class="card about">
    <header class="card__head"><h2>Made by GSID</h2></header>
    <div class="card__body about__text">
      <p>
        byonas is made by <a href="https://gsid.nl/en" target="_blank" rel="noopener">GSID</a>, and it runs our own NAS. Every step of building it is written
        up on <a href="https://gsid.nl/en/blog/tag/byonas" target="_blank" rel="noopener">the GSID blog</a>.
      </p>
      <p>
        It is open source under the <a :href="`${REPO}/blob/main/LICENSE`" target="_blank" rel="noopener">Apache License 2.0</a>. The code is on
        <a :href="REPO" target="_blank" rel="noopener">GitHub</a>; a bug or an idea goes in
        <a :href="`${REPO}/issues`" target="_blank" rel="noopener">its issues</a>.
      </p>
    </div>
  </section>

  <section class="card about">
    <header class="card__head"><h2>Built on</h2></header>
    <div class="card__body">
      <p class="muted">byonas is a panel; these open source projects do the work.</p>
      <ul class="about__built">
        <li v-for="b in BUILT_ON" :key="b.name">
          <a :href="b.url" target="_blank" rel="noopener">{{ b.name }}</a>
          <span class="muted">{{ b.what }}</span>
        </li>
      </ul>
    </div>
  </section>
</template>
