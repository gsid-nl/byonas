import type { InjectionKey, Ref } from 'vue'

// A form with its explanation beside it (HelpForm) and the parts of it
// that explain themselves there (HelpSection, ChoicePicker).
export interface HelpContext {
  active: Ref<number | null> // the section whose help shows
  target: Ref<HTMLElement | null> // the panel it shows in
  narrow: Ref<boolean> // no room beside the form: help opens under its section
}

export const HELP: InjectionKey<HelpContext> = Symbol('help')
