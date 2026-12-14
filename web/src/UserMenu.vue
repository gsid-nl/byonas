<script setup lang="ts">
import { computed } from 'vue'
import { ChevronsUpDown, Info, KeyRound, LogOut, User } from '@lucide/vue'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'

// Who is logged in, by full name when the account has one, with the pages
// about that account and the way out. compact shows only the initial, for
// the header on a phone.

const props = defineProps<{ user: string; name?: string; compact?: boolean }>()
const emit = defineEmits<{ go: [page: 'profile' | 'passkeys' | 'about']; logout: [] }>()

const shown = computed(() => props.name || props.user)
const initial = computed(() => shown.value.slice(0, 1).toUpperCase())
</script>

<template>
  <DropdownMenu>
    <DropdownMenuTrigger
      :class="[
        'flex min-h-10 items-center gap-2.5 rounded-lg text-left text-sm hover:bg-muted aria-expanded:bg-muted',
        compact ? 'p-1' : 'w-full px-2',
      ]"
      :aria-label="`Account ${shown}`"
    >
      <span class="inline-flex size-8 shrink-0 items-center justify-center rounded-full bg-accent text-xs font-bold text-accent-foreground" aria-hidden="true">
        {{ initial }}
      </span>
      <template v-if="!compact">
        <span class="min-w-0 flex-1 truncate font-medium">{{ shown }}</span>
        <ChevronsUpDown class="size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
      </template>
    </DropdownMenuTrigger>
    <DropdownMenuContent :align="compact ? 'end' : 'start'" class="w-max min-w-44">
      <DropdownMenuLabel v-if="name" class="font-normal text-muted-foreground">Logged in as {{ user }}</DropdownMenuLabel>
      <DropdownMenuItem @select="emit('go', 'profile')"><User /> Profile</DropdownMenuItem>
      <DropdownMenuItem @select="emit('go', 'passkeys')"><KeyRound /> Passkeys</DropdownMenuItem>
      <DropdownMenuItem @select="emit('go', 'about')"><Info /> About byonas</DropdownMenuItem>
      <DropdownMenuSeparator />
      <DropdownMenuItem @select="emit('logout')"><LogOut /> Log out</DropdownMenuItem>
    </DropdownMenuContent>
  </DropdownMenu>
</template>
