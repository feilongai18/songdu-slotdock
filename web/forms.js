import {
  $,
  esc,
  icon,
  pages,
  state as S,
  time,
  status,
  api,
  list,
  change,
  dialog,
  toast,
  logo,
  split,
  showToken,
} from "./core.js";
import { relationships } from "./relations.js";
import { refresh } from "./app.js";

const endpoints = [
  "/v1/chat/completions",
  "/v1/responses",
  "/v1/messages",
  "/v1/messages/count_tokens",
];
import { more, extra, moreAction } from "./operations.js";
export { pick, wirePickers, input, pair, note, finish };
const actions = {
  ...extra,
  trial: "试运行",
  publish: "发布模板",
  disable: "停用",
  enable: "启用",
  proxy: "检测出口",
  approve: "确认批准",
  bind: "绑定账号",
  deploy: "部署实例",
  check: "检查状态",
  verify: "验证推理",
  stop: "停止",
  restart: "启动",
  archive: "归档",
  pause: "暂停",
  rotate: "轮换密钥",
  revoke: "撤销密钥",
  retire: "退役",
  maintenance: "进入维护",
  clone: "复制为新版本",
};
const input = (
  key,
  title,
  placeholder = "",
  type = "text",
  value = "",
  required = true,
) =>
  `<label>${title}<input autocomplete="off" type="${type}" name="${key}" placeholder="${esc(placeholder)}" value="${esc(value)}" ${required ? "required" : ""}></label>`;
const select = (key, title, opts) =>
  `<label>${title}<select name="${key}" required>${Object.entries(opts)
    .map(([k, t]) => `<option value="${esc(k)}">${esc(t)}</option>`)
    .join("")}</select></label>`;
const pair = (a, b) => `<div class="pair">${a}${b}</div>`;
const note = (s) => `<div class="note">${s}</div>`;
const protocols = (v) =>
  `<label>开放协议</label><div class="checks">${endpoints.map((p) => `<label><input type="checkbox" name="Protocols" value="${p}" ${!v || v.includes(p) ? "checked" : ""}>${p.slice(4)}</label>`).join("")}</div>`;
const pick = (key, kind, title, filter = "") =>
  `<div class="picker" data-kind="${kind}" data-target="${key}" data-status="${filter}"><label>${title}</label><div><select name="${key}" required><option value="">加载中…</option></select><button type="button" class="find" aria-label="查找">${icon("Search", 15)}</button></div><div class="options" hidden><input placeholder="按名称查询"><button type="button" aria-label="查询">查询</button><button type="button" aria-label="上一页">‹</button><button type="button" aria-label="下一页">›</button></div></div>`;
async function wirePickers(form) {
  for (const p of form.querySelectorAll(".picker")) {
    const sel = $("select", p),
      box = $(".options", p),
      search = $("input", p);
    $(".find", p).onclick = () => {
      box.hidden = !box.hidden;
    };
    let page = 1,
      q = "";
    async function fill() {
      try {
        let d = await list(
          p.dataset.kind,
          page,
          20,
          q,
          p.dataset.status,
          p.dataset.scope ? { target: p.dataset.scope } : {},
        );
        sel.innerHTML =
          `<option value="">${d.count ? "请选择 · " + d.count + " 项" : "暂无符合条件的选项"}</option>` +
          d.rows
            .map((i) => {
              const info =
                i.Kind === "proxies"
                  ? i.IP
                  : i.Kind === "nodes"
                    ? [i.Region, i.Score].filter(Boolean).join(" · ")
                    : i.Kind === "templates"
                      ? i.Version
                      : "";
              return `<option value="${i.ID}">${esc(i.Name)} ${esc(info)}</option>`;
            })
            .join("");
        if (p.dataset.target === "Node" && form.Template)
          sel.add(new Option("自动分配 · 按已核验出口与容量", "auto"), 1);
        sel.items = d.rows;
        const preset = form.prefill;
        if (preset) {
          const id =
            { nodes: "Node", templates: "Template" }[preset.Kind] ===
            p.dataset.target
              ? preset.ID
              : preset[p.dataset.target];
          if (id && d.rows.some((x) => x.ID === id)) sel.value = id;
        }
        const [go, prev, next] = box.querySelectorAll("button");
        go.onclick = () => {
          q = search.value;
          page = 1;
          fill();
        };
        prev.disabled = page === 1;
        prev.onclick = () => {
          page--;
          fill();
        };
        next.disabled = page * 20 >= d.count;
        next.onclick = () => {
          page++;
          fill();
        };
        search.onkeydown = (e) => {
          if (e.key === "Enter") {
            e.preventDefault();
            go.click();
          }
        };
        sel.dispatchEvent(new Event("change"));
      } catch (e) {
        toast(e.message);
      }
    }
    fill();
  }
}
const keyField = () =>
  input(
    "Upstream",
    "上游 API Key",
    S.session.lab ? "演练环境请使用虚构值" : "仅使用已获授权账号",
    "password",
    "",
    !S.session.lab,
  );
function params(t) {
  return (t?.Params || [])
    .map((p) =>
      p.Type === "enum"
        ? select(
            "v_" + p.Name,
            esc(p.Name),
            Object.fromEntries(p.Choices.map((x) => [x, x])),
          )
        : p.Type === "boolean"
          ? select("v_" + p.Name, esc(p.Name), { true: "开启", false: "关闭" })
          : input(
              "v_" + p.Name,
              esc(p.Name),
              p.Type,
              p.Type === "secret"
                ? "password"
                : p.Type === "number"
                  ? "number"
                  : "text",
              p.Default,
              p.Required,
            ),
    )
    .join("");
}
function readVars(form, t, x, secret) {
  x.Values = {};
  secret.Vars = {};
  for (const p of t?.Params || []) {
    const v = form.elements.namedItem("v_" + p.Name)?.value || "";
    if (p.Type === "secret") secret.Vars[p.Name] = v;
    else x.Values[p.Name] = v;
  }
}
async function finish(result) {
  $("#dialog").close();
  const r = result.item;
  if (result.token) showToken(r.Kind === "keys", result.token);
  else if (r.Kind === "tasks") {
    toast("任务已提交，可在操作任务查看进度");
    for (let j = 0; j < 18; j++) {
      await new Promise((resolve) => setTimeout(resolve, j < 4 ? 400 : 1600));
      const res = await list("tasks", 1, 1, r.ID);
      const t = res.rows[0];
      if (t?.Status !== "working") {
        toast(t?.Note || "任务已完成");
        break;
      }
    }
  } else toast("操作已保存");
  await refresh();
}
export function create(kind, t = {}, edit = false) {
  const name = pages[kind][2];
  let body = input(
    "Name",
    name + "名称",
    "请输入" + name + "名称",
    "text",
    t.Name?.split(" · ")[0] || "",
  );
  switch (kind) {
    case "registries":
      body +=
        input("Host", "仓库域名", "例如 registry.example.org") +
        input("Label", "说明", "可选", "text", "", false) +
        pair(
          input("User", "拉取用户名", "公开仓库可留空", "text", "", false),
          input("Pass", "拉取令牌", "可选", "password", "", false),
        ) +
        note("仅允许该域名下的镜像。登记后需单独批准。");
      break;
    case "nodes":
      body +=
        pair(
          input("ReserveCPU", "预留 CPU", "", "number", 0),
          input("ReserveMB", "预留内存 MiB", "", "number", 0),
        ) +
        input("Region", "地区", "例如 新加坡") +
        input("Label", "标签", "可选", "text", "", false) +
        note(
          S.session.lab
            ? "仅登记演练节点，不连接主机。"
            : "生成一次性登记凭据。目标主机接入后，请核对指纹并批准。",
        );
      break;
    case "proxies":
      body +=
        pair(
          select("Scheme", "代理协议", {
            socks5: "SOCKS5",
            http: "HTTP CONNECT",
          }),
          input("Region", "地区", "例如 东京"),
        ) +
        pair(
          input("Host", "主机", "proxy.example.com"),
          input("Port", "端口", "", "number", 1080),
        ) +
        pair(
          input("User", "用户名", "可选", "text", "", false),
          input("Pass", "密码", "可选", "password", "", false),
        ) +
        note("保存后需从目标节点检测出口并核对 IP，才可分配给实例。");
      break;
    case "templates":
      body +=
        (t.Builtin || S.session.lab
          ? ""
          : pick("Registry", "registries", "获准镜像仓库", "active")) +
        pair(
          input("Version", "模板版本", "1.0.0", "text", edit ? t.Version : ""),
          select("Arch", "支持架构", {
            multi: "多架构",
            arm64: "ARM64",
            amd64: "AMD64",
          }),
        ) +
        input(
          "Image",
          "Docker 镜像",
          "仓库地址 / 镜像名 : 版本",
          "text",
          t.Image,
        ) +
        pair(
          select("Mode", "运行模式", { api: "统一网关调用", run: "仅运行" }),
          input("Port", "容器内端口", "", "number", t.Port || 8080),
        ) +
        pair(
          input(
            "Path",
            "健康检查路径",
            "/healthz",
            "text",
            t.Path || "/healthz",
            false,
          ),
          input("Mount", "专属数据目录", "例如 /data", "text", t.Mount, false),
        ) +
        input(
          "Hosts",
          "允许访问的上游域名",
          "多个域名以逗号分隔",
          "text",
          t.Hosts?.join(", "),
          false,
        ) +
        protocols(t.Protocols) +
        input("TTL", "启动时限（秒）", "", "number", t.TTL || 60) +
        select("Tools", "验证工具调用", { no: "关闭", yes: "开启" }) +
        `<details><summary>启动程序与环境参数</summary>${input("Entry", "入口程序", "留空沿用镜像", "text", t.Entry, false)}${input("Args", "启动参数", "逗号分隔，不经过 Shell", "text", t.Args?.join(","), false)}<label>环境参数，每行填写名称、类型和必填标记<textarea name="Params" rows="4" placeholder="MODEL:enum:required:fast|quality&#10;PRIVATE_KEY:secret:required">${esc(t.Params?.map((p) => p.Name + ":" + p.Type + (p.Required ? ":required" : ":") + (p.Choices?.length ? ":" + p.Choices.join("|") : "")).join("\n"))}</textarea></label></details>` +
        note(
          "只使用可信镜像。统一网关模式通过 SLOTDOCK_KEY 注入内部调用密钥，UPSTREAM_API_KEY 注入上游密钥。部署前需试运行并确认发布。",
        );
      break;
    case "instances":
      body +=
        pick("Template", "templates", "模板版本", "published") +
        pick("Node", "nodes", "运行节点", "online") +
        input("Region", "目标地区（可选）", "自动分配范围", "text", "", false) +
        pick("Proxy", "proxies", "出口代理", "free") +
        pair(
          input("Label", "节点标签（可选）", "自动分配规则", "text", "", false),
          input("Disk", "磁盘预算 MiB", "", "number", 128),
        ) +
        select("Auto", "节点重启后", {
          yes: "恢复上次运行状态",
          no: "保持停止",
        }) +
        pair(
          input("CPU", "CPU 核数", "", "number", 1),
          input("Memory", "内存 MiB", "", "number", 512),
        ) +
        input("Limit", "最大并发", "", "number", 2) +
        '<div id="specific"></div>' +
        note(
          "出口需在所选节点核验。创建先预留资源，之后在详情中绑定账号并部署。",
        );
      break;
    case "groups":
      body +=
        pick("Member", "instances", "添加成员") +
        '<div id="chosen" class="tags"></div>' +
        note(
          "选择后加入列表，点击成员可移除。仅选择允许共同处理相同数据的实例。",
        );
      break;
    case "keys":
      body +=
        select("targetType", "授权类型", {
          instances: "固定实例",
          groups: "实例分组",
        }) +
        `<div id="target">${pick("Target", "instances", "选择实例")}</div>` +
        input("Models", "允许的模型", "多个模型用逗号分隔") +
        protocols() +
        pair(
          input("Limit", "并发上限", "", "number", 2),
          input("Expires", "过期时间", "可选", "datetime-local", "", false),
        );
      break;
  }
  if (kind === "instances" || kind === "templates")
    body +=
      input(
        "Comment",
        "备注与兼容性说明",
        "可选",
        "text",
        t.Comment || "",
        false,
      ) + '<div id="review-box" class="note"></div>';
  const req = crypto.randomUUID(),
    members = new Map();
  const form = dialog(
    (edit ? "编辑" : kind === "templates" && t.ID ? "复制" : "新增") + name,
    body,
    "确认保存",
    async (v, f) => {
      const b = { User: v.User, Pass: v.Pass };
      const x = { Kind: kind, Name: v.Name };
      for (const k of [
        "Auth",
        "Comment",
        "Registry",
        "Region",
        "Scheme",
        "Label",
        "Host",
        "Version",
        "Image",
        "Mount",
        "Entry",
        "Arch",
        "Mode",
        "Path",
        "Target",
        "Template",
        "Node",
        "Proxy",
        "Provider",
      ])
        if (v[k]) x[k] = v[k].trim();
      for (const k of [
        "Port",
        "Memory",
        "Limit",
        "CPU",
        "ReserveCPU",
        "ReserveMB",
        "Disk",
        "TTL",
      ])
        if (v[k]) x[k] = Number(v[k]);
      for (const k of ["Models", "Args", "Hosts"]) if (v[k]) x[k] = split(v[k]);
      if (v.Expires) x.Expires = new Date(v.Expires).getTime();
      if (kind === "templates" || kind === "keys")
        x.Protocols = new FormData(f).getAll("Protocols");
      if (kind === "instances")
        readVars(
          f,
          f.Template.items.find((t) => t.ID === v.Template),
          x,
          b,
        );
      if (kind === "groups") x.Members = [...members.keys()];
      if (kind === "templates")
        x.Params = split(v.Params).map((p) => {
          const [Name, Type = "text", r, choices] = p.split(":");
          return {
            Name,
            Type,
            Required: r === "required",
            Choices: choices?.split("|"),
          };
        });
      x.Auto = v.Auto === "yes";
      x.Tools = v.Tools === "yes";
      if (t.Builtin) {
        x.Builtin = true;
        x.Target = "cliproxy";
      }
      if (edit) {
        x.ID = t.ID;
        x.Updated = t.Updated;
      }
      await finish(
        await change(
          edit
            ? kind === "templates"
              ? "editTemplate"
              : "editProxy"
            : "create",
          x,
          b,
          req,
        ),
      );
    },
    ["templates", "instances"].includes(kind),
  );
  if (edit || t.ID)
    for (const k of ["Host", "Region", "Scheme", "Port", "Arch", "Mode"])
      if (t[k] && form.elements.namedItem(k))
        form.elements.namedItem(k).value = t[k];
  form.prefill = t.prefill || t;
  if (kind === "instances" || kind === "templates") {
    const preview = () => {
      const val = (name) => form.elements.namedItem(name)?.value || "";
      const text = (name) =>
        form.elements.namedItem(name)?.selectedOptions?.[0]?.textContent ||
        "待选";
      const tpl = form.Template?.items?.find((i) => i.ID === val("Template"));
      const content =
        kind === "instances"
          ? [
              text("Template"),
              text("Node"),
              text("Proxy"),
              val("CPU") + " 核 / " + val("Memory") + " MiB",
              tpl?.Mount ? "专属卷 " + tpl.Mount : "独立容器存储",
            ]
          : [
              val("Image") || "待选镜像",
              text("Mode"),
              text("Arch"),
              val("Mount") || "无专属挂载",
              val("Params") ? "含实例参数" : "未设置附加参数",
            ];
      $("#review-box", form).textContent = "配置预览　" + content.join(" · ");
      if (form.Provider && form.Auth) {
        const opt = form.Auth.querySelector('[value="oauth"]');
        if (opt) {
          opt.disabled = val("Provider") !== "codex";
          if (opt.disabled) form.Auth.value = "api";
        }
      }
    };
    form.addEventListener("input", preview);
    form.addEventListener("change", preview);
    preview();
  }
  if (kind === "instances") {
    form.Proxy.onchange = () => {
      const p = form.Proxy.items.find((row) => row.ID === form.Proxy.value);
      if (p && !form.Node.value) form.Node.value = p.Node;
    };
    form.Template.onchange = () => {
      const x = form.Template.items.find((i) => i.ID === form.Template.value);
      $("#specific").innerHTML = x
        ? (x.Builtin
            ? select("Provider", "上游渠道", {
                "openai-compatibility": "OpenAI API",
                claude: "Claude API",
                gemini: "Gemini API",
                codex: "Codex API",
              }) +
              select(
                "Auth",
                "授权方式",
                S.stats.oauth
                  ? { api: "API Key", oauth: "Codex OAuth（仅限本人获准使用）" }
                  : { api: "API Key" },
              ) +
              (!S.stats.oauth
                ? note("OAuth 未开放。须先确认渠道许可并由管理中心启用。")
                : "")
            : "") +
          (x.Mode === "api"
            ? input(
                "Models",
                "模型名称",
                "使用已获授权的模型名，多个用逗号隔开",
              )
            : "") +
          params(x)
        : "";
      if (x && !x.Builtin && form.Models && x.Models?.length)
        form.Models.value = x.Models.join(",");
      form.dispatchEvent(new Event("input"));
    };
  }
  if (kind === "keys") {
    form.targetType.onchange = () => {
      const group = form.targetType.value === "groups";
      $("#target").innerHTML = pick(
        "Target",
        form.targetType.value,
        group ? "选择分组" : "选择实例",
      );
      wirePickers($("#target"));
    };
    form.onchange = (e) => {
      if (e.target.name === "Target")
        form.Models.value =
          e.target.items
            .find((i) => i.ID === e.target.value)
            ?.Models?.join(",") || "";
    };
  }
  if (kind === "groups") {
    const render = () => {
      $("#chosen").innerHTML = [...members]
        .map(
          ([k, v]) =>
            `<button type="button" data-remove="${k}">${esc(v)} ×</button>`,
        )
        .join("");
    };
    form.Member.onchange = () => {
      const opt = form.Member.selectedOptions[0];
      if (opt?.value) {
        members.set(opt.value, opt.text);
        render();
      }
      form.Member.required = members.size === 0;
    };
    $("#chosen").onclick = (e) => {
      if (e.target.dataset.remove) {
        members.delete(e.target.dataset.remove);
        form.Member.value = "";
        form.Member.required = members.size === 0;
        render();
      }
    };
  }
  wirePickers(form);
}
function available(i) {
  const a = i.Status;
  if (["working", "retired", "archived", "revoked"].includes(a)) return [];
  switch (i.Kind) {
    case "instances":
      return (
        {
          created: [
            ...(i.Auth === "oauth" ? [] : ["bind"]),
            "deploy",
            "archive",
          ],
          running: [
            ...(i.Mode === "api" && !(i.Auth === "oauth" && !i.Identity)
              ? ["verify", ...(i.Verified ? ["enable"] : [])]
              : []),
            "check",
            "stop",
            "archive",
          ],
          ready: ["pause", "check", "stop"],
          paused: ["enable", "verify", "stop", "archive"],
          stopped: ["restart", "archive"],
          error: ["check", "restart", "deploy", "archive"],
          isolated: ["check", "stop", "archive"],
        }[a] || []
      );
    case "templates":
      return [
        ...(i.Digest &&
        i.Arch === "multi" &&
        !i.Quarantine &&
        i.Status !== "disabled"
          ? ["trial"]
          : []),
        ...(!i.Digest
          ? ["trial"]
          : a === "published"
            ? ["disable"]
            : ["publish"]),
        "clone",
      ];
    case "nodes":
      return (
        {
          invited: ["retire"],
          pending: ["approve", "retire"],
          online: ["pause", "maintenance", "retire"],
          maintenance: ["enable", "retire"],
          locked: ["enable", "maintenance", "retire"],
        }[a] || []
      );
    case "proxies":
      return [...(a === "tested" ? ["approve"] : []), "proxy", "disable"];
    case "keys":
      return [a === "active" ? "disable" : "enable", "rotate", "revoke"];
    case "groups":
      return [a === "active" ? "disable" : "enable"];
    default:
      return [];
  }
}
export function details(i) {
  const labels = {
    Owner: "操作方或密钥",
    Reason: "任务类型",
    Ticket: "变更任务",
    Cache: "缓存 Token",
    Desired: "期望状态",
    Runtime: "容器编号",
    Generation: "归属版本",
    Identity: "证书或账号指纹",
    Score: "可用资源或卷摘要",
    Stage: "当前步骤",
    Offer: "候选版本摘要",
    Comment: "备注",
    Auth: "授权方式",
    Route: "选路",
    FirstMS: "首事件 ms",
    Previous: "快照编号",
    Input: "输入 Token",
    Output: "输出 Token",
    Disk: "磁盘 MiB",
    ReserveCPU: "保留 CPU",
    ReserveMB: "保留内存 MiB",
    ID: "编号",
    Name: "名称",
    Label: "关联信息",
    Image: "镜像",
    Version: "版本",
    Digest: "镜像摘要",
    Mode: "模式",
    Arch: "架构",
    Region: "地区",
    Node: "节点编号",
    Proxy: "代理编号",
    Mask: "账号或凭据标记",
    Provider: "渠道",
    Models: "模型",
    Members: "成员",
    Target: "目标",
    Template: "模板编号",
    Path: "路径",
    Protocols: "协议",
    Hosts: "允许访问",
    Host: "主机",
    Port: "端口",
    IP: "观测地址",
    Memory: "内存 MiB",
    CPU: "CPU 核数",
    Limit: "并发上限",
    Active: "在途请求",
    Latency: "耗时 ms",
    Used: i.Kind === "nodes" ? "已分配 MiB" : "用量",
    Code: "上游状态码",
    Seen: "最后心跳",
    Checked: "最近检测",
    Updated: "更新时间",
    Expires: "截止时间",
  };
  const cmds = [...new Set([...available(i), ...more(i)])];
  const grouped = {
    管理: [
      "pause",
      "enable",
      "deploy",
      "restart",
      "stop",
      "check",
      "logs",
      "rename",
      "jump",
      "fromHere",
      "checknode",
    ],
    授权: [
      "oauth",
      "bind",
      "refreshAuth",
      "identity",
      "models",
      "verify",
      "rekey",
    ],
    维护: [
      "snapshot",
      "rollback",
      "upgrade",
      "resize",
      "migrate",
      "rebuild",
      "reproxy",
      "nodePolicy",
      "maintenance",
      "renewCert",
      "upgradeAgent",
    ],
    操作: [],
  };
  const assigned = Object.values(grouped).flat();
  grouped.操作 = cmds.filter((k) => !assigned.includes(k));
  const controls = Object.entries(grouped)
    .map(([k, ops]) => {
      const matches = ops.filter((x) => cmds.includes(x));
      if (!matches.length) return "";
      return `<div class="cmd-group"><small>${k}</small><div class="tags">${matches.map((op) => `<button type="button" data-action="${op}" data-item="${i.ID}">${actions[op]}</button>`).join("")}</div></div>`;
    })
    .join("");
  const rows = Object.entries(labels)
    .filter(([k]) => i[k]?.length || (typeof i[k] === "number" && i[k] > 0))
    .map(
      ([k, n]) =>
        `<dt>${n}</dt><dd>${esc(["Seen", "Checked", "Updated", "Expires"].includes(k) ? time(i[k]) : Array.isArray(i[k]) ? i[k].join(" · ") : i[k])}</dd>`,
    )
    .join("");
  const popup = dialog(
    "查看详情",
    `<div class="detailhead">${logo(i)}<h2>${esc(i.Name)}</h2>${status(i)}</div>${controls}${i.Note ? note(esc(i.Note)) : ""}<dl>${rows}</dl>${
      Object.keys(i.Proof || {}).length
        ? "<h3>模型验证结果</h3>" +
          Object.entries(i.Proof)
            .map(([key, v]) => `<p>${esc(key)} · ${esc(v)}</p>`)
            .join("")
        : ""
    }${
      i.Digests
        ? Object.entries(i.Digests)
            .map(([k, v]) => `<p class="snippet">${esc(k + " · " + v)}</p>`)
            .join("")
        : ""
    }`,
  );
  relationships(popup, i);
}
export async function act(op, i) {
  if (extra[op]) return moreAction(op, i);
  if (op === "clone") return create("templates", i);
  let body = `<p class="subject">${esc(i.Name)} · ${esc(i.ID)}</p>`;
  if (op === "proxy") body += pick("Node", "nodes", "选择检测节点", "online");
  if (op === "trial")
    body +=
      pick("Proxy", "proxies", "已核验且未占用的代理", "free") + params(i);
  if (op === "trial" && !i.Builtin && i.Mode === "api" && !S.session.lab)
    body +=
      input("Models", "测试模型", "逗号分隔") +
      keyField() +
      note("将对所列模型和接口逐项验证，可能产生费用。仅接受专用测试凭证。");
  if (op === "bind") body += keyField();
  if (op === "verify")
    body += select("Tools", "工具调用验证", {
      no: "沿用模板",
      yes: "追加验证工具调用",
    });
  if (op === "publish")
    body += note(
      "待发布版本 " +
        esc(i.Version) +
        " · " +
        esc(i.Arch) +
        "<br>摘要 " +
        esc(i.Digest) +
        "<br>测试节点 " +
        esc(i.Node) +
        "<br>" +
        esc(i.Note || "已完成试运行"),
    );
  if (op === "rotate")
    body += input("grace", "旧密钥保留分钟数（0 至 1439）", "", "number", 0);
  if (
    [
      "retire",
      "archive",
      "maintenance",
      "stop",
      "revoke",
      "publish",
      "disable",
    ].includes(op)
  ) {
    const imp = await api("/console/impact/" + i.ID);
    body += note(
      `涉及 ${imp.keys} 把密钥、${imp.members} 个实例、${imp.active} 个在途请求、${imp.jobs} 个运行任务。`,
    );
  }
  if (op === "stop" || op === "archive")
    body += select("Force", "在途请求", {
      wait: "最多等待 120 秒",
      force: "强制中止（不可恢复）",
    });

  const hint = {
    trial:
      "在代理所属节点拉取并启动该镜像。只允许可信镜像。测试将检查启动、健康和出口 IP，结束后清理本次临时容器、网络和临时卷。正式部署仍需单独验证模型。",
    verify:
      "将逐模型验证已声明的接口、流式及工具能力，每种组合会发送独立请求并可能消耗额度。",
    archive:
      "停止这一个实例并从网关移除，关联密钥将无法再通过它调用。容器和数据卷保留，归档可恢复，旧授权需手动重开。",
    stop: "停止实例，将中断服务，保留账号和数据。",
    retire: "注销此节点的连接凭据，不能撤销。存在关联实例时将拒绝执行。",
    rotate: "宽限期为 0 时旧密钥立即失效，调用方须更换新密钥。",
    revoke: "该密钥将永久失效，在途请求会被中止，无法恢复。",
    approve:
      i.Kind === "nodes"
        ? "确认目标节点指纹与本机日志一致：" + i.Mask
        : "请核实公网出口为 " + i.IP,
    deploy: "确认使用该节点资源启动独立容器？",
    publish: "发布已试运行的镜像摘要，供管理员创建实例。",
    maintenance: "停止分配新实例并拒绝新调用，旧请求等待完成。",
  };
  body += note(esc(hint[op] || "确认对当前记录执行此操作？"));
  const id = crypto.randomUUID();
  const f = dialog(actions[op], body, "确认" + actions[op], async (v, form) => {
    const x = { ID: i.ID, Updated: i.Updated, Node: v.Node, Proxy: v.Proxy },
      b = { Upstream: v.Upstream };
    if (op === "trial") {
      readVars(form, i, x, b);
      x.Models = split(v.Models);
    }
    if (op === "verify") x.Tools = v.Tools === "yes";
    if (v.Force === "force") {
      dialog(
        "强制中断确认",
        note(
          `将立即中断 ${esc(i.Name)} 的在途请求，无法恢复。确认继续${actions[op]}？`,
        ),
        "确认中断",
        async () =>
          finish(
            await api("/console/change", {
              Action: op,
              Item: x,
              RequestID: id,
              Force: true,
              Confirm: true,
            }),
          ),
      );
      return;
    }
    if (+v.grace) x.GraceUntil = Date.now() + Number(v.grace) * 60000;
    await finish(
      await api("/console/change", {
        Action: op,
        Item: x,
        Secret: b,
        RequestID: id,
        Force: v.Force === "force",
        Confirm: true,
      }),
    );
  });
  wirePickers(f);
  if (
    ["maintenance", "stop", "retire", "archive", "disable", "publish"].includes(
      op,
    )
  )
    relationships(f, i, true);
}
export function manual() {
  dialog(
    "接入指南",
    `<p>${S.session.lab ? "演练环境使用模拟节点、出口和响应。请勿输入真实凭证。" : "从管理中心接入运行 Docker 的节点。"}</p>
 <ol><li><b>登记运行节点</b><p>在节点管理生成一次性登记凭据。启动节点服务并核对指纹后批准。</p></li>
 <li><b>核验代理</b><p>添加 HTTP 或 SOCKS5 代理，选定节点检测，核对公网 IP 后批准。</p></li>
 <li><b>发布模板</b><p>选择内置 CLIProxyAPI 或新建镜像模板，使用空闲代理试运行并发布。</p></li>
 <li><b>创建实例</b><p>使用与出口匹配的节点创建。绑定上游密钥，部署、验证推理并启用。</p></li>
 <li><b>开放调用</b><p>在调用密钥页面选择实例或分组，复制新密钥并使用“调用测试”。</p></li></ol><div class="snippet">${esc(location.origin)}/v1</div>`,
  );
}
export function testAPI() {
  dialog(
    "调用测试",
    note(
      S.session.lab
        ? "只返回演练响应。请先为可调用实例创建密钥。"
        : "请求将访问真实上游并可能消耗额度。",
    ) +
      input("key", "平台调用密钥", "sk-sd-…", "password") +
      select(
        "endpoint",
        "接口",
        Object.fromEntries(["/v1/models", ...endpoints].map((p) => [p, p])),
      ) +
      input("model", "模型", "查询模型列表时可留空", "text", "", false) +
      input("prompt", "消息", "", "text", "Reply OK", false) +
      '<pre class="output" hidden></pre>',
    "发送请求",
    async (v) => {
      const body =
        v.endpoint === "/v1/responses"
          ? { model: v.model, input: v.prompt }
          : {
              model: v.model,
              max_tokens: 64,
              messages: [{ role: "user", content: v.prompt }],
            };
      const r = await fetch(v.endpoint, {
        method: v.endpoint === "/v1/models" ? "GET" : "POST",
        headers: {
          Authorization: "Bearer " + v.key,
          "Content-Type": "application/json",
        },
        body: v.endpoint === "/v1/models" ? undefined : JSON.stringify(body),
      });
      const pre = $(".output");
      pre.hidden = false;
      pre.textContent =
        r.status +
        " · " +
        r.headers.get("X-Request-ID") +
        "\n" +
        JSON.stringify(await r.json(), null, 2);
      pre.scrollIntoView({ block: "nearest" });
    },
  );
}
