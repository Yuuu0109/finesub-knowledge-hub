import { createApp } from "vue";
import "./style.css";
import "./controls.css";
import "./workflow.css";
import "./shell.css";
import { isMyGo } from "mygo-runtime";

const root = document.getElementById("app")!;
if (isMyGo()) {
  import("./DesktopRoot.vue").then(({ default: DesktopRoot }) => {
    createApp(DesktopRoot).mount(root);
  }).catch(() => {
    root.setAttribute("role", "alert");
    root.textContent = "页面资源加载失败，请按 Ctrl+F5 刷新后重试。";
  });
} else {
  root.textContent = "请使用 FineSub Knowledge Hub 桌面客户端。";
}
