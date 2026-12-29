<script setup lang="ts">
import { nextTick, onBeforeUnmount, onMounted, ref, useId } from "vue";

defineProps<{ error?: string }>();

type Field = HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement;
const id = useId();
const hint = ref<HTMLParagraphElement>();
const message = ref("");
let current: Field | null = null;
const listeners = new AbortController();

function describe(field: Field) {
  const state = field.validity;
  const name = field.getAttribute("aria-label") || field.labels?.[0]?.textContent?.trim() || "此项";
  if (state.valueMissing) return field instanceof HTMLSelectElement ? `请选择${name}` : `请输入${name}`;
  if (field instanceof HTMLInputElement) {
    if (state.typeMismatch && field.type === "url") return "请输入完整的网址，例如 https://example.com";
    if (state.patternMismatch) return field.dataset.formatHint || `${name}格式不正确`;
    if (state.rangeUnderflow || state.rangeOverflow) {
      if (field.min && field.max) return `${name}应在 ${field.min} 到 ${field.max} 之间`;
      return state.rangeUnderflow ? `${name}不能小于 ${field.min}` : `${name}不能大于 ${field.max}`;
    }
    if (state.badInput || state.stepMismatch) return field.step && field.step !== "1" ? "请输入有效的数值" : "请输入整数";
  }
  if (!(field instanceof HTMLSelectElement)) {
    if (state.tooShort) return `${name}至少需要 ${field.minLength} 个字符`;
    if (state.tooLong) return `${name}不能超过 ${field.maxLength} 个字符`;
  }
  return `请检查${name}的填写内容`;
}

function clear() {
  current?.removeAttribute("aria-invalid");
  current?.removeAttribute("aria-errormessage");
  current = null;
  message.value = "";
}

function onInvalid(event: Event) {
  // Keep native constraint validation and cancel only its browser-specific UI.
  event.preventDefault();
  const field = event.target as Field;
  if (field.form?.querySelector("input:invalid, select:invalid, textarea:invalid") !== field) return;
  clear();
  current = field;
  const details = field.closest("details");
  if (details) details.open = true;
  field.setAttribute("aria-invalid", "true");
  field.setAttribute("aria-errormessage", id);
  message.value = describe(field);
  void nextTick(() => {
    if (current !== field) return;
    // Expanding advanced options may put the hint below the dialog's scroll area.
    hint.value?.scrollIntoView({ block: "nearest" });
    field.focus();
  });
}

function onEdit() {
  if (!current) return;
  if (!current.isConnected || !current.willValidate || current.validity.valid) clear();
  else message.value = describe(current);
}

onMounted(() => {
  const form = hint.value?.closest("form");
  if (!form) return;
  const { signal } = listeners;
  // invalid does not bubble. A single listener covers dynamic fields and dialogs.
  form.addEventListener("invalid", onInvalid, { capture: true, signal });
  form.addEventListener("input", onEdit, { signal });
  form.addEventListener("change", () => void nextTick(onEdit), { signal });
  form.addEventListener("reset", clear, { signal });
  form.addEventListener("submit", clear, { signal });
});

onBeforeUnmount(() => {
  listeners.abort();
  clear();
});
</script>

<template>
  <p v-show="message || error" :id="id" ref="hint" class="form-error form-validation" role="alert">
    {{ message || error }}
  </p>
</template>
