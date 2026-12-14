<script setup lang="ts">
import { ChevronRight } from '@lucide/vue'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { computed, onMounted, reactive } from 'vue'
import { agentFolder, Unauthorized } from './api'

// The folders of a machine as a tree to tick what goes into its backup.
// Its agent lists each folder when it is opened. A ticked folder is backed
// up with everything in it; unticking a folder inside one makes it an
// exclude (its full path). Folders skipped by a name pattern, such as
// node_modules, show as skipped. With single, one folder is picked instead
// (paths holds it), and excludes are not used.

const props = defineProps<{ machine: string; os: string; paths: string[]; excludes: string[]; single?: boolean }>()
const emit = defineEmits<{ 'update:paths': [string[]]; 'update:excludes': [string[]]; unauthorized: [] }>()

const windows = props.os === 'windows'
const sep = windows ? '\\' : '/'
const top = windows ? '' : '/'

interface Node {
  name: string
  path: string
  open: boolean
  loading: boolean
  error: string
  children?: string[]
  more?: boolean
}

const nodes = reactive(new Map<string, Node>())

const isAbs = (p: string) => (windows ? /^[A-Za-z]:\\/.test(p) : p.startsWith('/'))
const absExcludes = computed(() => props.excludes.filter(isAbs))
// Patterns without a separator: restic skips a name like that wherever it is.
const namePatterns = computed(() =>
  props.excludes
    .filter((e) => !isAbs(e) && !e.includes('/') && !e.includes('\\'))
    .map((e) => new RegExp('^' + e.replace(/[.+^${}()|[\]\\]/g, '\\$&').replace(/\*/g, '.*').replace(/\?/g, '.') + '$')),
)

// inside: path is in dir, not dir itself.
function inside(path: string, dir: string): boolean {
  if (dir === '') return path !== ''
  return path.startsWith(dir.endsWith(sep) ? dir : dir + sep)
}

function skippedBy(path: string): string {
  for (const part of path.split(sep).filter(Boolean)) {
    const i = namePatterns.value.findIndex((r) => r.test(part))
    if (i >= 0) return props.excludes.filter((e) => !isAbs(e) && !e.includes('/') && !e.includes('\\'))[i]
  }
  return ''
}

// state: the closest ticked folder or exclude at or above path decides.
function state(path: string): 'on' | 'off' | 'skipped' {
  if (skippedBy(path)) return 'skipped'
  let best = ''
  let on = false
  for (const p of props.paths) {
    if ((p === path || inside(path, p)) && p.length >= best.length) [best, on] = [p, true]
  }
  for (const e of absExcludes.value) {
    if ((e === path || inside(path, e)) && e.length >= best.length) [best, on] = [e, false]
  }
  return on ? 'on' : 'off'
}

// partial: some of what is inside is not like the folder itself.
function partial(path: string): boolean {
  const st = state(path)
  if (st === 'off') return props.paths.some((p) => inside(p, path))
  if (st === 'on') return absExcludes.value.some((e) => inside(e, path))
  return false
}

function toggle(path: string) {
  if (props.single) {
    emit('update:paths', [path])
    return
  }
  const st = state(path)
  if (st === 'skipped') return
  let paths = [...props.paths]
  let excludes = [...props.excludes]
  if (st === 'on') {
    if (paths.includes(path)) {
      paths = paths.filter((p) => p !== path)
      // Excludes inside it mean nothing any more, unless another ticked
      // folder still holds them.
      excludes = excludes.filter((e) => !isAbs(e) || !inside(e, path) || paths.some((p) => inside(e, p)))
    } else {
      excludes.push(path)
    }
  } else {
    excludes = excludes.filter((e) => e !== path)
    const covered = paths.some((p) => inside(path, p))
    if (!covered) {
      paths = paths.filter((p) => !inside(p, path))
      paths.push(path)
    }
  }
  emit('update:paths', paths.sort())
  emit('update:excludes', excludes)
}

async function load(n: Node) {
  n.loading = true
  n.error = ''
  try {
    const f = await agentFolder(props.machine, n.path)
    for (const d of f.dirs) {
      if (!nodes.has(d.path)) nodes.set(d.path, { name: d.name, path: d.path, open: false, loading: false, error: '' })
    }
    n.children = f.dirs.map((d) => d.path)
    n.more = f.more
    n.error = f.error ?? ''
  } catch (e) {
    if (e instanceof Unauthorized) emit('unauthorized')
    else n.error = (e as Error).message
  } finally {
    n.loading = false
  }
}

async function open(n: Node) {
  n.open = !n.open
  if (n.open && !n.children) await load(n)
}

// ancestors are the folders from the top down to the parent of path.
function ancestors(path: string): string[] {
  const parts = path.split(sep).filter(Boolean)
  const out: string[] = windows ? [] : ['/']
  let cur = windows ? '' : '/'
  for (const part of parts.slice(0, -1)) {
    cur = windows && cur === '' ? part + '\\' : cur.endsWith(sep) ? cur + part : cur + sep + part
    out.push(cur)
  }
  return out
}

const rows = computed(() => {
  const out: { n: Node; depth: number }[] = []
  const walk = (path: string, depth: number) => {
    const n = nodes.get(path)
    if (!n) return
    out.push({ n, depth })
    if (n.open) for (const c of n.children ?? []) walk(c, depth + 1)
  }
  if (windows) for (const c of nodes.get('')?.children ?? []) walk(c, 0)
  else walk('/', 0)
  return out
})

const rootNode = computed(() => nodes.get(top))

onMounted(async () => {
  const root: Node = { name: windows ? 'This PC' : '/', path: top, open: true, loading: false, error: '' }
  nodes.set(top, root)
  await load(nodes.get(top)!)
  // Open the way to what is ticked or skipped now.
  for (const p of [...props.paths, ...absExcludes.value]) {
    for (const a of ancestors(p)) {
      const n = nodes.get(a)
      if (!n) break
      n.open = true
      if (!n.children && !n.loading) await load(n)
    }
  }
})
</script>

<template>
  <div>
    <p v-if="rootNode?.loading && !rootNode.children" class="text-sm text-muted-foreground">Asking {{ machine }} for its folders…</p>
    <p v-else-if="rootNode?.error && !rootNode.children" class="text-sm text-bad">{{ rootNode.error }}</p>
    <ul v-else class="max-h-88 overflow-auto rounded-lg border py-1.5" role="tree" :aria-label="`Folders of ${machine}`">
      <li
        v-for="{ n, depth } in rows"
        :key="n.path"
        role="treeitem"
        :aria-expanded="n.open"
        class="flex flex-wrap items-center gap-x-1.5 py-0.5 pr-2"
        :style="{ paddingLeft: `${0.5 + depth * 1.25}rem` }"
      >
        <Button
          variant="ghost"
          size="icon"
          class="size-7"
          type="button"
          :aria-expanded="n.open"
          :aria-label="`${n.open ? 'Close' : 'Open'} ${n.path}`"
          @click="open(n)"
        >
          <ChevronRight :class="['transition-transform', { 'rotate-90': n.open }]" />
        </Button>
        <label :class="['inline-flex min-w-0 cursor-pointer items-center gap-2', { 'text-muted-foreground': state(n.path) === 'skipped' }]">
          <input
            v-if="single"
            type="radio"
            class="size-4 accent-primary"
            :name="`folder-${machine}`"
            :checked="paths[0] === n.path"
            @change="toggle(n.path)"
          />
          <Checkbox
            v-else
            :model-value="partial(n.path) ? 'indeterminate' : state(n.path) === 'on'"
            :disabled="state(n.path) === 'skipped'"
            @update:model-value="toggle(n.path)"
          />
          <span class="font-mono text-sm break-all">{{ n.name }}</span>
        </label>
        <span v-if="state(n.path) === 'skipped'" class="text-xs text-muted-foreground">skipped: {{ skippedBy(n.path) }}</span>
        <span v-if="n.loading" class="text-xs text-muted-foreground">…</span>
        <span v-else-if="n.error" class="text-xs text-bad">{{ n.error }}</span>
        <span v-else-if="n.open && n.children && !n.children.length" class="text-xs text-muted-foreground">no folders inside</span>
        <span v-else-if="n.open && n.more" class="text-xs text-muted-foreground">only the first 2000 folders shown</span>
      </li>
    </ul>
  </div>
</template>
