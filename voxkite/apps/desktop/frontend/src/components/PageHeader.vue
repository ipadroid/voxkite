<script setup lang="ts">
defineProps<{
  title: string
  subtitle?: string
}>()
</script>

<template>
  <header class="window-drag mb-5 flex flex-wrap items-start justify-between gap-4">
    <div>
      <h1 class="text-2xl font-bold leading-tight tracking-tight text-[var(--ink)]">
        {{ title }}
      </h1>
      <p v-if="subtitle" class="mt-1 v-text-aux text-[var(--muted)]">
        {{ subtitle }}
      </p>
    </div>
    <div class="window-controls flex flex-wrap items-center gap-2">
      <slot name="actions" />
    </div>
  </header>
</template>
