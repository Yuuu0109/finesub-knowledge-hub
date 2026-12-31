<script lang="ts">
import {
  ArrowRight,
  ArrowRightLeft,
  Bell,
  BookOpen,
  Check,
  ChevronLeft,
  ChevronRight,
  Clock,
  Copy,
  Download,
  Ellipsis,
  FileText,
  FolderOpen,
  KeyRound,
  Link,
  LogOut,
  Menu,
  Merge,
  MessageSquareText,
  Minus,
  Monitor,
  PanelLeftClose,
  PanelLeftOpen,
  Pencil,
  Plus,
  RotateCw,
  Search,
  ShieldCheck,
  SlidersHorizontal,
  Square,
  Upload,
  Users,
  X,
} from "@lucide/vue";

const icons = {
  more: Ellipsis,
  collapse: PanelLeftClose,
  expand: PanelLeftOpen,
  local: Monitor,
  book: BookOpen,
  merge: Merge,
  download: Download,
  settings: SlidersHorizontal,
  menu: Menu,
  search: Search,
  bell: Bell,
  users: Users,
  key: KeyRound,
  link: Link,
  logout: LogOut,
  back: ChevronLeft,
  swap: ArrowRightLeft,
  upload: Upload,
  refresh: RotateCw,
  plus: Plus,
  edit: Pencil,
  file: FileText,
  folder: FolderOpen,
  clock: Clock,
  message: MessageSquareText,
  shield: ShieldCheck,
  check: Check,
  close: X,
  arrow: ArrowRight,
  chevron: ChevronRight,
  minimize: Minus,
  maximize: Square,
  restore: Copy,
};
</script>

<script setup lang="ts">
defineProps<{ name: keyof typeof icons; size?: number }>();
</script>

<template>
  <component
    :is="icons[name] ?? FileText"
    :size="size ?? 20"
    :stroke-width="1.7"
    aria-hidden="true"
  />
</template>
