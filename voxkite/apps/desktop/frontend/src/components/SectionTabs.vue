<script setup lang="ts" generic="Key extends string">
const props = defineProps<{
  prefix: string
  label: string
  items: ReadonlyArray<{ id: Key; label: string; notice?: string }>
  active: Key
}>()
const emit = defineEmits<{ choose: [key: Key] }>()

function navigate(event: KeyboardEvent, index: number) {
  const count = props.items.length
  let next: number
  switch (event.key) {
    case 'ArrowRight': next = (index + 1) % count; break
    case 'ArrowLeft': next = (index + count - 1) % count; break
    case 'Home': next = 0; break
    case 'End': next = count - 1; break
    default: return
  }
  event.preventDefault()
  const row = event.currentTarget as HTMLElement
  row.parentElement?.querySelectorAll<HTMLButtonElement>('[role="tab"]')[next]?.focus()
  emit('choose', props.items[next].id)
}
</script>

<template>
  <div role="tablist" :aria-label="label" class="flex flex-wrap gap-x-5 border-b border-[var(--line)]">
    <button v-for="(item, index) in items" :key="item.id" type="button" role="tab"
      :id="prefix + '-' + item.id" :data-testid="prefix + '-' + item.id"
      :aria-selected="active === item.id" :aria-controls="prefix + '-panel'"
      :tabindex="active === item.id ? 0 : -1"
      class="-mb-px inline-flex cursor-pointer items-center gap-1.5 border-b-2 py-2 text-sm font-medium"
      :class="active === item.id
        ? 'border-[var(--accent)] text-[var(--accent)] font-semibold'
        : 'border-transparent text-[var(--muted)] hover:text-[var(--ink)]'"
      @click="emit('choose', item.id)" @keydown="navigate($event, index)">
      {{ item.label }}
      <span v-if="item.notice" class="rounded-full bg-[var(--warn-light)] px-1.5 text-xs text-[var(--warn)]">{{ item.notice }}</span>
    </button>
  </div>
</template>
