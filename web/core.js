export const $ = (s, root = document) => root.querySelector(s);
export const product = $('meta[name="application-name"]').content;
export const esc = (s) =>
  String(s ?? "").replace(
    /[&<>"']/g,
    (c) =>
      ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[
        c
      ],
  );
export const icon = (name, size = 18) =>
  `<svg width="${size}" height="${size}" class="icon" aria-hidden="true"><use href="/icons.svg#${name}"/></svg>`;
export const pages = {
  settings: ["系统设置", "Settings2", "", "安全策略、运行版本与记录保留期"],
  registries: [
    "镜像仓库",
    "Container",
    "仓库",
    "登记受信任的镜像来源，单独管理私库凭据和启用权限",
  ],
  snapshots: [
    "实例快照",
    "Layers",
    "",
    "按实例编号追踪停机快照、卷备份与历史版本",
  ],
  backups: [
    "管理备份",
    "Database",
    "",
    "加密保存管理数据。恢复副本默认禁止旧凭据再次使用。",
  ],
  home: ["运行概览", "LayoutDashboard", "", "实时查看节点、实例与网关运行情况"],
  instances: ["实例管理", "Box", "实例", "管理独立容器、上游身份和运行状态"],
  templates: [
    "模板中心",
    "Layers",
    "模板",
    "内置 CLIProxyAPI 和自定义 Docker 镜像",
  ],
  nodes: ["节点管理", "Server", "节点", "注册 Docker 主机，跟踪资源和连接状态"],
  proxies: [
    "出口代理",
    "Globe",
    "代理",
    "为实例核验并分配独立的 SOCKS5 或 HTTP 出口",
  ],
  groups: [
    "实例分组",
    "UsersRound",
    "分组",
    "按服务商组织允许共同处理请求的实例",
  ],
  keys: ["调用密钥", "KeyRound", "密钥", "管理固定实例和分组的访问范围"],
  calls: ["调用记录", "Activity", "", "排查请求归属、延迟和错误"],
  tasks: ["操作任务", "ListChecks", "", "跟踪部署、试运行和检测结果"],
  audit: ["审计日志", "ScrollText", "", "追踪后台变更和自动隔离事件"],
};
export const labels = {
  uncertain: "待核对",
  online: "在线",
  ready: "可调用",
  pending: "待批准",
  invited: "待登记",
  archived: "已归档",
  active: "已启用",
  running: "运行中",
  created: "待部署",
  stopped: "已停止",
  working: "执行中",
  ok: "成功",
  error: "失败",
  isolated: "已隔离",
  locked: "暂停新增",
  paused: "已暂停",
  maintenance: "维护中",
  retired: "已退役",
  approved: "已核验",
  tested: "待确认",
  published: "已发布",
  denied: "已拒绝",
  unchecked: "待检测",
  draft: "草稿",
  disabled: "已停用",
  revoked: "已撤销",
  expired: "已过期",
  offline: "离线",
};
export const state = {
  page: "home",
  q: "",
  status: "",
  size: 20,
  number: 1,
  session: {},
  items: new Map(),
  stats: {},
  hours: 24,
};
export const time = (t) =>
  !t
    ? "—"
    : new Date(t).toLocaleString("zh-CN", {
        month: "2-digit",
        day: "2-digit",
        hour: "2-digit",
        minute: "2-digit",
        second: "2-digit",
        hour12: false,
        timeZone: "Asia/Shanghai",
      });
export const age = (t) =>
  !t
    ? "—"
    : Date.now() - t < 60000
      ? "刚刚"
      : Date.now() - t < 3600000
        ? Math.floor((Date.now() - t) / 60000) + " 分钟前"
        : time(t);
export function status(i) {
  let s = i.Status;
  if (i.Kind === "nodes" && i.Note.startsWith("离线")) s = "offline";
  if (
    i.Kind === "keys" &&
    i.Expires &&
    i.Expires < Date.now() &&
    i.Status === "active"
  )
    s = "expired";
  if (i.Status === "ready" && i.Note.includes("不可用")) s = "isolated";
  let color = [
    "online",
    "ready",
    "ok",
    "active",
    "approved",
    "published",
  ].includes(s)
    ? "good"
    : [
          "paused",
          "maintenance",
          "working",
          "pending",
          "tested",
          "locked",
        ].includes(s)
      ? "warn"
      : ["offline", "isolated", "error", "denied", "revoked"].includes(s)
        ? "red"
        : ["running", "created", "draft", "invited"].includes(s)
          ? "blue"
          : "muted";
  return `<span class="pill ${color}"><i></i>${labels[s] || esc(s)}</span>`;
}
export async function api(uri, body, passive = false) {
  const res = await fetch(
    uri,
    body === undefined
      ? passive
        ? { headers: { "X-SlotDock-Poll": "1" } }
        : {}
      : {
          method: "POST",
          headers: { "Content-Type": "application/json", "X-SlotDock": "1" },
          body: JSON.stringify(body),
        },
  );
  const data = await res.json();
  if (res.status === 401 && !uri.endsWith("session")) location.reload();
  if (!res.ok) throw Error(data.error?.message || "请求失败");
  return data;
}
export const list = (
  kind,
  page = 1,
  pageSize = 20,
  q = "",
  status = "",
  extra = {},
  passive = false,
) =>
  api(
    "/console/list/" +
      kind +
      "?" +
      new URLSearchParams({ page, pageSize, q, status, ...extra }),
    undefined,
    passive,
  );
export const change = (
  Action,
  Item = {},
  Secret = {},
  RequestID = crypto.randomUUID(),
) => api("/console/change", { Action, Item, Secret, RequestID });
export function toast(msg) {
  const n = $("#notice");
  n.textContent = msg;
  n.classList.add("show");
  clearTimeout(n.timer);
  n.timer = setTimeout(() => n.classList.remove("show"), 3500);
}
export function dialog(
  title,
  body,
  confirm = "",
  onSubmit = null,
  wide = false,
) {
  const d = $("#dialog");
  d.className = wide ? "wide" : "";
  d.innerHTML = `<form id="dlgform"><div class="dhead"><h2>${esc(title)}</h2><button class="bare" type="button" data-close aria-label="关闭">${icon("X")}</button></div><div class="dbody">${body}<div class="form-error" role="alert"></div></div><div class="dfoot"><button type="button" data-close>${confirm ? "取消" : "关闭"}</button>${confirm ? `<button type="submit" class="primary">${esc(confirm)}</button>` : ""}</div></form>`;
  if (!d.open) d.showModal();
  const form = $("form", d);
  form.onsubmit = async (e) => {
    e.preventDefault();
    if (!onSubmit) return d.close();
    const btn = $("button[type=submit]", form);
    btn.disabled = true;
    try {
      await onSubmit(Object.fromEntries(new FormData(form)), form);
    } catch (e) {
      $(".form-error", form).textContent = e.message;
      $(".form-error", form).scrollIntoView({ block: "nearest" });
    } finally {
      btn.disabled = false;
    }
  };
  return form;
}
export function logo(i) {
  const prov = i.Provider || "";
  const a =
    prov === "claude"
      ? ["✳", "orange"]
      : prov === "gemini"
        ? ["✦", "indigo"]
        : prov === "codex"
          ? [icon("SquareTerminal", 19), "dark"]
          : i.Kind === "nodes"
            ? [icon("Server", 18), ""]
            : i.Kind === "proxies"
              ? [icon("Globe", 18), "indigo"]
              : [icon(pages[i.Kind]?.[1] || "Box", 18), ""];
  return `<span class="avatar ${a[1]}">${a[0]}</span>`;
}
export const split = (s) =>
  (s || "")
    .split(/[,，\n]/)
    .map((s) => s.trim())
    .filter(Boolean);
export function showToken(key, token) {
  dialog(
    key ? "保存调用密钥" : "登记节点",
    `<p>${key ? "密钥只显示这一次。请立即保存，丢失后需要重新生成。" : "在目标主机启动节点服务时，通过 SLOTDOCK_JOIN 环境变量提供下方登记凭据。10 分钟内有效，仅可用一次。"}</p><div class="snippet">${esc(token)}</div><button type="button" data-copy="${esc(token)}">${icon("Copy", 15)} 复制凭据</button><p>${key ? "统一调用地址" : "管理中心地址"}</p><div class="snippet">${esc(location.origin)}${key ? "/v1" : ""}</div>${key ? "" : "<p>远程节点须连接 HTTPS 地址。请核对节点服务打印的指纹再批准。</p>"}`,
  );
}
