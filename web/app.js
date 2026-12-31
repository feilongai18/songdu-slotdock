import {
  $,
  product,
  esc,
  icon,
  pages,
  labels,
  state as S,
  time,
  age,
  status,
  api,
  list,
  dialog,
  toast,
  logo,
} from "./core.js";
import { create, details, act, manual, testAPI } from "./forms.js";
const [publisher, ...productWords] = product.split(" ");
const brand = `<div class="brand"><img alt="" src="/mark.svg"><span><b>${esc(publisher)}</b> ${esc(productWords.join(" "))}</span></div>`;
const nav = (...keys) =>
  keys
    .map(
      (k) =>
        `<a href="#${k}" data-nav="${k}">${icon(pages[k][1])}${pages[k][0]}</a>`,
    )
    .join("");
import { systemPanel } from "./settings.js";
import { metrics, backup } from "./operations.js";
const app = $("#app");
function shell() {
  app.innerHTML = `<aside>${brand}<div class="navwrap"><label>工作空间</label>${nav("home", "instances", "templates", "registries", "nodes", "proxies")}<label>网关管理</label>${nav("groups", "keys", "calls")}<label>系统</label>${nav("tasks", "snapshots", "backups", "audit", "settings")}</div>
 <div class="sfoot"><button data-manual>${icon("BookOpen", 17)} 接入指南 ${icon("ArrowUpRight", 15)}</button><div class="identity"><b>SD</b><div>管理员<small>${S.session.lab ? "本地演练" : "管理中心"}</small></div>${S.session.lab ? "" : `<button class="bare" title="退出" data-logout>${icon("LogOut", 16)}</button>`}</div></div></aside>
 <div id="body"><header><button class="bare" data-collapse aria-label="折叠侧栏">${icon("PanelLeft", 19)}</button><span class="divider"></span><span class="crumb">控制台</span>${icon("ChevronRight", 13)}<strong id="title"></strong><strong class="compact-brand">${esc(product)}</strong>
 <div class="grow"></div>${S.session.lab ? '<span class="lab">演练环境 · 模拟数据</span>' : ""}<button class="quiet" data-test>${icon("SquareTerminal", 16)} 调用测试</button><span class="divider"></span><button class="bare" title="任务中心" data-goto="tasks">${icon("Bell", 19)}</button></header>
 <main id="content"></main></div>`;
}
function login() {
  const setup = S.session.setup;
  document.title =
    product + " · " + (setup ? "初始化管理中心" : "登录管理中心");
  app.innerHTML = `<main class="login"><form>${brand}<h1>${setup ? "初始化管理中心" : "登录管理中心"}</h1><p>${setup ? "请为本机管理后台设置独立密码。" : "请输入管理密码以继续。"}</p><label>管理密码<input type="password" name="password" required minlength="12" autocomplete="${setup ? "new-password" : "current-password"}" placeholder="至少 12 个字符"></label>${setup ? '<label>确认密码<input type="password" name="repeat" required autocomplete="new-password"></label>' : ""}${S.session.mfa ? `<label>两步验证码<input name="otp" inputmode="numeric" minlength="6" maxlength="6" autocomplete="one-time-code" required></label>` : ""}<div class="form-error"></div><button class="primary">${setup ? "设置密码并进入" : "登录"} ${icon("ArrowRight", 16)}</button></form></main>`;
  $("form").onsubmit = async (e) => {
    e.preventDefault();
    const values = Object.fromEntries(new FormData(e.target));
    try {
      if (setup && values.repeat !== values.password)
        throw Error("两次密码不一致");
      await api("/console/session", {
        Password: values.password,
        OTP: values.otp,
      });
      location.reload();
    } catch (err) {
      $(".form-error").textContent = err.message;
    }
  };
}
function heading() {
  const [title, , name, desc] = pages[S.page],
    home = S.page === "home";
  const btn =
    name || home
      ? `<button class="primary" data-create="${home ? "instances" : S.page}">${icon("Plus", 17)}${S.page === "nodes" ? "接入节点" : S.page === "proxies" ? "添加代理" : "新建" + (name || "实例")}</button>`
      : "";
  return `<div class="heading"><div><h1>${title}</h1><p>${desc}</p></div><div class="actions"><button data-refresh title="刷新数据">${icon("RotateCw", 15)}<span>刷新</span></button>${["home", "calls"].includes(S.page) ? `<button data-metrics>${icon("ChartNoAxesCombined", 16)}<span>用量分析</span></button>` : ""}${S.page === "backups" ? `<button class="primary" data-backup>创建备份</button>` : ""}${btn}</div></div>`;
}
const tableDef = {
  registries: ["仓库名称", "仓库域名", "说明", "状态", "更新"],
  backups: ["备份", "大小", "状态", "时间"],
  snapshots: ["快照", "版本", "归属版本", "卷大小", "节点", "创建时间"],
  instances: ["实例名称", "运行节点", "代理出口", "状态", "并发", "最近更新"],
  templates: ["模板名称", "镜像", "模式", "架构", "状态", "更新时间"],
  nodes: ["节点名称", "区域", "架构", "规格", "状态", "最近心跳"],
  proxies: ["代理名称", "协议", "地址", "观测 IP", "检测", "状态"],
  keys: ["密钥名称", "掩码", "目标", "并发", "状态", "有效期"],
  groups: ["分组名称", "服务商", "成员数", "状态", "更新时间"],
  tasks: ["操作任务", "执行节点", "状态", "结果", "操作时间"],
  audit: ["事件", "状态", "说明", "操作时间"],
  calls: [
    "模型",
    "请求编号",
    "实例与密钥",
    "状态",
    "耗时",
    "Token",
    "请求时间",
  ],
};
function table(kind, rows) {
  const cells = (i) =>
    ({
      registries: [esc(i.Host), esc(i.Label), status(i), age(i.Updated)],
      backups: [
        (i.Used / 1048576).toFixed(2) + " MiB",
        status(i),
        time(i.Updated),
      ],
      snapshots: [
        esc(i.Version),
        i.Generation,
        i.Used ? Math.ceil(i.Used / 1024) + " KiB" : "配置",
        esc(i.Node),
        time(i.Updated),
      ],
      instances: [esc(i.Label), esc(i.IP), status(i), meter(i), age(i.Updated)],
      templates: [
        esc(i.Image),
        i.Mode === "api" ? "网关调用" : "仅运行",
        esc(i.Arch),
        status(i),
        age(i.Updated),
      ],
      nodes: [
        esc(i.Region),
        esc(i.Arch),
        i.CPU ? i.CPU + " 核 / " + (i.Memory / 1024).toFixed(1) + " GB" : "—",
        status(i),
        S.session.lab ? "模拟" : age(i.Seen),
      ],
      proxies: [
        esc(i.Scheme.toUpperCase()),
        esc(i.Host) + ":" + i.Port,
        esc(i.IP),
        i.Latency ? i.Latency + " ms" : "—",
        status(i),
      ],
      keys: [
        esc(i.Mask),
        esc(i.Label),
        meter(i),
        status(i),
        i.Expires ? time(i.Expires) : "长期",
      ],
      groups: [esc(i.Provider), i.Members?.length, status(i), age(i.Updated)],
      tasks: [
        esc(i.Label),
        status(i),
        esc(i.Note || i.Stage) || (i.Latency ? i.Latency + " ms" : "—"),
        time(i.Updated),
      ],
      audit: [status(i), esc(i.Note), time(i.Updated)],
      calls: [
        esc(i.ID),
        esc(i.Label),
        status(i),
        i.Latency ? i.Latency + " ms" : "—",
        i.Used || (i.Metered ? "0" : "—"),
        time(i.Updated),
      ],
    })[kind];
  const body = rows
    .map((i) => {
      const label =
        kind === "instances"
          ? i.Models?.[0] || "仅运行"
          : kind === "templates"
            ? i.Builtin
              ? "内置模板"
              : "自定义模板"
            : kind === "nodes"
              ? i.Label
              : "";
      const name = `<div class="cellname">${logo(i)}<div><b>${esc(i.Name)}</b>${label ? `<small>${esc(label)}</small>` : ""}</div></div>`;
      return `<tr data-id="${i.ID}"><td>${name}</td>${cells(i)
        .map((c) => `<td>${c || "—"}</td>`)
        .join(
          "",
        )}<td><button data-id="${i.ID}" class="link">详情 ${icon("ChevronRight", 13)}</button></td></tr>`;
    })
    .join("");
  return `<div class="scroll"><table><thead><tr>${tableDef[kind].map((t) => `<th>${t}</th>`).join("")}<th>操作</th></tr></thead><tbody>${body}</tbody></table></div>${body ? "" : empty(kind)}`;
}
function meter(i) {
  return `<span class="meter"><b style="width:${Math.min(100, (i.Active / (i.Limit || 1)) * 100)}%"></b></span>${i.Active} / ${i.Limit}`;
}
function empty(kind) {
  const p = pages[kind];
  return `<div class="empty">${icon(p[1], 27)}<b>${S.q || S.status ? "无匹配结果" : "暂无" + p[0].replace("管理", "")}</b>${S.q || S.status ? "修改查询条件后重新查询" : kind === "instances" ? "<button data-manual>查看接入步骤</button>" : p[2] ? `<button data-create="${kind}">添加${p[2]}</button>` : "后续记录会在这里显示"}</div>`;
}
function graph() {
  const hours = S.hours,
    data = S.stats.bins.slice(-hours),
    hi = Math.max(4, Math.ceil(Math.max(...data.map((a) => a[0])) / 4) * 4);
  const points = (col) =>
    data.map((d, j) => [
      32 + (690 * j) / (hours - 1),
      158 - (d[col] / hi) * 144,
    ]);
  const line = (col) =>
    points(col)
      .map(([x, y], j, a) =>
        j
          ? `C ${(a[j - 1][0] + x) / 2} ${a[j - 1][1]} ${(a[j - 1][0] + x) / 2} ${y} ${x} ${y}`
          : `M ${x} ${y}`,
      )
      .join(" ");
  const clock = (j) =>
    String((new Date().getUTCHours() + 8 + 24 - hours + 1 + j) % 24).padStart(
      2,
      "0",
    ) + ":00";
  return `<div id="plot"><svg viewBox="0 0 744 193" role="img" aria-label="每小时请求数" preserveAspectRatio="none">
 <defs><linearGradient id="area" x1="0" y1="0" x2="0" y2="1"><stop stop-color="#18ad87" stop-opacity=".24"/><stop offset="1" stop-color="#18ad87" stop-opacity=".015"/></linearGradient></defs>
 ${[0, 1, 2, 3, 4].map((j) => `<path d="M32 ${14 + j * 36}h690" stroke="#e4eae9" stroke-dasharray="4 4"/><text x="21" y="${18 + j * 36}" text-anchor="end">${(hi * (4 - j)) / 4}</text>`).join("")}
 <path d="${line(0)} L722 158 L32 158 Z" fill="url(#area)"/><path d="${line(0)}" fill="none" stroke="#0d9f7b" stroke-width="2.6"/>
 <path d="${line(1)}" fill="none" stroke="#ef9362" stroke-width="1.7" stroke-dasharray="5 4"/>
 ${points(0)
   .map(
     ([x, y], j) =>
       `<g class="pt"><rect x="${x - 13}" width="26" height="165" opacity="0"><title>${clock(j)}  总请求 ${data[j][0]} · 失败 ${data[j][1]}</title></rect><circle cx="${x}" cy="${y}" r="4" fill="#129878" stroke="white" stroke-width="2"/></g>${j % Math.ceil(hours / 6) == 0 || (j === hours - 1 && hours > 6) ? `<text x="${x}" y="183" text-anchor="middle">${clock(j)}</text>` : ""}`,
   )
   .join("")}
 </svg></div>`;
}
function home(instances, nodes) {
  const d = S.stats;
  const cards = [
    [
      "实例总数",
      "Box",
      d.instances,
      `<em>${d.ready} 可调用</em> · ${d.instances - d.ready} 未开放`,
      "instances",
    ],
    ["在线节点", "Server", d.online, `共 ${d.nodes} 个节点`, "nodes"],
    [
      "请求量",
      "Activity",
      d.requests.toLocaleString(),
      "过去 24 小时",
      "calls",
    ],
    [
      "请求成功率",
      "CircleCheck",
      d.forwarded
        ? ((d.success / d.forwarded) * 100).toFixed(1) + "<sup>%</sup>"
        : "—",
      d.requests ? `平均耗时 ${d.latency} ms` : "等待调用",
      "calls",
    ],
  ];
  const cardHTML = cards
    .map(
      ([n, ic, v, f, k], j) =>
        `<button class="card stat c${j}" data-goto="${k}"><div><span>${n}</span><strong>${v}</strong><small>${f}</small></div><div class="chip">${icon(ic, 21)}</div></button>`,
    )
    .join("");
  const view = (k) =>
    `<button class="link" data-goto="${k}">查看全部 ${icon("ArrowRight", 15)}</button>`;
  const health = nodes
    .map(
      (n) =>
        `<button class="health" data-id="${n.ID}">${logo(n)}<div class="grow"><div class="between"><b>${esc(n.Name)}</b>${status(n)}</div><small>${esc(n.Region)} · 已分配 ${(n.Used / 1024).toFixed(1)} / ${(n.Memory / 1024).toFixed(1)} GB</small><div class="rail"><div style="width:${Math.min(100, (100 * n.Used) / (n.Memory || 1))}%"></div></div></div></button>`,
    )
    .join("");
  return `<div class="cards">${cardHTML}</div>
 ${!d.instances ? `<section class="card getting"><div><h2>连接第一台 Docker 主机</h2><p>登记节点、检测代理，然后试运行模板并部署实例。</p></div><button data-manual>查看接入指南 ${icon("ArrowRight", 15)}</button></section>` : ""}
 <div class="grids"><section class="card chart"><div class="between"><h2>调用趋势</h2><select id="hours" aria-label="时间范围">${[24, 12, 6].map((k) => `<option value="${k}" ${k === S.hours ? "selected" : ""}>近 ${k} 小时</option>`).join("")}</select></div><div class="legend"><i></i>总请求<i></i>失败请求<span>北京时间</span></div>${graph()}</section>
 <section class="card nodecard"><div class="between"><h2>节点状态</h2>${view("nodes")}</div>${health || empty("nodes")}</section></div>
 <section class="card"><div class="tablehead between"><h2>最近更新的实例</h2>${view("instances")}</div>${table("instances", instances)}</section>`;
}
function listing(d) {
  const filter = {
    registries: "pending active disabled",
    snapshots: "ok",
    backups: "ok",
    instances:
      "created running paused ready stopped error isolated working archived",
    nodes: "invited pending online maintenance locked retired",
    templates: "draft tested published disabled error",
    proxies: "unchecked tested approved disabled error",
    keys: "active disabled revoked",
    groups: "active disabled",
    calls: "ok error denied",
    audit: "ok error",
    tasks: "working ok error uncertain",
  }[S.page].split(" ");
  return `<section class="card"><form class="filters"><div>${icon("Search", 16)}<input placeholder="搜索名称、编号或 IP" name="q" value="${esc(S.q)}"></div><select name="status"><option value="">全部状态</option>${filter.map((k) => `<option value="${k}" ${S.status === k ? "selected" : ""}>${labels[k]}</option>`).join("")}</select><select aria-label="排序" name="sort">${Object.entries(
    {
      recent: "最近更新",
      name: "按名称",
      oldest: "最早更新",
      latency: "耗时降序",
    },
  )
    .map(
      ([k, v]) =>
        `<option value="${k}" ${S.extra?.sort === k ? "selected" : ""}>${v}</option>`,
    )
    .join("")}</select>
 ${S.page === "calls" ? `<input aria-label="北京时间起" title="北京时间，含开始时刻" type="datetime-local" name="from" value="${esc(S.from)}"><input aria-label="北京时间止" title="北京时间，不含结束时刻" type="datetime-local" name="until" value="${esc(S.until)}">` : ""}${["calls", "audit"].includes(S.page) ? `<select name="archived"><option value="">当前记录</option><option value="1" ${S.extra?.archived === "1" ? "selected" : ""}>归档记录</option></select>` : ""}<button>查询</button><button class="quiet" type="button" data-reset>重置</button></form>
 ${table(S.page, d.rows)}<footer>共 ${d.count} 条<div class="grow"></div><select id="size" aria-label="每页条数">${[20, 50, 100].map((k) => `<option value="${k}" ${k === S.size ? "selected" : ""}>${k} 条 / 页</option>`).join("")}</select><button data-page="-1" ${S.number <= 1 ? "disabled" : ""}>${icon("ChevronLeft", 16)}</button>${S.number} / ${Math.max(1, Math.ceil(d.count / S.size))}<button data-page="1" ${S.number * S.size >= d.count ? "disabled" : ""}>${icon("ChevronRight", 16)}</button></footer></section>`;
}
let epoch = 0;
export async function refresh(passive = false) {
  const id = ++epoch;
  if (!$("#content")) return;
  document
    .querySelectorAll("a[data-nav]")
    .forEach((a) => a.classList.toggle("selected", a.dataset.nav === S.page));
  $("#title").textContent = pages[S.page][0];
  document.title = product + " · " + pages[S.page][0];
  try {
    if (S.page === "settings") {
      const el = $("#content");
      el.innerHTML = heading() + `<div id="settingsPanel"></div>`;
      await systemPanel($("#settingsPanel"));
      return;
    }
    const h = S.page === "home";
    const [stats, rows, nodes] = await Promise.all([
      api("/console/overview", undefined, passive),
      h
        ? list("instances", 1, 5, "", "", {}, passive)
        : list(S.page, S.number, S.size, S.q, S.status, S.extra),
      h ? list("nodes", 1, 3, "", "", {}, passive) : null,
    ]);
    if (epoch !== id) return;
    S.items = new Map(
      [...rows.rows, ...(nodes?.rows || [])].map((i) => [i.ID, i]),
    );
    S.stats = stats;
    $("#content").innerHTML =
      heading() + (h ? home(rows.rows, nodes.rows) : listing(rows));
  } catch (e) {
    toast(e.message);
  }
}
function navigate() {
  const [k, x] = location.hash.slice(1).split("?");
  S.page = Object.hasOwn(pages, k) ? k : "home";
  S.from = S.until = "";
  S.extra = Object.fromEntries(
    [...new URLSearchParams(x)].filter(([k]) =>
      ["Target", "Owner", "Template", "Node", "Proxy"].includes(k),
    ),
  );
  S.q = S.status = "";
  S.number = 1;
  document.body.classList.remove("mobile-open");
  refresh();
}
addEventListener("hashchange", navigate);
document.addEventListener("click", async (e) => {
  let b = e.target.closest("button,a,tr[data-id]");
  if (!b) return;
  const d = b.dataset;
  try {
    if ("logout" in d) {
      await api("/console/logout", {});
      location.reload();
    }
    if ("close" in d) $("#dialog").close();
    if ("refresh" in d) await refresh();
    if ("collapse" in d)
      document.body.classList.toggle(
        innerWidth < 800 ? "mobile-open" : "collapsed",
      );
    if (d.goto) location.hash = d.goto;
    if (d.id) details(S.items.get(d.id));
    if (d.nav) document.body.classList.remove("mobile-open");
    if (d.action) await act(d.action, S.items.get(d.item));
    if (d.create) await create(d.create);
    if ("metrics" in d) await metrics();
    if ("backup" in d) backup();
    if ("manual" in d) manual();
    if ("test" in d) testAPI();
    if ("copy" in d) {
      await navigator.clipboard.writeText(d.copy);
      toast("已复制");
    }
    if ("reset" in d) {
      if (location.hash.includes("?")) location.hash = S.page;
      else navigate();
    }
    if (d.page) {
      S.number += Number(d.page);
      refresh();
    }
  } catch (e) {
    toast(e.message);
  }
});
document.addEventListener("change", (e) => {
  if (e.target.id === "size") {
    S.number = 1;
    S.size = Number(e.target.value);
    refresh();
  }
  if (e.target.id === "hours") {
    S.hours = Number(e.target.value);
    refresh();
  }
});
document.addEventListener("submit", (e) => {
  if (!e.target.matches(".filters")) return;
  e.preventDefault();
  const f = new FormData(e.target);
  S.extra.sort = f.get("sort");
  S.extra.archived = f.get("archived") || "";
  for (const k of ["from", "until"]) {
    S[k] = f.get(k) || "";
    if (S[k]) S.extra[k] = new Date(S[k] + "+08:00").getTime();
    else delete S.extra[k];
  }
  S.q = f.get("q");
  S.status = f.get("status");
  S.number = 1;
  refresh();
});
async function boot() {
  S.session = await api("/console/session");
  if (!S.session.signed) return login();
  shell();
  navigate();
  setInterval(() => {
    if (!document.hidden && !$("#dialog").open && S.page === "home")
      refresh(true);
  }, 30000);
}
boot().catch((e) => toast(e.message));
