<script setup lang="ts">
const { subtitle = "知识库中心" } = defineProps<{ subtitle?: string }>();
</script>

<template>
  <span class="brand">
    <img class="brand-art" src="/favicon.png?v=7532427f" alt="" width="44" height="44" />
    <span>FineSub<small v-if="subtitle">{{ subtitle }}</small></span>
  </span>
</template>
