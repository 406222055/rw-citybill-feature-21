const api = {
  overview: "/api/overview",
  orders: "/api/orders",
  settlements: "/api/settlements",
  auditLogs: "/api/audit-logs",
  collections: "/api/collections",
  customerTerm: "/api/customer-term",
};

const stateText = {
  draft: "待结算",
  settled: "待收款",
  paid: "已收款",
  cancelled: "已取消",
};

const vehicleText = {
  bike: "电动车",
  van: "面包车",
  truck: "厢货",
};

const settlementStatusText = {
  unpaid: "待收款",
  paid: "已收款",
};

const auditActionText = {
  seed: "初始化",
  create: "创建订单",
  settle: "生成结算单",
  pay: "全额收款",
  partial_pay: "部分收款",
  cancel: "取消订单",
  overdue: "逾期标记",
  overdue_clear: "逾期解除",
  collection: "催收记录",
};

const money = (cent) => `¥${(cent / 100).toFixed(2)}`;
const moneyYuanToCent = (yuan) => Math.round(parseFloat(yuan || 0) * 100);

function fmtTime(value) {
  if (!value) return "-";
  return new Date(value).toLocaleString("zh-CN", { hour12: false });
}

function fmtDate(value) {
  if (!value) return "-";
  return new Date(value).toLocaleDateString("zh-CN");
}

function todayPlusDaysStr(days) {
  const d = new Date();
  d.setDate(d.getDate() + days);
  const yyyy = d.getFullYear();
  const mm = String(d.getMonth() + 1).padStart(2, "0");
  const dd = String(d.getDate()).padStart(2, "0");
  return `${yyyy}-${mm}-${dd}`;
}

function overdueDays(item) {
  if (!item.overdue) return 0;
  const base = item.overdueAt || item.dueDate;
  if (!base) return 0;
  return Math.max(0, Math.floor((Date.now() - new Date(base).getTime()) / 86400000));
}

function daysToDue(item) {
  if (!item.dueDate) return null;
  return Math.floor((new Date(item.dueDate).getTime() - Date.now()) / 86400000);
}

async function request(url, options = {}) {
  const res = await fetch(url, {
    headers: { "Content-Type": "application/json" },
    ...options,
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data.error || "请求失败");
  }
  return data;
}

let currentOrders = [];
let currentSettlements = [];
let gSettleOrderId = null;
let gPayOrderId = null;
let gDetailSettlementId = null;

async function loadAll() {
  const [overview, orders, settlements, logs] = await Promise.all([
    request(api.overview),
    request(api.orders),
    request(api.settlements),
    request(api.auditLogs),
  ]);
  currentOrders = orders;
  currentSettlements = settlements;
  renderStats(overview);
  renderAging(overview);
  renderOrders(orders);
  renderSettlements(settlements);
  renderAuditLogs(logs);
}

function renderStats(data) {
  const items = [
    ["订单总数", data.totalOrders, ""],
    ["待结应收", money(data.receivableFee), ""],
    ["已收金额", money(data.paidFee), ""],
    ["待收订单", data.settledOrders, ""],
    ["逾期单数/金额", `${data.overdueCount || 0} 单 / ${money(data.overdueFee || 0)}`, "overdue"],
    ["超30天逾期", `${data.overdueOver30Count || 0} 单 / ${money(data.overdueOver30Fee || 0)}`, "overdue30"],
  ];
  document.querySelector("#stats").innerHTML = items
    .map(([label, value, cls]) => `<div class="stat ${cls}"><span>${label}</span><strong>${value}</strong></div>`)
    .join("");
}

function renderAging(data) {
  const bars = [
    { key: "within7", label: "7天内到期/逾期", cls: "within7", amount: data.agingWithin7 || 0 },
    { key: "within30", label: "8-30天", cls: "within30", amount: data.agingWithin30 || 0 },
    { key: "over30", label: "逾期31-90天", cls: "over30", amount: data.agingOver30 || 0 },
    { key: "over90", label: "逾期90天以上", cls: "over90", amount: data.agingOver90 || 0 },
  ];
  document.querySelector("#agingBars").innerHTML = bars
    .map(
      (b) => `
      <div class="aging-bar ${b.cls}">
        <h5>${b.label}</h5>
        <div class="amount">${money(b.amount)}</div>
      </div>
    `,
    )
    .join("");
}

function renderOrders(orders) {
  document.querySelector("#orderCount").textContent = `${orders.length} 单`;
  document.querySelector("#orderRows").innerHTML = orders
    .map((order) => {
      const canSettle = order.status === "draft";
      const canPay = order.status === "settled";
      const canCancel = order.status === "draft" || order.status === "settled";
      return `
        <tr>
          <td>
            <strong>${order.orderNo}</strong>
            <div class="route">${fmtTime(order.createdAt)}</div>
          </td>
          <td>
            ${escapeHtml(order.customerName)}
            <div class="route">${vehicleText[order.vehicleType] || order.vehicleType}${order.urgent ? " / 加急" : ""}</div>
          </td>
          <td>
            ${escapeHtml(order.origin)}
            <div class="route">到 ${escapeHtml(order.destination)}，${order.distanceKm} km，${order.weightKg} kg</div>
          </td>
          <td>
            <div class="fee">${money(order.totalFee)}</div>
            <div class="route">基础 ${money(order.baseFee)} / 里程 ${money(order.distanceFee)} / 重量 ${money(order.weightFee)}</div>
          </td>
          <td><span class="tag ${order.status}">${stateText[order.status]}</span></td>
          <td>
            <div class="actions">
              ${canSettle ? `<button onclick="openSettleModal('${order.id}')">生成结算单</button>` : ""}
              ${canPay ? `<button class="secondary" onclick="openPayModal('${order.id}')">确认收款</button>` : ""}
              ${canCancel ? `<button class="warn" onclick="cancelOrder('${order.id}')">取消</button>` : ""}
            </div>
          </td>
        </tr>
      `;
    })
    .join("");
}

function renderSettlements(items) {
  const list = document.querySelector("#settlementList");
  if (items.length === 0) {
    list.innerHTML = `<p class="message">暂无结算单，点击订单"生成结算单"开始。</p>`;
    return;
  }
  list.innerHTML = items
    .map((item) => {
      const odDays = overdueDays(item);
      const dtd = daysToDue(item);
      const isOverdue30 = odDays > 30;
      const isOverdue = item.overdue;
      const warnDue = !isOverdue && dtd !== null && dtd <= 3 && item.status === "unpaid";
      const itemClass = isOverdue30 ? "overdue30" : isOverdue ? "overdue" : "";
      const dueRowClass = isOverdue || warnDue ? "warn" : "";

      let dueText = "";
      if (item.dueDate) {
        if (isOverdue) {
          dueText = `已逾期 ${odDays} 天`;
        } else if (dtd !== null && dtd < 0) {
          dueText = `到期：${fmtDate(item.dueDate)}`;
        } else if (dtd === 0) {
          dueText = `今天到期`;
        } else {
          dueText = `${dtd} 天后到期（${fmtDate(item.dueDate)}）`;
        }
      } else {
        dueText = "未设置到期日";
      }

      const tags = [];
      if (isOverdue30) tags.push(`<span class="tag overdue30">超30天</span>`);
      else if (isOverdue) tags.push(`<span class="tag overdue">逾期</span>`);
      tags.push(
        `<span class="tag ${item.status === "paid" ? "paid" : "settled"}">${item.status === "paid" ? "已收款" : "待收款"}</span>`,
      );

      return `
        <div class="item ${itemClass}" onclick="openDetailModal('${item.id}')">
          <div class="item-head">
            <span>${item.settlementNo}</span>
            <div class="item-tags">${tags.join("")}</div>
          </div>
          <p><strong>${escapeHtml(item.customerName)}</strong> · ${item.orderNo}</p>
          <div class="fee-row">
            <span>应收：<b>${money(item.receivableFee)}</b></span>
            <span>实收：<b>${money(item.paidFee || 0)}</b></span>
            <span class="out">欠：<b>${money(item.outstandingFee || item.receivableFee)}</b></span>
          </div>
          <div class="due-row ${dueRowClass}">
            <span>创建：${fmtTime(item.createdAt)}</span>
            <span>${dueText}</span>
          </div>
          ${item.remark ? `<p class="route">备注：${escapeHtml(item.remark)}</p>` : ""}
        </div>
      `;
    })
    .join("");
}

function renderAuditLogs(items) {
  const list = document.querySelector("#auditList");
  if (items.length === 0) {
    list.innerHTML = `<p class="message">暂无记录</p>`;
    return;
  }
  list.innerHTML = items
    .slice(0, 30)
    .map((item) => {
      const cls =
        item.action === "overdue" || item.action === "overdue_clear"
          ? "overdue"
          : item.action === "pay" || item.action === "partial_pay"
            ? "pay"
            : item.action === "collection"
              ? "collection"
              : "";
      return `
        <div class="timeline-item ${cls}">
          <div class="tl-head">
            <span class="tl-action">${auditActionText[item.action] || item.action}</span>
            <span>${fmtTime(item.createdAt)}</span>
          </div>
          <div class="tl-content">${escapeHtml(item.message)}</div>
        </div>
      `;
    })
    .join("");
}

function openModal(id) {
  const el = document.getElementById(id);
  if (el) el.classList.remove("hidden");
}

function closeModal(id) {
  const el = document.getElementById(id);
  if (el) el.classList.add("hidden");
}

async function openSettleModal(orderId) {
  gSettleOrderId = orderId;
  const order = currentOrders.find((o) => o.id === orderId);
  if (!order) return;
  const sum = document.getElementById("settleSummary");
  if (sum) sum.innerHTML = `
    <div class="s-title">${order.orderNo} · ${escapeHtml(order.customerName)}</div>
    <div class="s-fields">
      <span>线路：<b>${escapeHtml(order.origin)} → ${escapeHtml(order.destination)}</b></span>
      <span>应收：<b style="color:var(--blue)">${money(order.totalFee)}</b></span>
    </div>
  `;
  const dd = document.getElementById("settleDueDate");
  if (dd) dd.value = "";
  const td = document.getElementById("settleTermDays");
  if (td) {
    try {
      const ct = await request(`/api/customer-term?name=${encodeURIComponent(order.customerName)}`);
      if (ct.paymentTermDays > 0) {
        td.value = String(ct.paymentTermDays);
        const hint = document.getElementById("settleTermHint");
        if (hint) hint.textContent = `已使用客户「${order.customerName}」默认账期 ${ct.paymentTermDays} 天`;
      } else {
        td.value = "30";
        const hint = document.getElementById("settleTermHint");
        if (hint) hint.textContent = "该客户暂无历史账期，已默认 30 天";
      }
    } catch {
      td.value = "30";
    }
  }
  const rm = document.getElementById("settleRemark");
  if (rm) rm.value = "";
  openModal("settleModal");
}

document.getElementById("settleConfirmBtn")?.addEventListener("click", async () => {
  if (!gSettleOrderId) return;
  const dueDate = document.getElementById("settleDueDate")?.value?.trim() || "";
  const termDays = parseInt(document.getElementById("settleTermDays")?.value || "0", 10) || 0;
  const remark = document.getElementById("settleRemark")?.value?.trim() || "";
  try {
    await request(`/api/orders/${gSettleOrderId}/settle`, {
      method: "POST",
      body: JSON.stringify({ remark, dueDate, paymentTermDays: termDays }),
    });
    closeModal("settleModal");
    gSettleOrderId = null;
    await loadAll();
  } catch (err) {
    alert(err.message);
  }
});

function openPayModal(orderId) {
  gPayOrderId = orderId;
  const order = currentOrders.find((o) => o.id === orderId);
  const settlement = currentSettlements.find((s) => s.id === order?.settlementId);
  if (!order || !settlement) {
    alert("未找到关联结算单");
    return;
  }
  const outstanding = settlement.outstandingFee || settlement.receivableFee;
  const isOverdue = settlement.overdue;
  const odDays = overdueDays(settlement);

  const ps = document.getElementById("paySummary");
  if (ps) ps.innerHTML = `
    <div class="s-title">${settlement.settlementNo} · ${escapeHtml(order.customerName)}</div>
    <div class="s-fields">
      <span>应收：<b>${money(settlement.receivableFee)}</b></span>
      <span>已收：<b>${money(settlement.paidFee || 0)}</b></span>
      <span>尚欠：<b style="color:var(--red)">${money(outstanding)}</b></span>
      <span>状态：<b style="color:${isOverdue ? "var(--red)" : "var(--blue)"}">${isOverdue ? `逾期 ${odDays} 天` : "正常"}</b></span>
    </div>
  `;
  const pa = document.getElementById("payAmount");
  if (pa) pa.value = (outstanding / 100).toFixed(2);
  const pm = document.getElementById("payMethod");
  if (pm) pm.value = "bank";
  const ph = document.getElementById("payHint");
  if (ph) ph.textContent = isOverdue
    ? `注意：当前为逾期状态，全额收款后将自动解除逾期标记，并记录累计逾期 ${odDays} 天。`
    : "可输入小于欠款金额实现部分收款，剩余部分继续保留待收。";
  openModal("payModal");
}

document.getElementById("payConfirmBtn")?.addEventListener("click", async () => {
  if (!gPayOrderId) return;
  const amountStr = document.getElementById("payAmount")?.value || "0";
  const paidAmount = moneyYuanToCent(amountStr);
  const paymentMethod = document.getElementById("payMethod")?.value || "bank";
  if (paidAmount <= 0) {
    alert("请输入有效的收款金额");
    return;
  }
  try {
    const res = await request(`/api/orders/${gPayOrderId}/pay`, {
      method: "POST",
      body: JSON.stringify({ paymentMethod, paidAmount }),
    });
    if (res.overdueCleared) {
      alert(`收款成功，逾期标记已解除，累计逾期 ${res.overdueDays} 天。`);
    } else if (res.settlement && res.settlement.status !== "paid" && res.settlement.overdue) {
      alert(`部分收款成功，当前仍为逾期状态。`);
    }
    closeModal("payModal");
    gPayOrderId = null;
    await loadAll();
  } catch (err) {
    alert(err.message);
  }
});

async function openDetailModal(settlementId) {
  gDetailSettlementId = settlementId;
  try {
    const data = await request(`/api/settlements/${settlementId}/detail`);
    renderDetailPage(data);
    openModal("detailModal");
  } catch (err) {
    alert(err.message);
  }
}

function renderDetailPage(data) {
  const s = data.settlement;
  const odDays = overdueDays(s);
  const dtd = daysToDue(s);

  let dueStatus = "";
  let dueClass = "";
  if (s.dueDate) {
    if (s.overdue) {
      dueStatus = `已逾期 ${odDays} 天`;
      dueClass = "danger";
    } else if (dtd !== null && dtd <= 3) {
      dueStatus = `${dtd} 天内到期`;
      dueClass = "warn";
    } else {
      dueStatus = `${dtd} 天后到期`;
    }
  } else {
    dueStatus = "未设置";
  }

  let overdueRecord = "-";
  if (s.overdueDays > 0) {
    overdueRecord = s.overdue ? `逾期中，已记 ${s.overdueDays} 天` : `历史逾期 ${s.overdueDays} 天（已解除）`;
  } else if (s.overdue) {
    overdueRecord = `当前逾期 ${odDays} 天`;
  }

  const ds = document.getElementById("detailSettlement");
  if (!ds) return;
  ds.innerHTML = `
    <div class="settlement-detail">
      <div class="sd-head">
        <h3>${s.settlementNo}</h3>
        <div class="item-tags">
          ${s.overdue ? `<span class="tag ${odDays > 30 ? "overdue30" : "overdue"}">逾期</span>` : ""}
          <span class="tag ${s.status === "paid" ? "paid" : "settled"}">${s.status === "paid" ? "已收款" : "待收款"}</span>
        </div>
      </div>
      <div class="sd-grid">
        <div><div class="k">关联订单</div><div class="v">${s.orderNo}</div></div>
        <div><div class="k">客户</div><div class="v">${escapeHtml(s.customerName)}</div></div>
        <div><div class="k">应收金额</div><div class="v">${money(s.receivableFee)}</div></div>
        <div><div class="k">实收金额</div><div class="v">${money(s.paidFee || 0)}</div></div>
        <div><div class="k">欠款差额</div><div class="v ${s.outstandingFee > 0 ? "danger" : ""}">${money(s.outstandingFee || 0)}</div></div>
        <div><div class="k">到期日</div><div class="v ${dueClass}">${fmtDate(s.dueDate)} · ${dueStatus}</div></div>
        <div><div class="k">创建时间</div><div class="v">${fmtTime(s.createdAt)}</div></div>
        <div><div class="k">收款时间</div><div class="v">${fmtTime(s.paidAt)}</div></div>
        <div><div class="k">收款方式</div><div class="v">${s.paymentMethod || "-"}</div></div>
        <div><div class="k">逾期记录</div><div class="v ${s.overdue ? "danger" : ""}">${overdueRecord}</div></div>
        ${s.remark ? `<div style="grid-column:1/-1"><div class="k">备注</div><div class="v">${escapeHtml(s.remark)}</div></div>` : ""}
      </div>
    </div>
  `;

  renderCollectionTimeline(data.collections || []);
  renderDetailAuditLogs(data.auditLogs || []);
}

function renderCollectionTimeline(items) {
  const el = document.getElementById("collectionTimeline");
  if (!el) return;
  if (items.length === 0) {
    el.innerHTML = `<p class="message">暂无催收记录</p>`;
    return;
  }
  el.innerHTML = items
    .map(
      (c) => `
      <div class="timeline-item collection">
        <div class="tl-head">
          <span class="tl-action">催收记录</span>
          <span class="tl-operator">${escapeHtml(c.operator || "财务")}</span>
          <span>${fmtTime(c.createdAt)}</span>
        </div>
        <div class="tl-content">${escapeHtml(c.content)}</div>
      </div>
    `,
    )
    .join("");
}

function renderDetailAuditLogs(items) {
  const el = document.getElementById("detailAuditLogs");
  if (!el) return;
  if (items.length === 0) {
    el.innerHTML = `<p class="message">暂无操作记录</p>`;
    return;
  }
  el.innerHTML = items
    .map((item) => {
      const cls =
        item.action === "overdue" || item.action === "overdue_clear"
          ? "overdue"
          : item.action === "pay" || item.action === "partial_pay"
            ? "pay"
            : item.action === "collection"
              ? "collection"
              : "";
      return `
        <div class="timeline-item ${cls}">
          <div class="tl-head">
            <span class="tl-action">${auditActionText[item.action] || item.action}</span>
            <span>${fmtTime(item.createdAt)}</span>
          </div>
          <div class="tl-content">${escapeHtml(item.message)}</div>
        </div>
      `;
    })
    .join("");
}

document.getElementById("collectionForm")?.addEventListener("submit", async (e) => {
  e.preventDefault();
  if (!gDetailSettlementId) return;
  const content = document.getElementById("collectionContent")?.value?.trim() || "";
  const operator = document.getElementById("collectionOperator")?.value?.trim() || "财务";
  if (!content) {
    alert("请填写催收内容");
    return;
  }
  try {
    await request(`${api.collections}?settlementId=${encodeURIComponent(gDetailSettlementId)}`, {
      method: "POST",
      body: JSON.stringify({ content, operator }),
    });
    const el = document.getElementById("collectionContent");
    if (el) el.value = "";
    const data = await request(`/api/settlements/${gDetailSettlementId}/detail`);
    renderCollectionTimeline(data.collections || []);
    renderDetailAuditLogs(data.auditLogs || []);
    await loadAll();
  } catch (err) {
    alert(err.message);
  }
});

async function cancelOrder(id) {
  if (!window.confirm("确认取消该订单？")) return;
  try {
    await request(`/api/orders/${id}/cancel`, { method: "POST" });
    await loadAll();
  } catch (err) {
    alert(err.message);
  }
}

function escapeHtml(value) {
  return String(value ?? "")
    .replaceAll("&", "&amp;")
    .replaceAll("<", "&lt;")
    .replaceAll(">", "&gt;")
    .replaceAll('"', "&quot;")
    .replaceAll("'", "&#039;");
}

document.querySelector("#refreshBtn")?.addEventListener("click", loadAll);

document.querySelector("#orderForm")?.addEventListener("submit", async (event) => {
  event.preventDefault();
  const form = event.currentTarget;
  const formData = new FormData(form);
  const payload = {
    customerName: formData.get("customerName"),
    origin: formData.get("origin"),
    destination: formData.get("destination"),
    vehicleType: formData.get("vehicleType"),
    distanceKm: Number(formData.get("distanceKm")),
    weightKg: Number(formData.get("weightKg")),
    urgent: formData.get("urgent") === "on",
    remark: formData.get("remark"),
  };
  const msg = document.querySelector("#formMsg");
  try {
    await request(api.orders, { method: "POST", body: JSON.stringify(payload) });
    form.reset();
    form.vehicleType.value = "van";
    form.distanceKm.value = "12";
    form.weightKg.value = "180";
    msg.textContent = "订单已创建，费用已计算。";
    await loadAll();
  } catch (err) {
    msg.textContent = err.message;
  }
});

document.querySelectorAll(".modal").forEach((m) => {
  m.addEventListener("click", (e) => {
    if (e.target === m) {
      m.classList.add("hidden");
    }
  });
});

loadAll().catch((err) => {
  document.querySelector("#formMsg").textContent = err.message;
});

setInterval(() => {
  loadAll().catch(() => {});
}, 60000);
