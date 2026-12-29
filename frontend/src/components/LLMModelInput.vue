<script setup lang="ts">
import { computed, nextTick, ref, useId, watch } from "vue";
import { isCLIProvider, listLLMModels, type LLMModelOption, type LLMModelQuery } from "../desktopLocal";
import Icon from "./Icon.vue";

const props = defineProps<{
  query: LLMModelQuery;
  savedCliPath: string;
  disabled: boolean;
  placeholder: string;
}>();
const model = defineModel<string>({ required: true });
const id = useId();
const input = ref<HTMLInputElement>();
const list = ref<HTMLUListElement>();
const above = ref(false);
const models = ref<LLMModelOption[]>([]);
const loading = ref(false);
const message = ref("");
const refresh = ref(0);
const open = ref(false);
const active = ref(-1);
const filter = ref("");
const options = computed(() => {
  const search = filter.value.trim().toLowerCase();
  if (search) {
    return models.value.filter((m) =>
      m.id.toLowerCase().includes(search) || m.name?.toLowerCase().includes(search),
    );
  }
  return isCLIProvider(props.query.provider)
    ? [{ id: "", name: "默认模型" }, ...models.value]
    : models.value;
});
const expanded = computed(() => open.value && options.value.length > 0 && !props.disabled);

// The API form can be taller than the minimum desktop window.
watch(expanded, (visible, _, onCleanup) => {
  const control = input.value, popup = list.value;
  const body = control?.closest(".modal-body");
  if (!visible || !control || !body || !popup) return;
  const position = () => {
    const field = control.getBoundingClientRect();
    const area = body.getBoundingClientRect();
    const below = area.bottom - field.bottom;
    above.value = below < popup.offsetHeight + 4 && field.top - area.top > below;
  };
  const observer = new ResizeObserver(position);
  observer.observe(body);
  observer.observe(popup);
  position();
  onCleanup(() => observer.disconnect());
}, { flush: "post" });

function close() {
  open.value = false;
  active.value = -1;
  filter.value = "";
}

watch(
  [() => props.query, () => props.savedCliPath, refresh],
  ([query, savedPath, count], [prev, , lastCount], onCleanup) => {
    const manual = count > 0 && count !== lastCount;
    if (!manual) {
      models.value = [];
      close();
    }
    loading.value = false;
    message.value = "";
    if (query.clearApiKey) return;
    // Don't execute a partial executable path while the user is typing it.
    if (!manual && query.cliPath && query.cliPath !== savedPath) {
      message.value = "点击刷新以使用新路径";
      return;
    }
    loading.value = true;
    let stale = false;
    const timer = window.setTimeout(async () => {
      try {
        const result = await listLLMModels(query);
        if (stale) return;
        models.value = result;
        active.value = -1;
        if (!result.length) message.value = "未获取到模型，可手动输入";
      } catch (e) {
        if (!stale) message.value = (e instanceof Error ? e.message : String(e)) + "，可手动输入";
      } finally {
        if (!stale) loading.value = false;
      }
    }, manual || !prev ? 0 : 450);
    onCleanup(() => {
      stale = true;
      window.clearTimeout(timer);
    });
  },
  { immediate: true },
);

function edit(event: Event) {
  filter.value = (event.target as HTMLInputElement).value;
  active.value = -1;
  open.value = true;
}

function choose(option: LLMModelOption) {
  model.value = option.id;
  close();
}

function toggle() {
  if (expanded.value) close();
  else {
    filter.value = "";
    input.value?.focus();
    open.value = true;
  }
}

function keydown(event: KeyboardEvent) {
  if (event.isComposing) return;
  if (event.key === "ArrowDown" || event.key === "ArrowUp") {
    const n = options.value.length;
    if (!n) return;
    event.preventDefault();
    open.value = true;
    active.value = event.key === "ArrowDown" ? (active.value + 1) % n : active.value <= 0 ? n - 1 : active.value - 1;
    void nextTick(() => document.getElementById(`${id}-${active.value}`)?.scrollIntoView({ block: "nearest" }));
  } else if (expanded.value && (event.key === "Escape" || event.key === "Enter")) {
    event.preventDefault();
    if (event.key === "Enter" && active.value >= 0) choose(options.value[active.value]);
    else close();
  }
}
</script>

<template>
  <div class="model-field">
    <div class="model-head">
      <label :for="id">模型名称</label>
      <span class="muted small-text" role="status">
        {{ loading ? "获取中…" : models.length ? `${models.length} 个模型` : "" }}
      </span>
      <button
        type="button"
        class="text-button"
        aria-label="刷新模型列表"
        :disabled="disabled || loading || query.clearApiKey"
        @click="refresh++"
      >
        <Icon name="refresh" :size="14" />刷新
      </button>
    </div>
    <div class="model-control">
      <input
        :id="id"
        ref="input"
        v-model="model"
        role="combobox"
        aria-autocomplete="list"
        :aria-controls="id + '-list'"
        :aria-expanded="expanded"
        :aria-activedescendant="expanded && active >= 0 ? `${id}-${active}` : undefined"
        :disabled="disabled"
        :placeholder="placeholder"
        autocomplete="off"
        spellcheck="false"
        @input="edit"
        @focus="open = true"
        @click="open = true"
        @blur="close"
        @keydown="keydown"
      />
      <button
        v-if="models.length || isCLIProvider(query.provider)"
        type="button"
        class="icon-button"
        tabindex="-1"
        :aria-label="expanded ? '收起模型列表' : '展开模型列表'"
        :disabled="disabled"
        @mousedown.prevent
        @click="toggle"
      >
        <Icon name="chevron" :size="16" />
      </button>
      <ul
        v-show="expanded"
        :id="id + '-list'"
        ref="list"
        :class="{ above }"
        role="listbox"
        aria-label="可选模型"
        @mousedown.prevent
      >
        <li
          v-for="(option, index) in expanded ? options : []"
          :id="`${id}-${index}`"
          :key="option.id"
          role="option"
          :aria-selected="option.id === model"
          :class="{ active: active === index }"
          @click="choose(option)"
        >
          <span>{{ option.id || option.name }}</span>
          <small v-if="option.id && option.name" class="muted">{{ option.name }}</small>
          <Icon v-if="option.id === model" name="check" :size="15" />
        </li>
      </ul>
    </div>
    <small v-if="message" role="status" class="muted">{{ message }}</small>
  </div>
</template>

<style scoped>
.model-field {
  display: grid;
  gap: 8px;
  min-width: 0;
}
.model-head,
li {
  display: flex;
  align-items: center;
  gap: 10px;
}
.model-head label {
  margin-right: auto;
}
.model-control {
  position: relative;
  min-width: 0;
}
input {
  width: 100%;
  padding-right: 38px;
}
.icon-button {
  position: absolute;
  right: 4px;
  top: 50%;
  transform: translateY(-50%) rotate(90deg);
}
ul {
  position: absolute;
  z-index: 2;
  top: calc(100% + 4px);
  width: 100%;
  max-height: min(130px, 28vh);
  overflow-y: auto;
  overscroll-behavior: contain;
  margin: 0;
  padding: 4px;
  border: 1px solid var(--line-2);
  border-radius: var(--r-md);
  background: var(--surface-1);
  box-shadow: var(--shadow-lg);
}
ul.above {
  top: auto;
  bottom: calc(100% + 4px);
}
li {
  padding: 6px 8px;
  font-size: var(--text-sm);
  line-height: 18px;
  border-radius: var(--r-xs);
  overflow-wrap: anywhere;
  cursor: pointer;
}
li:hover,
li.active {
  background: var(--brand-50);
}
li[aria-selected="true"] {
  color: var(--brand-600);
}
li svg {
  margin-left: auto;
}
</style>
