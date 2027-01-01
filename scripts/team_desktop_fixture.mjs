// Loaded only from verify_team_ui.py's temporary local build. Drive the
// actual Vue forms and native fetch plugin without enabling remote debugging.
const $ = (selector) => document.querySelector(selector);
const waitFor = async (check, label) => {
  for (let attempt = 0; attempt < 240; attempt++) {
    const result = check();
    if (result) return result;
    await new Promise(resolve => setTimeout(resolve, 60));
  }
  throw Error(label);
};
function click(label, scope = document) {
  const el = [...scope.querySelectorAll("button")].find(
    b => b.textContent.trim() === label && !b.disabled,
  );
  if (!el) throw Error("Missing button " + label);
  el.click();
}
const navigate = label => click(label, $("#app-navigation"));
async function openReview() {
  navigate("团队知识库");
  await waitFor(() => $('button[aria-label="刷新知识条目"]:enabled'), "library");
  click("改动审核");
}
function upload(contents) {
  const input = $('.contribute input[type="file"]');
  const dt = new DataTransfer();
  dt.items.add(new File([contents], "云岸.md", { type: "text/markdown" }));
  input.files = dt.files;
  input.dispatchEvent(new Event("change", { bubbles: true }));
}
async function checkDesktop({origin, username, password, doc}) {
  await waitFor(() => $(".desktop-connected .topbar"), "home");
  click("登录");
  const login = await waitFor(() => $(".account-login"), "login");
  if (!$(".desktop-connected") || localStorage.getItem("finesub-review.server") ||
      $(".desktop-bar .server-switch, .entry-server") || document.body.innerHTML.includes(new URL(origin).host))
    throw Error("Expected a clean desktop profile with the default address hidden");
  for (const [selector, value] of [['input[placeholder="输入账号"]', username], ['input[type="password"]', password]]) {
    const input = login.querySelector(selector);
    input.value = value;
    input.dispatchEvent(new Event("input", { bubbles: true }));
  }
  await Promise.resolve();
  click("登录", login);
  await waitFor(() => $(".server-status"), "connected");
  await openReview();
  await waitFor(() => $(".sheet h2")?.textContent === "海松", "card");
  if (!crypto?.subtle || document.documentElement.scrollWidth > innerWidth)
    throw Error("WebCrypto or layout");
  document.body.dispatchEvent(new KeyboardEvent("keydown", { key: "1", bubbles: true }));
  await waitFor(() => $(".pace span")?.textContent.includes("已答 1") && $(".pace button:enabled"), "answer");
  document.body.dispatchEvent(new KeyboardEvent("keydown", { key: "z", bubbles: true }));
  await waitFor(() => $(".pace span")?.textContent.includes("已答 0"), "undo");
  navigate("整理与合并");
  await waitFor(() => $(".contribute select")?.value, "base");
  upload(doc);
  await Promise.resolve();
  click("预览差异");
  await waitFor(() => $(".contribute [role=status]")?.textContent.includes("没有新变化"), "deduplication");
  click("调整提交");
  await Promise.resolve();
  upload(doc.replace("晴", "雨"));
  await Promise.resolve();
  click("预览差异");
  await waitFor(() => $(".contribute article")?.textContent.includes("雨"), "delta");
  click("提交审核 · 1");
  await waitFor(() => $(".contribute h2")?.textContent.includes("已提交 1"), "submit");
  navigate("共享与同步");
  await waitFor(() => $(".team-version a")?.textContent.includes("校验并下载独立包"), "release");
  // Last request is issued only after verifying that the release link rendered.
  await openReview();
}
