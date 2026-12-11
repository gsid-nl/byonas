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
    <fieldset class="picker">
      <legend>{{ label }}</legend>
      <div :class="cards ? 'picker__cards' : 'picker__pills'">
        <label
          v-for="o in options"
          :key="o.value"
          :class="['picker__option', { 'picker__option--on': model === o.value, 'picker__option--off': disabled?.[o.value] }]"
          :title="disabled?.[o.value]"
          @mouseenter="hovered = o.value"
          @mouseleave="hovered = null"
        >
          <input v-model="model" type="radio" class="sr-only" :name="name" :value="o.value" :disabled="!!disabled?.[o.value]" />
          <span class="picker__name">{{ o.name }}</span>
          <template v-if="cards">
            <span class="muted small">{{ o.summary }}</span>
            <ul v-if="facts?.[o.value]?.length" class="choice__facts">
              <li v-for="f in facts[o.value]" :key="f">{{ f }}</li>
            </ul>
            <span v-if="disabled?.[o.value]" class="small muted">{{ disabled[o.value] }}</span>
          </template>
        </label>
      </div>
    </fieldset>
    <template #help>
      <p v-if="inForm && topic.intro" class="small">{{ topic.intro }}</p>
      <ChoiceDetail v-if="shown" :choice="shown" :summary="inForm || !cards" />
      <p v-if="topic.note" class="small muted">{{ topic.note }}</p>
      <slot name="help" />
      <div v-if="inForm && others.length" class="help__others">
        <span class="eyebrow">The other options</span>
        <p v-for="o in others" :key="o.value" class="small"><strong>{{ o.name }}</strong>: <span class="muted">{{ o.summary }}</span></p>
      </div>
    </template>
  </HelpSection>
</template>
