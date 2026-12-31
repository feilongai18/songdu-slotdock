import { product, api, time, dialog, toast, icon, esc } from "./core.js";
export async function systemPanel(root) {
  const v = await api("/console/settings");
  const p = v.policy;
  const row = (n, v) =>
    `<div class="setting-row"><span>${n}</span><b>${esc(v)}</b></div>`;
  root.innerHTML = `<div class="settings-grid">
 <section class="card prefs"><h2>${icon("Server")} 服务状态</h2>
 ${row("项目名称", product)}${row("控制台版本", v.version)}${row("节点控制协议", v.protocol)}
 ${row("最近一次备份", v.lastBackup ? time(v.lastBackup) + " 北京时间" : "尚未备份")}
 <p>数据库快照与数据卷独立保存。恢复只写入新目录，历史密钥默认失效。</p>
 <button data-goto="backups">管理备份 ${icon("ArrowRight", 15)}</button></section>
 <section class="card prefs"><h2>${icon("ShieldCheck")} 授权与访问</h2>
 ${row("管理会话闲置有效期", "30 分钟")}${row("两步验证码", v.mfa ? "已启用" : "未配置")}
 ${row("模板发布权限", v.publish ? "本机管理员" : "发布已关闭")}${row("Codex OAuth", v.oauth ? "已开放" : "未开放")}
 <p>这些权限由中心启动环境控制。配置说明见项目 README。代理密码、节点凭据与调用密钥不会在此显示。</p></section>
 <section class="card prefs"><h2>${icon("Database")} 记录保留与归档</h2>
 ${row("自动归档", p.Enabled ? "已开启" : "已关闭")}${row("调用记录", p.Requests + " 天")}${row("审计日志", p.Audit + " 天")}
 <p>自动归档仅将过期记录移到归档视图。关闭策略会恢复显示全部历史。</p><button id="retention">调整保留期</button></section>
 <section class="card prefs"><h2>${icon("Network")} 节点与出口</h2>
 ${row("默认心跳间隔", "8 秒")}${row("节点离线阈值", "30 秒")}${row("出口核验有效期", "90 秒")}${row("IPv6 外联", "禁用")}
 <p>手动维护或身份冲突后须复核节点。实例网络不允许代理失效后直连。</p></section>
 </div>`;
  root.querySelector("#retention").onclick = () =>
    dialog(
      "调整记录保留期",
      `<label>调用明细天数<input type="number" min="1" max="3650" name="Requests" required value="${p.Requests}"></label><label>审计日志天数<input name="Audit" type="number" min="1" max="3650" required value="${p.Audit}"></label><label>归档策略<select name="Enabled"><option value="0">关闭</option><option value="1" ${p.Enabled ? "selected" : ""}>自动归档过期记录</option></select></label><div class="note">仅影响记录显示范围，数据可恢复。不会清除日志、账号或密钥。</div>`,
      "确认调整",
      async (f) => {
        await api("/console/settings", {
          Policy: {
            Enabled: f.Enabled === "1",
            Requests: +f.Requests,
            Audit: +f.Audit,
          },
          Confirm: true,
        });
        document.querySelector("dialog").close();
        toast("保留策略已保存");
        await systemPanel(root);
      },
    );
}
