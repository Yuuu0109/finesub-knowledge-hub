<script setup lang="ts">
import { ref } from "vue";
import type { TeamInfo } from "../api";
import FormValidation from "./FormValidation.vue";
import Icon from "./Icon.vue";
import Modal from "./Modal.vue";

defineProps<{ team: TeamInfo | null; teams: TeamInfo[]; busy: boolean; error: string }>();
const emit = defineEmits<{ close: []; clear: []; join: [code: string]; switch: [id: string]; refresh: [] }>();
const code = ref("");
</script>

<template>
  <Modal title="我的团队" :busy="busy" @close="emit('close')">
    <div class="team-head">
      <span class="muted small-text">{{ teams.length ? "已加入的团队" : "还没有加入团队" }}</span>
      <button type="button" class="icon-button" aria-label="刷新团队列表" :disabled="busy" @click="emit('refresh')">
        <Icon name="refresh" :size="16" />
      </button>
    </div>
    <div v-for="item in teams" :key="item.id" class="team-row">
      <strong>{{ item.name }}</strong>
      <span v-if="item.id === team?.id" class="tag current">当前团队</span>
      <button v-else class="button small" :disabled="busy" @click="emit('switch', item.id)">切换</button>
    </div>
    <form class="join-form" autocomplete="off" @submit.prevent="emit('join', code.trim())">
      <label>团队口令
        <input v-model.trim="code" required pattern=".*\S.*" data-format-hint="请输入团队口令"
          maxlength="128" :disabled="busy" autocomplete="off" placeholder="输入团队口令" @input="emit('clear')" />
      </label>
      <FormValidation :error="error" />
      <div class="modal-actions">
        <button type="button" class="button" :disabled="busy" @click="emit('close')">取消</button>
        <button class="button primary" :disabled="busy">加入团队</button>
      </div>
    </form>
  </Modal>
</template>

<style scoped>
.team-head, .team-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}
.team-row { padding: 10px 0; border-top: 1px solid var(--line-1); }
.team-row strong { min-width: 0; overflow-wrap: anywhere; }
.team-row .tag { flex-shrink: 0; }
.join-form { margin-top: 16px; }
</style>
