<script setup lang="ts">
// Output of a command or a log: monospace, wrapped, scrolls when long.
</script>

<template>
  <pre class="max-h-[28rem] min-w-0 overflow-auto rounded-lg border bg-muted p-3 font-mono text-xs/relaxed break-words whitespace-pre-wrap"><slot /></pre>
</template>
