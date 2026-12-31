// once(fn) runs fn unless its previous call is still going, so that a double
// click sends one request. .busy tells the template to disable the button.
import { ref } from 'vue'

export function once(fn) {
  const busy = ref(false)
  const run = async (...args) => {
    if (busy.value) return undefined
    busy.value = true
    try {
      return await fn(...args)
    } finally {
      busy.value = false
    }
  }
  run.busy = busy
  return run
}
