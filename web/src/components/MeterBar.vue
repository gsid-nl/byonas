<script setup lang="ts">
// A bar from 0 to 100 with a line under it; at full it turns to warn.
withDefaults(defineProps<{ value: number; label: string; full?: number }>(), { full: 90 })
</script>

<template>
  <div class="grid min-w-32 gap-1">
    <div class="h-1.5 overflow-hidden rounded-full bg-muted" role="meter" :aria-valuenow="value" aria-valuemin="0" aria-valuemax="100" :aria-label="label">
      <div :class="['h-full rounded-full', value >= full ? 'bg-warn' : 'bg-primary']" :style="{ width: `${Math.min(100, Math.max(0, value))}%` }" />
    </div>
    <span class="text-xs text-muted-foreground"><slot /></span>
  </div>
</template>
