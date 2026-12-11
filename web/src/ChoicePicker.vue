<script setup lang="ts">
import { computed } from 'vue'
import type { Choice, Topic } from './choices'
import ChoiceDetail from './ChoiceDetail.vue'

// A setting's options to pick from, with what the picked one is good and
// bad at right under it. Cards carry a summary and facts (numbers for this
// case); pills are for short option names. inherit adds the option '' that
// follows the parent, explained as the value it inherits.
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

const find = (v: string) => props.topic.choices.find((c) => c.value === v || c.value === v.split('-')[0])

const options = computed<Choice[]>(() => {
  const list = props.only ? props.topic.choices.filter((c) => props.only!.includes(c.value)) : props.topic.choices
  if (!props.inherit) return list
  const from = find(props.inherit.value)
  return [{ value: '', name: props.inherit.label, summary: from ? `${from.name}: ${from.summary}` : '', pros: [], cons: [] }, ...list]
})

const shown = computed(() => (model.value === '' && props.inherit ? find(props.inherit.value) : find(model.value)))
</script>

<template>
  <fieldset class="picker">
    <legend>{{ label }}</legend>
    <div :class="cards ? 'picker__cards' : 'picker__pills'">
      <label
        v-for="o in options"
        :key="o.value"
        :class="['picker__option', { 'picker__option--on': model === o.value, 'picker__option--off': disabled?.[o.value] }]"
        :title="disabled?.[o.value]"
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
    <ChoiceDetail v-if="shown" :choice="shown" :summary="!cards" />
    <p v-if="topic.note" class="small muted">{{ topic.note }}</p>
  </fieldset>
</template>
