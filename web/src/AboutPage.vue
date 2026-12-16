<script setup lang="ts">
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import Notice from './components/Notice.vue'
import PageHead from './components/PageHead.vue'
import { computed, onMounted, ref } from 'vue'
import { getAbout, getByonas, Unauthorized, type About } from './api'
import BrandName from './BrandName.vue'

// What byonas is, who makes it, and the open source it stands on.

const emit = defineEmits<{ unauthorized: [] }>()
const about = ref<About | null>(null)
const error = ref('')
const newest = ref('')

onMounted(async () => {
  try {
    about.value = await getAbout()
  } catch (e) {
    if (e instanceof Unauthorized) emit('unauthorized')
    else error.value = (e as Error).message
  }
  // The page works without it.
  newest.value = (await getByonas().catch(() => null))?.newest ?? ''
})

// 0.1.0+git20261214100632.f4732a0 is a build after 0.1.0: shown as the
// release, with the commit and day under it.
const release = computed(() => {
  const v = about.value?.version ?? ''
  const m = /^(.*)\+git(\d{4})(\d{2})(\d{2})\d*\.([0-9a-f]+)$/.exec(v)
  return m ? { name: m[1], build: `build ${m[5]} of ${m[2]}-${m[3]}-${m[4]}` } : { name: v, build: '' }
})

const REPO = 'https://github.com/gsid-nl/byonas'
const LINK = 'font-medium text-primary underline-offset-4 hover:underline'

const facts = computed(() => {
  const a = about.value
  if (!a) return []
  return [
    { label: 'Version', value: release.value.name, sub: release.value.build },
    { label: 'System', value: a.os },
    { label: 'Linux', value: a.kernel },
    { label: 'OpenZFS', value: a.zfs },
  ].filter((f) => f.value)
})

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
  <PageHead title="About">
    <p class="text-muted-foreground">Build Your Own NAS: a control panel for a NAS on plain Debian.</p>
  </PageHead>
  <Notice v-if="error" kind="warn">{{ error }}</Notice>

  <Card>
    <CardContent class="grid gap-4">
      <BrandName large />
      <Notice v-if="newest" kind="info" :title="`byonas ${newest} is available`">
        <p><a :class="LINK" href="#system/updates">Update it on the System page</a></p>
      </Notice>
      <p>
        A NAS has one job: keep your data safe and available. byonas makes a self-built NAS good at that, and easy to run. Settings stay where Debian
        keeps them: take byonas away and you still have a normal Debian machine with normal ZFS pools.
      </p>
      <dl v-if="about" class="grid grid-cols-[repeat(auto-fill,minmax(min(100%,12rem),1fr))] gap-3">
        <div v-for="f in facts" :key="f.label" class="rounded-lg border bg-muted/40 px-4 py-3">
          <dt class="text-xs font-semibold tracking-wider text-muted-foreground uppercase">{{ f.label }}</dt>
          <dd class="mt-0.5 font-semibold break-words">{{ f.value }}</dd>
          <dd v-if="f.sub" class="text-xs text-muted-foreground">{{ f.sub }}</dd>
        </div>
      </dl>
    </CardContent>
  </Card>

  <Card>
    <CardHeader>
      <CardTitle class="font-semibold">Made by GSID</CardTitle>
    </CardHeader>
    <CardContent class="grid gap-3">
      <p>
        byonas is made by <a :class="LINK" href="https://gsid.nl/en" target="_blank" rel="noopener">GSID</a>, and it runs our own NAS. Every step of
        building it is written up on <a :class="LINK" href="https://gsid.nl/en/blog/tag/byonas" target="_blank" rel="noopener">the GSID blog</a>.
      </p>
      <p>
        It is open source under the <a :class="LINK" :href="`${REPO}/blob/main/LICENSE`" target="_blank" rel="noopener">Apache License 2.0</a>. The code
        is on <a :class="LINK" :href="REPO" target="_blank" rel="noopener">GitHub</a>; a bug or an idea goes in
        <a :class="LINK" :href="`${REPO}/issues`" target="_blank" rel="noopener">its issues</a>.
      </p>
    </CardContent>
  </Card>

  <Card>
    <CardHeader>
      <CardTitle class="font-semibold">Built on</CardTitle>
      <CardDescription>byonas is a panel; these open source projects do the work.</CardDescription>
    </CardHeader>
    <CardContent>
      <ul class="grid grid-cols-[repeat(auto-fill,minmax(min(100%,18rem),1fr))] gap-x-6 gap-y-2">
        <li v-for="b in BUILT_ON" :key="b.name" class="grid">
          <a :class="LINK" :href="b.url" target="_blank" rel="noopener">{{ b.name }}</a>
          <span class="text-sm text-muted-foreground">{{ b.what }}</span>
        </li>
      </ul>
    </CardContent>
  </Card>
</template>
