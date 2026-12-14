<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'

// A small chart of values over time: one series as a line with a light
// wash under it, or several stacked as bands. A crosshair with a tooltip
// follows the pointer (and the arrow keys once focused); the current value
// sits at the line's end. Colors come from --series-N, validated for both
// themes.

export interface Series {
  name: string
  color: string // a CSS color, such as var(--series-1)
  values: (number | null)[]
}

const props = withDefaults(
  defineProps<{
    label: string
    times: number[] // unix seconds, one per value
    series: Series[]
    format: (v: number) => string
    max?: number // the top of the scale; else rounded up from the data
    stacked?: boolean
    height?: number
    legend?: boolean // when nothing beside the chart names the series
  }>(),
  { max: undefined, stacked: false, height: 120, legend: false },
)

const box = ref<HTMLElement | null>(null)
const width = ref(480)
let observer: ResizeObserver | undefined
onMounted(() => {
  observer = new ResizeObserver(([e]) => (width.value = Math.max(200, e.contentRect.width)))
  observer.observe(box.value!)
})
onBeforeUnmount(() => observer?.disconnect())

const single = computed(() => props.series.length === 1 && !props.stacked)
const M = computed(() => ({ top: 8, right: single.value ? 64 : 12, bottom: 22, left: 52 }))
const n = computed(() => props.times.length)

// Stacked bands: each series on top of the ones before it.
const tops = computed(() => {
  if (!props.stacked) return props.series.map((s) => s.values)
  const acc = new Array<number>(n.value).fill(0)
  return props.series.map((s) => s.values.map((v, i) => (acc[i] += v ?? 0)))
})

function nice(v: number): number {
  if (v <= 0) return 1
  const mag = 10 ** Math.floor(Math.log10(v))
  const f = v / mag
  return (f <= 1 ? 1 : f <= 2 ? 2 : f <= 5 ? 5 : 10) * mag
}

const top = computed(() => {
  if (props.max !== undefined) return props.max
  let m = 0
  for (const vals of tops.value) for (const v of vals) if (v != null && v > m) m = v
  return nice(m * 1.1)
})

const t0 = computed(() => props.times[0] ?? 0)
const t1 = computed(() => props.times[n.value - 1] ?? 1)
const x = (i: number) => {
  const span = Math.max(1, t1.value - t0.value)
  return M.value.left + ((props.times[i] - t0.value) / span) * (width.value - M.value.left - M.value.right)
}
const y = (v: number) => M.value.top + props.height * (1 - Math.min(v, top.value) / top.value)
const base = computed(() => M.value.top + props.height)

// Runs of points without gaps (null), as index lists.
function runs(vals: (number | null)[]): number[][] {
  const out: number[][] = []
  let cur: number[] = []
  vals.forEach((v, i) => {
    if (v == null) {
      if (cur.length) out.push(cur)
      cur = []
    } else cur.push(i)
  })
  if (cur.length) out.push(cur)
  return out
}

const pt = (i: number, v: number) => `${x(i).toFixed(1)},${y(v).toFixed(1)}`

const paths = computed(() =>
  props.series.map((s, k) => {
    const upper = tops.value[k]
    const lower = props.stacked && k > 0 ? tops.value[k - 1] : null
    let line = ''
    let area = ''
    for (const r of runs(upper)) {
      line += r.map((i, j) => `${j ? 'L' : 'M'}${pt(i, upper[i]!)}`).join('')
      const back = lower ? [...r].reverse().map((i) => `L${pt(i, lower[i] ?? 0)}`).join('') : `L${x(r[r.length - 1]).toFixed(1)},${base.value}L${x(r[0]).toFixed(1)},${base.value}`
      area += r.map((i, j) => `${j ? 'L' : 'M'}${pt(i, upper[i]!)}`).join('') + back + 'Z'
    }
    return { name: s.name, color: s.color, line, area }
  }),
)

const ticks = computed(() => [0, top.value / 2, top.value])

const clock = (t: number) => new Date(t * 1000).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
const xLabels = computed(() => {
  if (n.value < 2) return []
  const mid = Math.floor((n.value - 1) / 2)
  return [
    { i: 0, text: clock(props.times[0]), anchor: 'start' },
    { i: mid, text: clock(props.times[mid]), anchor: 'middle' },
    { i: n.value - 1, text: clock(props.times[n.value - 1]), anchor: 'end' },
  ]
})

// The last known value of a single series, at its end.
const end = computed(() => {
  if (!single.value) return null
  const vals = props.series[0].values
  for (let i = vals.length - 1; i >= 0; i--) if (vals[i] != null) return { i, v: vals[i]! }
  return null
})

// The crosshair: the point under the pointer, or picked with the keys.
const at = ref<number | null>(null)
function nearest(px: number): number {
  let best = 0
  let dist = Infinity
  for (let i = 0; i < n.value; i++) {
    const d = Math.abs(x(i) - px)
    if (d < dist) [best, dist] = [i, d]
  }
  return best
}
function move(e: PointerEvent) {
  const r = box.value!.getBoundingClientRect()
  at.value = n.value ? nearest(e.clientX - r.left) : null
}
function key(e: KeyboardEvent) {
  if (!n.value) return
  const step = e.shiftKey ? 12 : 1
  if (e.key === 'ArrowLeft') at.value = Math.max(0, (at.value ?? n.value - 1) - step)
  else if (e.key === 'ArrowRight') at.value = Math.min(n.value - 1, (at.value ?? n.value - 1) + step)
  else if (e.key === 'Home') at.value = 0
  else if (e.key === 'End') at.value = n.value - 1
  else if (e.key === 'Escape') at.value = null
  else return
  e.preventDefault()
}
const tip = computed(() => {
  if (at.value == null) return null
  const i = at.value
  const left = x(i)
  return {
    left,
    flip: left > width.value / 2,
    time: new Date(props.times[i] * 1000).toLocaleString([], { hour: '2-digit', minute: '2-digit', second: '2-digit' }),
    rows: [...props.series].reverse().map((s) => ({ name: s.name, color: s.color, value: s.values[i] == null ? '–' : props.format(s.values[i]!) })),
  }
})

const summary = computed(() => {
  const last = props.series.map((s) => {
    const v = [...s.values].reverse().find((q) => q != null)
    return `${s.name} ${v == null ? 'unknown' : props.format(v)}`
  })
  return `${props.label}, now: ${last.join(', ')}`
})
</script>

<template>
  <figure ref="box" class="m-0 min-w-0">
    <figcaption class="mb-1 flex items-center justify-between gap-4">
      <span class="text-sm text-muted-foreground">{{ label }}</span>
    </figcaption>
    <ul v-if="legend && series.length > 1" class="mb-1 flex flex-wrap gap-x-4 gap-y-1 text-xs text-muted-foreground">
      <li v-for="s in series" :key="s.name" class="flex items-center gap-1.5"><span class="h-0.5 w-3 rounded-full" :style="{ background: s.color }" />{{ s.name }}</li>
    </ul>
    <p v-if="n < 2" class="text-sm text-muted-foreground">Collecting: the history starts when byonasd starts, and fills as it runs.</p>
    <div
      v-else
      class="relative rounded-sm outline-offset-2 focus-visible:outline-2 focus-visible:outline-ring"
      tabindex="0"
      :aria-label="`${summary}. Arrow keys move through time.`"
      @pointermove="move"
      @pointerleave="at = null"
      @blur="at = null"
      @keydown="key"
    >
      <svg :width="width" :height="height + M.top + M.bottom" class="block overflow-visible" role="img" :aria-label="summary">
        <g class="stroke-border [shape-rendering:crispEdges]">
          <line v-for="t in ticks" :key="t" :x1="M.left" :x2="width - M.right" :y1="y(t)" :y2="y(t)" />
        </g>
        <g class="fill-muted-foreground text-[0.72rem] tabular-nums">
          <text v-for="t in ticks" :key="t" :x="M.left - 8" :y="y(t)" text-anchor="end" dominant-baseline="middle">{{ format(t) }}</text>
          <text v-for="l in xLabels" :key="l.i" :x="x(l.i)" :y="base + 16" :text-anchor="l.anchor">{{ l.text }}</text>
        </g>
        <g v-for="p in paths" :key="p.name">
          <path :d="p.area" :fill="p.color" :fill-opacity="stacked ? 0.16 : 0.1" stroke="none" />
          <path :d="p.line" fill="none" :stroke="p.color" stroke-width="2" stroke-linejoin="round" stroke-linecap="round" />
        </g>
        <g v-if="end">
          <circle :cx="x(end.i)" :cy="y(end.v)" r="4" :fill="series[0].color" class="stroke-card stroke-2" />
          <text :x="x(end.i) + 10" :y="y(end.v)" dominant-baseline="middle" class="fill-foreground text-[0.72rem] font-semibold tabular-nums">{{
            format(end.v)
          }}</text>
        </g>
        <line v-if="tip" class="stroke-muted-foreground/50 [shape-rendering:crispEdges]" :x1="tip.left" :x2="tip.left" :y1="M.top" :y2="base" />
      </svg>
      <div
        v-if="tip"
        :class="[
          'pointer-events-none absolute top-0 z-10 ml-3 min-w-36 rounded-md border bg-popover px-2.5 py-1.5 text-xs text-popover-foreground shadow-md',
          { '-translate-x-[calc(100%+24px)]': tip.flip },
        ]"
        :style="{ left: `${tip.left}px` }"
      >
        <div class="text-muted-foreground">{{ tip.time }}</div>
        <div v-for="r in tip.rows" :key="r.name" class="flex items-center gap-1.5 whitespace-nowrap tabular-nums">
          <span class="h-0.5 w-3 rounded-full" :style="{ background: r.color }" />
          <strong>{{ r.value }}</strong>
          <span class="text-muted-foreground">{{ r.name }}</span>
        </div>
      </div>
    </div>
  </figure>
</template>
