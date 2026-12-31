<script setup lang="ts">
defineProps<{ compact?: boolean }>();
</script>

<template>
  <span class="brand">
    <img class="brand-art" src="/favicon.png" alt="" width="44" height="44" />
    <span>FineSub<small v-if="!compact">知识库中心</small></span>
  </span>
</template>
