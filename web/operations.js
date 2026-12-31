import { $, esc, api, dialog, toast, state as S, time, icon } from "./core.js";
import { relationships } from "./relations.js";
import { refresh } from "./app.js";
import {
  wirePickers,
  pick,
  finish,
  create,
  input,
  pair,
  note,
} from "./forms.js";

export const extra = {
  models: "可用模型",
  rekey: "上游密钥续期",
  rename: "修改信息",
  editProxy: "编辑代理",
  editTemplate: "编辑草稿",
  recover: "恢复归档",
  remove: "移入归档",
  approveRegistry: "批准仓库",
  disableRegistry: "停用仓库",
  quarantine: "安全隔离",
  members: "调整成员",
  oauth: "账号授权",
  identity: "核对身份",
  refreshAuth: "刷新授权",
  logs: "运行诊断",
  migrate: "迁移节点",
  snapshot: "创建快照",
  rebuild: "重建",
  resize: "调整资源",
  reproxy: "更换出口",
  upgrade: "升级版本",
  rollback: "恢复快照",
  checknode: "检测连接",
  renewCert: "轮换证书",
  reconcile: "核对两端",
  jump: "关联记录",
  fromHere: "从此创建",
  nodePolicy: "节点策略",
  upgradeAgent: "更新节点服务",
  resumeNode: "重新登记",
};
export function more(i) {
  if (i.Status === "working") return [];
  if (i.Status === "archived")
    return ["instances", "templates", "proxies"].includes(i.Kind)
      ? ["recover"]
      : [];
  switch (i.Kind) {
    case "instances": {
      const a = ["rename", "jump"];
      if (
        i.Auth === "oauth" &&
        ["running", "ready", "paused", "isolated"].includes(i.Status)
      )
        a.push(
          ...(i.Identity
            ? ["identity", "refreshAuth", "oauth"]
            : ["oauth", "identity"]),
        );
      if (
        ["running", "ready", "paused", "isolated", "stopped"].includes(i.Status)
      )
        a.push(
          "logs",
          "snapshot",
          "upgrade",
          "rollback",
          "reproxy",
          "resize",
          "migrate",
          "rebuild",
        );
      if (i.Mode === "api" && i.Verified) a.push("models");
      if (i.Auth === "api" && i.Mask && i.Runtime) a.push("rekey");
      return a;
    }
    case "templates":
      return [
        ...(!i.Builtin && ["draft", "error", "tested"].includes(i.Status)
          ? ["editTemplate"]
          : []),
        ...(i.Status === "published" ? ["fromHere", "quarantine"] : []),
        ...(!i.Builtin ? ["remove"] : []),
        "jump",
      ];
    case "nodes":
      return i.Status === "retired"
        ? ["resumeNode"]
        : ["online", "locked", "maintenance"].includes(i.Status)
          ? [
              "checknode",
              "nodePolicy",
              ...(i.Offer && i.Status === "maintenance"
                ? ["upgradeAgent"]
                : []),
              ...(i.Identity ? ["renewCert"] : []),
              ...(i.Status === "online" ? ["fromHere"] : []),
              "rename",
              "jump",
            ]
          : [];
    case "proxies":
      return ["editProxy", "rename", "remove", "jump"];
    case "groups":
      return ["members", "rename"];
    case "registries":
      return [i.Status === "active" ? "disableRegistry" : "approveRegistry"];
    case "tasks":
      return i.Stage !== "已核对" &&
        ["uncertain", "error"].includes(i.Status) &&
        !["proxy", "trial"].includes(i.Reason)
        ? ["reconcile"]
        : [];
    case "keys":
      return i.Status === "revoked" ? [] : ["rename", "jump"];
    default:
      return [];
  }
}
const hints = {
  upgradeAgent:
    "当前节点已预置候选文件。将更新节点进程，超时后恢复旧版。业务容器版本不变。",
  recover:
    "恢复后保持停止。必须复核原账号、出口与模型。旧密钥需重新启用，分组需重新授权。",
  remove:
    "确认归档这 1 个对象。存在关联实例或快照时会阻止操作。仅归档，不销毁容器数据。",
  quarantine:
    "将暂停这份模板的现有实例，并向节点下发停机命令。请先检查影响范围。此版本不再允许发布。",
  reconcile:
    "尝试确认源端、目标端均已停止。成功后仅保留原版本的运行资格，并等待手动启动。",
  approveRegistry:
    "仅批准你信任的镜像来源。该仓库的凭证只在拉取镜像时提供给目标节点。",
  renewCert:
    "批准节点在下一次心跳更换客户端证书。请重新启动该节点服务以加载新证书。",
  resumeNode: "生成一次性登记凭据。重连前请核对原节点、身份与遗留容器。",
};
const revisions = [
  "rekey",
  "migrate",
  "reproxy",
  "upgrade",
  "rebuild",
  "resize",
  "snapshot",
  "rollback",
];
export async function moreAction(op, i) {
  if (op === "editTemplate") return create("templates", i, true);
  if (op === "editProxy") return create("proxies", i, true);
  if (op === "fromHere") return create("instances", { prefill: i });
  if (op === "jump") {
    $("#dialog").close();
    const field = {
      instances: "Target",
      keys: "Owner",
      templates: "Template",
      nodes: "Node",
      proxies: "Proxy",
    }[i.Kind];
    location.hash = "calls?" + new URLSearchParams({ [field]: i.ID });
    return;
  }
  if (["logs", "checknode", "identity", "refreshAuth"].includes(op)) {
    const auth = op === "identity" || op === "refreshAuth";
    const r = await api(auth ? "/console/oauth" : "/console/operate", {
      Action: op === "refreshAuth" ? "refresh" : op,
      Item: { ID: i.ID },
    });
    dialog(
      extra[op],
      `<pre class="output">${esc(r.Report || r.status || "已完成")}</pre>` +
        (auth ? note("账号核验后需重新验证推理并手动启用。") : ""),
    );
    return refresh();
  }
  if (op === "oauth") {
    if (i.Identity)
      return dialog(
        "重新授权",
        note("将暂停当前实例。必须由原账号重新授权，身份变化时保持隔离。"),
        "继续",
        () => authorize(i),
      );
    return authorize(i);
  }
  const info = await api("/console/impact/" + i.ID);
  let body = `<div class="impact"><b>${esc(i.Name)}</b><p>在途请求 ${info.active} · 关联实例 ${info.members} · 关联密钥 ${info.keys}</p></div>`;
  if (op === "rekey")
    body +=
      note("请确认新密钥仍属原账号。原凭据掩码 " + esc(i.Mask)) +
      input("Upstream", "同账号新 API Key", "", "password") +
      input("Expected", "再次输入原掩码", "含掩码前缀");
  if (op === "models")
    body +=
      `<div class="checks">${(i.Models || []).map((m) => `<label><input type="checkbox" name="available" value="${esc(m)}" ${!i.Checks?.length || i.Checks.includes(m) ? "checked" : ""}>${esc(m)}</label>`).join("")}</div>` +
      note("取消勾选后，所有密钥将立即失去对该实例此模型的调用权限。");
  if (op === "rename")
    body +=
      input("Name", "名称", "", "text", i.Name) +
      input("Comment", "备注", "", "text", i.Comment, false);
  if (op === "members")
    body +=
      pick("Member", "instances", "添加成员") +
      '<div class="tags" id="chosen"></div>' +
      note("确认授权范围变化。移出的实例无法继续原有会话。");
  if (op === "nodePolicy")
    body +=
      pair(
        input("ReserveCPU", "预留 CPU 核数", "", "number", i.ReserveCPU),
        input("ReserveMB", "预留内存 MiB", "", "number", i.ReserveMB),
      ) +
      input("Label", "自动分配标签", "", "text", i.Label, false) +
      input(
        "Hosts",
        "允许模板编号",
        "逗号分隔，留空不限",
        "text",
        i.Hosts?.join(","),
        false,
      );
  if (op === "migrate")
    body +=
      pick("Node", "nodes", "目标节点", "online") +
      pick("Proxy", "proxies", "目标出口（可沿用原出口）", "free");
  if (op === "reproxy")
    body += pick("Proxy", "proxies", "替换为已核验出口", "free");
  if (op === "upgrade")
    body += pick("Template", "templates", "目标版本", "published");
  if (op === "rollback")
    body += pick("Previous", "snapshots", "选择该实例的备份版本", "ok");
  if (op === "resize")
    body +=
      pair(
        input("CPU", "CPU 核数", "", "number", i.CPU),
        input("Memory", "内存 MiB", "", "number", i.Memory),
      ) + input("Limit", "最大并发", "", "number", i.Limit);
  if (revisions.includes(op)) {
    body += note(
      "停止接收新请求，等待在途请求结束，再停机并备份。将复核身份、出口及已启用模型，可能消耗模型额度。迁移与升级失败会尝试恢复源端。不能确认停机时保持隔离。",
    );
    body +=
      '<div class="checks"><label><input type="checkbox" name="ack" required>我已确认中断和验证范围</label></div>';
  }
  if (hints[op]) body += note(hints[op]);
  const members = new Set(i.Members || []);
  const task = crypto.randomUUID();
  const form = dialog(extra[op], body, "确认" + extra[op], async (v) => {
    const obj = { ID: i.ID, Updated: i.Updated };
    for (const k of [
      "Node",
      "Template",
      "Proxy",
      "Previous",
      "Name",
      "Comment",
      "Label",
    ])
      if (v[k]) obj[k] = v[k];
    for (const k of ["CPU", "Memory", "Limit", "ReserveCPU", "ReserveMB"])
      if (v[k]) obj[k] = Number(v[k]);
    if (v.Hosts)
      obj.Hosts = v.Hosts.split(",")
        .map((x) => x.trim())
        .filter(Boolean);
    if (op === "models") obj.Checks = new FormData(form).getAll("available");
    if (op === "migrate" && v.Node === i.Node)
      throw Error("请选择不同的目标节点");
    if (op === "members") obj.Members = [...members];
    const res = await api(
      op === "reconcile" || op === "quarantine"
        ? "/console/operate"
        : "/console/change",
      {
        Action: op,
        Expected: v.Expected || i.Offer,
        Secret: { Upstream: v.Upstream },
        Item: obj,
        Confirm: true,
        RequestID: task,
      },
    );
    if (res.item) return finish(res);
    $("#dialog").close();
    toast("处理完成");
    await refresh();
  });
  if (op === "rollback") $(".picker", form).dataset.scope = i.ID;
  if (op === "migrate") form.Proxy.required = false;
  if (op === "members") {
    const render = () => {
      $("#chosen").innerHTML = [...members]
        .map(
          (id) =>
            `<button data-out="${esc(id)}" type="button">${esc(id)} ×</button>`,
        )
        .join("");
      form.Member.required = false;
    };
    render();
    form.Member.onchange = () => {
      if (form.Member.value) members.add(form.Member.value);
      render();
    };
    $("#chosen").onclick = (e) => {
      members.delete(e.target.dataset.out);
      render();
    };
  }
  wirePickers(form);
  if (
    [
      "remove",
      "quarantine",
      "members",
      "migrate",
      "rollback",
      "upgrade",
      "disableRegistry",
    ].includes(op)
  )
    relationships(form, i, true);
}
async function authorize(i) {
  const post = (Action, Expected = "", Callback = "") =>
    api("/console/oauth", {
      Action,
      Expected,
      Callback,
      Confirm: true,
      Item: { ID: i.ID },
    });
  const d = await post("begin");
  const start = d.sample
    ? note("演练环境已提供模拟回调。不会打开服务商或使用真实账号。")
    : `<p><a class="authlink" href="${esc(d.url)}" target="_blank" rel="noreferrer">在官方页面完成登录 ↗</a></p>`;
  let form = dialog(
    "授权 · " + i.Name,
    start +
      note(
        "仅限账号本人操作。授权完成后若浏览器停在本地回调页面，将完整回调地址粘贴到此处，不要发送给他人。有效至 " +
          time(d.expires),
      ) +
      input(
        "cb",
        "回调地址",
        "http://localhost:1455/auth/callback…",
        "text",
        d.sample || "",
      ) +
      '<p id="oauthstate"></p>',
    "提交并核验",
    async (v) => {
      await post("finish", d.nonce, v.cb);
      form.cb.value = "";
      form.cb.disabled = true;
      const until = d.expires;
      while (Date.now() < until && form.isConnected && $("#dialog").open) {
        $("#oauthstate").textContent = "正在核验账号归属…";
        let result = await post("status", d.nonce);
        if (result.status === "ok") {
          form.done = true;
          $("#dialog").close();
          toast("授权已完成，请验证推理");
          await refresh();
          return;
        }
        await new Promise((r) => setTimeout(r, 1500));
      }
      if (form.isConnected) throw Error("授权已结束，请重新发起");
    },
  );
  $("#dialog").addEventListener(
    "close",
    async () => {
      if (!form.done)
        try {
          await post("cancel", d.nonce);
          await refresh();
        } catch (e) {
          toast(e.message);
        }
    },
    { once: true },
  );
}
export async function metrics(by = "node", page = 1) {
  const data = await api(
    "/console/metrics?" + new URLSearchParams({ by, page, pageSize: 10 }),
  );
  const tab = {
    node: "节点",
    template: "模板",
    instance: "实例",
    model: "模型",
    key: "调用密钥",
  };
  const table = `<div class="tags">${Object.keys(tab)
    .map(
      (k) =>
        `<button type="button" data-metric="${k}" class="${k === by ? "primary" : ""}">${tab[k]}</button>`,
    )
    .join(
      "",
    )}</div><div class="scroll"><table><thead><tr><th>${tab[by]}</th><th>成功 / 总数</th><th>拒绝</th><th>Token</th><th>未知</th><th>P50 / P95</th></tr></thead><tbody>${data.rows.map((m) => `<tr><td>${esc(m.Label || "未分配")}</td><td>${m.Success} / ${m.Requests}</td><td>${m.Denied}</td><td>${m.Tokens}</td><td>${m.Unknown}</td><td>${m.P50} / ${m.P95} ms</td></tr>`).join("")}</tbody></table></div><div class="tags"><button type="button" data-offset="-1" ${page === 1 ? "disabled" : ""}>上一页</button>${page} / ${Math.max(1, Math.ceil(data.count / 10))}<button type="button" data-offset="1" ${page * 10 >= data.count ? "disabled" : ""}>下一页</button></div>`;
  const form = dialog("近 24 小时用量与成功请求延迟", table, "", null, true);
  form.onclick = (e) => {
    const d = e.target.dataset;
    if (d.metric) metrics(d.metric);
    if (d.offset) metrics(by, page + Number(d.offset));
  };
}
export function backup() {
  dialog(
    "创建管理数据备份",
    note(
      "保存加密的数据库快照，包含模板配置、绑定、历史和审计。实例数据卷请在实例详情中单独创建快照。恢复仅写入新目录并停用旧访问权限。",
    ),
    "创建备份",
    async () => {
      await api("/console/operate", { Action: "backup" });
      $("#dialog").close();
      await refresh();
      toast("管理数据已备份");
    },
  );
}
