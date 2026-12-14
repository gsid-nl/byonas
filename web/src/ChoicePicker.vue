<script setup lang="ts">
import { computed, inject, ref } from 'vue'
import type { Choice, Topic } from './choices'
import ChoiceDetail from './ChoiceDetail.vue'
import HelpSection from './HelpSection.vue'
import { HELP } from './help'

// A setting's options to pick from. What the picked one is good and bad at
// is its help: beside the form in a HelpForm (hovering an option shows
// that one), else right under it. Cards carry a summary and facts (numbers
// for this case); pills are for short option names. inherit adds the
// option '' that follows the parent, explained as the value it inherits.
const props = defineProps<{
  topic: Topic
  label: string
  name: string
  cards?: boolean
  facts?: Record<string, string[]>
  disabled?: Record<string, string>
  inherit?: { label: string; value: string }
  only?: string[]
}>()
const model = defineModel<string>({ required: true })
const inForm = !!inject(HELP, null)

const find = (v: string) => props.topic.choices.find((c) => c.value === v || c.value === v.split('-')[0])

const options = computed<Choice[]>(() => {
  const list = props.only ? props.topic.choices.filter((c) => props.only!.includes(c.value)) : props.topic.choices
  if (!props.inherit) return list
  const from = find(props.inherit.value)
  return [{ value: '', name: props.inherit.label, summary: from ? `${from.name}: ${from.summary}` : '', pros: [], cons: [] }, ...list]
})

const hovered = ref<string | null>(null)
const valueChoice = (v: string) => (v === '' && props.inherit ? find(props.inherit.value) : find(v))
const shown = computed(() => valueChoice(hovered.value ?? model.value))
const others = computed(() => options.value.filter((o) => o.value !== '' && valueChoice(o.value) !== shown.value))
</script>

<template>
  <HelpSection :title="label">
    <fieldset class="grid gap-2">
      <legend class="mb-2 text-sm font-medium">{{ label }}</legend>
      <div :class="cards ? 'grid grid-cols-[repeat(auto-fill,minmax(min(100%,13rem),1fr))] gap-2' : 'flex flex-wrap gap-1.5'">
        <label
          v-for="o in options"
          :key="o.value"
          :class="[
            'cursor-pointer border transition-colors hover:border-primary/60 has-checked:border-primary has-checked:bg-accent has-focus-visible:ring-3 has-focus-visible:ring-ring/50',
            cards ? 'grid content-start gap-1 rounded-lg p-3' : 'rounded-full px-3 py-1 text-sm font-medium has-checked:text-accent-foreground',
            { 'cursor-not-allowed opacity-55 hover:border-border': disabled?.[o.value] },
          ]"
          :title="disabled?.[o.value]"
          @mouseenter="hovered = o.value"
          @mouseleave="hovered = null"
        >
          <input v-model="model" type="radio" class="sr-only" :name="name" :value="o.value" :disabled="!!disabled?.[o.value]" />
          <span :class="cards ? 'font-semibold' : ''">{{ o.name }}</span>
          <template v-if="cards">
            <span class="text-xs text-muted-foreground">{{ o.summary }}</span>
            <ul v-if="facts?.[o.value]?.length" class="mt-1 grid gap-0.5 text-xs">
              <li v-for="f in facts[o.value]" :key="f">{{ f }}</li>
            </ul>
            <span v-if="disabled?.[o.value]" class="text-xs text-muted-foreground">{{ disabled[o.value] }}</span>
          </template>
        </label>
      </div>
    </fieldset>
    <template #help>
      <p v-if="inForm && topic.intro" class="text-sm">{{ topic.intro }}</p>
      <ChoiceDetail v-if="shown" :choice="shown" :summary="inForm || !cards" />
      <p v-if="topic.note" class="text-sm text-muted-foreground">{{ topic.note }}</p>
      <slot name="help" />
      <div v-if="inForm && others.length" class="grid gap-1.5 border-t pt-2.5">
        <span class="text-xs font-semibold tracking-wider text-muted-foreground uppercase">The other options</span>
        <p v-for="o in others" :key="o.value" class="text-sm"><strong>{{ o.name }}</strong>: <span class="text-muted-foreground">{{ o.summary }}</span></p>
      </div>
    </template>
  </HelpSection>
</template>
