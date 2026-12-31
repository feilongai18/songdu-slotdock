import { $, esc, api, labels } from "./core.js";
export function relationships(form, i, open = false) {
  if (
    ![
      "instances",
      "nodes",
      "templates",
      "proxies",
      "groups",
      "registries",
    ].includes(i.Kind)
  )
    return;
  const slot = document.createElement("details");
  slot.className = "related";
  const label = ["groups", "instances"].includes(i.Kind)
    ? "关联的调用密钥"
    : i.Kind === "registries"
      ? "引用模板"
      : "关联实例";
  slot.innerHTML = `<summary>${label}</summary><div class="connection-list"></div>`;
  const body = $(".dbody", form);
  body.insertBefore(slot, $("dl,.form-error", body));
  let page = 1,
    size = 10;
  const draw = async () => {
    const el = $(".connection-list", slot);
    try {
      const d = await api(
        "/console/related/" +
          i.ID +
          "?" +
          new URLSearchParams({ page, pageSize: size }),
      );
      el.innerHTML =
        d.rows
          .map(
            (x) =>
              `<div><b>${esc(x.Name)}</b><small>${esc(labels[x.Status] || x.Status)} · ${x.Active} 个在途</small></div>`,
          )
          .join("") +
        `<div class="pages-mini"><span>共 ${d.count} 条 · 第 ${page} 页</span><select aria-label="关联对象每页条数">${[10, 20, 50].map((n) => `<option value="${n}" ${n === size ? "selected" : ""}>${n} 条</option>`).join("")}</select><button type="button" ${page <= 1 ? "disabled" : ""}>‹</button><button type="button" ${d.count <= page * size ? "disabled" : ""}>›</button></div>`;
      const [prev, next] = el.querySelectorAll("button");
      prev.onclick = () => {
        page--;
        draw();
      };
      next.onclick = () => {
        page++;
        draw();
      };
      $("select", el).onchange = (e) => {
        size = Number(e.target.value);
        page = 1;
        draw();
      };
    } catch (e) {
      el.textContent = e.message;
    }
  };
  slot.ontoggle = () => {
    if (slot.open) draw();
  };
  slot.open = open;
}
