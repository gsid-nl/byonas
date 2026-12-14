<script setup lang="ts">
import { computed } from 'vue'
import Icon from './Icon.vue'
import { usePopup } from './popup'

// Who is logged in, by full name when the account has one, with the pages
// about that account and the way out.

const props = defineProps<{ user: string; name?: string }>()
const emit = defineEmits<{ go: [page: 'profile' | 'passkeys' | 'about']; logout: [] }>()
const { open, toggle } = usePopup()

const shown = computed(() => props.name || props.user)
const initial = computed(() => shown.value.slice(0, 1).toUpperCase())

function pick(e: 'profile' | 'passkeys' | 'about' | 'logout') {
  open.value = false
  if (e === 'logout') emit('logout')
  else emit('go', e)
}
</script>

<template>
  <div ref="root" class="dropdown">
    <button ref="button" type="button" class="user-button" :aria-expanded="open" aria-haspopup="menu" @click="toggle">
      <span class="user-button__avatar" aria-hidden="true">{{ initial }}</span>
      <span class="user-button__name">{{ shown }}</span>
      <Icon name="chevron" class="user-button__chevron" />
    </button>
    <div v-if="open" class="dropdown__panel user-menu" role="menu" :aria-label="`Account ${user}`">
      <p v-if="name" class="user-menu__who muted small">Logged in as {{ user }}</p>
      <button type="button" role="menuitem" @click="pick('profile')"><Icon name="user" /> Profile</button>
      <button type="button" role="menuitem" @click="pick('passkeys')"><Icon name="key" /> Passkeys</button>
      <button type="button" role="menuitem" @click="pick('about')"><Icon name="info" /> About byonas</button>
      <hr />
      <button type="button" role="menuitem" @click="pick('logout')"><Icon name="logout" /> Log out</button>
    </div>
  </div>
</template>
