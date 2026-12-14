<script setup lang="ts">
import { computed } from 'vue'
import type { SmartDetails } from './api'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'

// The rest of what a disk reports about itself: what it is, how it was
// used, and the counters that rise before it fails, each with what it
// means. Then the full attribute table, for those who want it.

const props = defineProps<{ details: SmartDetails; powerOnHours?: number; nvme: boolean }>()

interface Fact {
  label: string
  value: string
  level?: 'warn' | 'bad'
  hint?: string
}

const num = (n: number) => n.toLocaleString('en')
// Makers rate and count writes in decimal units.
function decimal(n: number): string {
  const units = ['B', 'kB', 'MB', 'GB', 'TB', 'PB']
  let i = 0
  while (n >= 1000 && i < units.length - 1) {
    n /= 1000
    i++
  }
  return `${n.toFixed(i === 0 || n >= 100 ? 0 : 1)} ${units[i]}`
}

const facts = computed<Fact[]>(() => {
  const d = props.details
  const f: Fact[] = []
  const add = (label: string, v: number | undefined, show: (v: number) => Omit<Fact, 'label' | 'value'>, value = num) => {
    if (v !== undefined && v !== null) f.push({ label, value: value(v), ...show(v) })
  }
  if (d.ssd) f.push({ label: 'Kind', value: 'SSD' })
  else if (d.rpm) f.push({ label: 'Kind', value: `Hard disk, ${num(d.rpm)} rpm` })
  if (d.form_factor) f.push({ label: 'Form factor', value: d.form_factor })
  if (d.interface) f.push({ label: 'Connected as', value: d.interface })
  if (d.logical_sector) {
    const p = d.physical_sector && d.physical_sector !== d.logical_sector ? `, ${d.physical_sector} physical` : ''
    f.push({ label: 'Sectors', value: `${d.logical_sector} bytes${p}` })
  }
  if (d.firmware) f.push({ label: 'Firmware', value: d.firmware })
  if (props.powerOnHours !== undefined) {
    f.push({ label: 'Powered on', value: `${num(props.powerOnHours)} hours`, hint: `${(props.powerOnHours / 8760).toFixed(1)} years of running.` })
  }
  add('Switched on', d.power_cycles, () => ({ hint: 'Times the disk got power.' }))
  add('Spin-ups', d.start_stops, () => ({ hint: 'Times the platters started spinning, waking from sleep included.' }))
  add('Head parkings', d.load_cycles, (v) => ({
    level: v > 300000 ? 'warn' : undefined,
    hint: 'NAS disks are made for 300,000 to 600,000. A count that races up means the disk parks its heads after a few seconds idle.',
  }))
  add('Reallocated sectors', d.reallocated, (v) => ({
    level: v > 0 ? 'warn' : undefined,
    hint: 'Bad spots the disk swapped for spares. A few can stay put for years; a number that keeps rising means: replace the disk.',
  }))
  add('Pending sectors', d.pending, (v) => ({
    level: v > 0 ? 'warn' : undefined,
    hint: 'Spots the disk could not read. A scrub lets ZFS write them again from its redundancy, after which the disk repairs or swaps them.',
  }))
  add('Unrepairable sectors', d.uncorrectable, (v) => ({
    level: v > 0 ? 'warn' : undefined,
    hint: 'Spots that could not be read or repaired, not even in the disk\'s own offline scan.',
  }))
  add('Cable errors', d.crc_errors, (v) => ({
    level: v > 0 ? 'warn' : undefined,
    hint: 'Errors between the disk and the controller, not on the disk: if the number rises, reseat or replace the cable.',
  }))
  add('Error log', d.error_log, (v) =>
    props.nvme
      ? { hint: 'Entries in the controller\'s error log. Mostly harmless: commands the SSD turned down.' }
      : { level: v > 0 ? 'warn' : undefined, hint: 'Errors the disk logged; smartctl -x shows them. Old entries with nothing new are no cause for alarm.' },
  )
  add('Written', d.written, () => ({ hint: d.ssd ? 'Over its whole life. SSDs are rated for an amount written (TBW): see the datasheet.' : 'Over its whole life.' }), decimal)
  add('Read', d.read_bytes, () => ({}), decimal)
  add('Wear', d.percent_used, (v) => ({
    level: v >= 100 ? 'bad' : v >= 80 ? 'warn' : undefined,
    hint: 'Of the writes the maker rates it for. Past 100% it often keeps working, but outside what it was made for.',
  }), (v) => `${v}%`)
  if (d.available_spare !== undefined && d.spare_threshold !== undefined && (d.available_spare > 0 || d.spare_threshold > 0)) {
    f.push({
      label: 'Spare blocks',
      value: `${d.available_spare}%`,
      level: d.available_spare < d.spare_threshold ? 'bad' : undefined,
      hint: `Reserve for worn-out blocks; below ${d.spare_threshold}% the SSD warns.`,
    })
  }
  add('Power cuts', d.unsafe_shutdowns, () => ({ hint: 'Times power went before the SSD was told. A UPS prevents them.' }))
  add('Media errors', d.media_errors, (v) => ({ level: v > 0 ? 'warn' : undefined, hint: 'Data the SSD could not read back.' }))
  return f
})
</script>

<template>
  <div class="grid gap-4">
    <dl class="grid grid-cols-[repeat(auto-fill,minmax(min(100%,12rem),1fr))] gap-3">
      <div v-for="x in facts" :key="x.label" class="rounded-lg border px-3 py-2">
        <dt class="text-xs text-muted-foreground">{{ x.label }}</dt>
        <dd :class="['font-semibold tabular-nums', { 'text-bad': x.level === 'bad', 'text-warn': x.level === 'warn' }]">{{ x.value }}</dd>
        <dd v-if="x.hint" class="text-xs text-muted-foreground">{{ x.hint }}</dd>
      </div>
    </dl>
    <details v-if="details.attributes?.length" class="grid gap-2">
      <summary class="cursor-pointer text-sm font-medium">All {{ details.attributes.length }} SMART attributes</summary>
      <p class="mt-2 text-sm text-muted-foreground">
        Value, worst and threshold are the maker's scale, higher is better: the disk counts as failing when the value drops to its threshold. Pre-fail
        attributes predict a failure, the others wear with age. The raw number is the actual count.
      </p>
      <div class="mt-2 overflow-hidden rounded-lg border">
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead class="w-16">ID</TableHead>
              <TableHead>Attribute</TableHead>
              <TableHead class="w-20 text-right">Value</TableHead>
              <TableHead class="w-20 text-right max-sm:hidden">Worst</TableHead>
              <TableHead class="w-24 text-right max-sm:hidden">Threshold</TableHead>
              <TableHead class="w-40">Raw</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            <TableRow v-for="a in details.attributes" :key="a.id">
              <TableCell class="font-mono">{{ a.id }}</TableCell>
              <TableCell>
                {{ a.name.replace(/_/g, ' ') }}
                <span v-if="a.prefailure" class="text-xs text-muted-foreground">pre-fail</span>
                <span v-if="a.failed" class="text-xs text-bad">failed {{ a.failed }}</span>
              </TableCell>
              <TableCell class="text-right tabular-nums">{{ a.value }}</TableCell>
              <TableCell class="text-right tabular-nums max-sm:hidden">{{ a.worst }}</TableCell>
              <TableCell class="text-right tabular-nums max-sm:hidden">{{ a.thresh }}</TableCell>
              <TableCell class="font-mono break-all">{{ a.raw }}</TableCell>
            </TableRow>
          </TableBody>
        </Table>
      </div>
    </details>
  </div>
</template>
