import { onBeforeUnmount, onMounted } from 'vue'

// useLive keeps a page current. It runs load when the component mounts,
// then again every ms (a number, or a function for a pace that changes,
// such as faster while a job runs) as long as the browser tab is visible:
// a hidden tab asks nothing, and one that comes back runs load at once.
// Runs never overlap: a run asked for during one follows right after it. load handles its own errors, and must leave alone
// what someone is editing: forms keep their own copies of the data.
export function useLive(load: () => unknown, ms: number | (() => number)) {
  let timer: number | undefined
  let running = false
  let again = false
  let stopped = false

  async function run() {
    window.clearTimeout(timer)
    if (stopped || document.hidden) return
    if (running) {
      again = true
      return
    }
    running = true
    try {
      do {
        again = false
        await load()
      } while (again && !stopped)
    } finally {
      running = false
    }
    if (!stopped && !document.hidden) timer = window.setTimeout(run, typeof ms === 'function' ? ms() : ms)
  }

  const visible = () => document.hidden || run()
  onMounted(() => {
    document.addEventListener('visibilitychange', visible)
    run()
  })
  onBeforeUnmount(() => {
    stopped = true
    window.clearTimeout(timer)
    document.removeEventListener('visibilitychange', visible)
  })
  return { now: run }
}
