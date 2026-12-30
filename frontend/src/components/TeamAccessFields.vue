<script setup lang="ts">
import type { TeamInfo } from "../api";
import Icon from "./Icon.vue";

defineProps<{ teams: TeamInfo[]; multiTeam: boolean; busy: boolean }>();
const team = defineModel<string>("team", { required: true });
const passphrase = defineModel<string>({ required: true });
</script>

<template>
  <template v-if="multiTeam">
    <label for="access-team">团队知识库</label>
    <select id="access-team" v-model="team" :disabled="busy">
      <option v-for="t in teams" :key="t.slug" :value="t.slug">{{ t.name }}</option>
    </select>
  </template>
  <label for="access-passphrase">访问口令</label>
  <div class="entry-input">
    <Icon name="key" :size="18" />
    <input
      id="access-passphrase"
      v-model="passphrase"
      type="password"
      autocomplete="off"
      required
      autofocus
      maxlength="256"
      placeholder="输入访问口令"
      :disabled="busy"
    />
  </div>
</template>
