const els = {
  invariantStatus: document.getElementById("invariant-status"),
  balancesStrip: document.getElementById("balances-strip"),
  currencySelect: document.getElementById("currency-select"),
  telemetryStrip: document.getElementById("telemetry-strip"),
  alertsBanner: document.getElementById("alerts-banner"),
  entriesBody: document.getElementById("entries-body"),
  webhooksBody: document.getElementById("webhooks-body"),
  incidentsList: document.getElementById("incidents-list"),
  runsBody: document.getElementById("runs-body"),
  chaosOutput: document.getElementById("chaos-output"),
  timelinePanel: document.getElementById("timeline-panel"),
  timelinePid: document.getElementById("timeline-pid"),
  timelineBody: document.getElementById("timeline-body"),
  tabCountJournal: document.getElementById("tab-count-journal"),
  tabCountWebhooks: document.getElementById("tab-count-webhooks"),
  tabCountDrift: document.getElementById("tab-count-drift"),
  btnReconcile: document.getElementById("btn-reconcile"),
  btnReset: document.getElementById("btn-reset"),
  btnCloseTimeline: document.getElementById("btn-close-timeline"),
};

const ACCOUNT_LABELS = {
  whop_balance: "Whop balance",
  gross_sales: "Gross sales",
  fees: "Processing fees",
  refunds: "Refunds",
  disputes_held: "Disputes held",
  dispute_fees: "Dispute fees",
  paid_out: "Paid out",
  transfers: "Transfers",
};

const ACCOUNT_ORDER = [
  "whop_balance",
  "gross_sales",
  "fees",
  "refunds",
  "disputes_held",
  "paid_out",
  "dispute_fees",
  "transfers",
];

function esc(str) {
  return String(str ?? "")
    .replaceAll("&", "&amp;")
    .replaceAll("<", "&lt;")
    .replaceAll(">", "&gt;")
    .replaceAll('"', "&quot;");
}

function fmtTime(iso) {
  if (!iso) return "—";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "—";
  return d.toLocaleTimeString([], { hour12: false, hour: "2-digit", minute: "2-digit", second: "2-digit" });
}

function fmtAmount(decimalStr, currency) {
  const sym = currency === "USD" ? "$" : currency === "EUR" ? "€" : currency === "GBP" ? "£" : currency === "JPY" ? "¥" : "";
  if (!sym) return `${decimalStr} ${currency}`;
  if (String(decimalStr).startsWith("-")) {
    return `-${sym}${String(decimalStr).slice(1)}`;
  }
  return `${sym}${decimalStr}`;
}

async function fetchJSON(url, opts) {
  const res = await fetch(url, opts);
  const data = await res.json();
  if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
  return data;
}

function renderInvariants(inv) {
  if (inv.balanced) {
    els.invariantStatus.innerHTML =
      `<span class="dot dot-ok"></span>` +
      `<span>balanced · ${inv.entry_count} entries · sum = 0</span>`;
  } else {
    els.invariantStatus.innerHTML =
      `<span class="dot dot-err"></span>` +
      `<span style="color: var(--err)">unbalanced (${inv.unbalanced_entries} bad entries)</span>`;
  }
}

function renderBalances(balances) {
  if (!balances.length) {
    els.balancesStrip.innerHTML = `<div class="empty-cell">No ledger entries yet. Run a simulation below to generate signed webhooks.</div>`;
    return;
  }
  const sorted = [...balances].sort((a, b) => {
    const ia = ACCOUNT_ORDER.indexOf(a.code);
    const ib = ACCOUNT_ORDER.indexOf(b.code);
    return (ia === -1 ? 99 : ia) - (ib === -1 ? 99 : ib);
  });

  els.balancesStrip.innerHTML = sorted
    .map((b) => {
      const primary = b.code === "whop_balance" ? " primary" : "";
      const neg = b.minor < 0 && b.code === "whop_balance" ? " neg" : "";
      const label = ACCOUNT_LABELS[b.code] || b.code;
      return `
        <div class="bal-cell${primary}">
          <div class="bal-label">
            <span>${esc(label)}</span>
            <span class="bal-curr">${esc(b.currency)}</span>
          </div>
          <div class="bal-amount${neg}">${esc(fmtAmount(b.decimal, b.currency))}</div>
          <div class="bal-sub">${esc(b.kind)}</div>
        </div>`;
    })
    .join("");
}

function renderTelemetry(t) {
  const items = [
    ["Webhooks", t.receiver.received],
    ["Deduped", t.receiver.deduped],
    ["Superseded", t.applier.superseded],
    ["Parked", `${t.applier.parked} / ${t.applier.unparked} unparked`],
    ["Repairs", t.reconciler.repairs_posted],
    ["Ingest p99", `${t.receiver.p99_ms.toFixed(1)} ms`],
    ["Commit p99", `${t.applier.lag_p99_ms.toFixed(1)} ms`],
  ];
  els.telemetryStrip.innerHTML = items
    .map(
      ([lbl, val]) =>
        `<span class="tel-item"><span>${esc(lbl)}</span><span class="tel-val">${esc(val)}</span></span>`
    )
    .join("");
}

function renderEntries(entries) {
  els.tabCountJournal.textContent = entries.length;
  if (!entries.length) {
    els.entriesBody.innerHTML = `<tr><td colspan="5" class="empty-state">No journal entries yet.</td></tr>`;
    return;
  }
  els.entriesBody.innerHTML = entries
    .map((e) => {
      const isRepair = e.source === "reconciler";
      const srcTag = isRepair
        ? `<span class="tag tag-warn"><span class="dot dot-warn"></span>reconciler</span>`
        : `<span class="tag tag-muted">${esc(e.source)}</span>`;

      const payCell = e.payment_id
        ? `<button class="link-btn" data-pid="${esc(e.payment_id)}">${esc(e.payment_id)}</button>`
        : `<span class="mono" style="color:var(--muted)">${esc(e.entity_id)}</span>`;

      const postings = (e.postings || [])
        .map((p) => {
          const sign = p.minor > 0 ? "+" : "";
          const cls = p.minor > 0 ? "pos" : "neg";
          return `
            <div class="posting-row">
              <span class="posting-amt ${cls}">${sign}${esc(p.decimal)}</span>
              <span class="posting-acct">${esc(p.account)}</span>
            </div>`;
        })
        .join("");

      return `
        <tr>
          <td class="col-time">${esc(fmtTime(e.posted_at || e.occurred_at))}</td>
          <td>
            <div class="event-name">${esc(e.event_type)}</div>
            <div class="event-sub">${esc(e.idempotency_key)}</div>
          </td>
          <td>${payCell}</td>
          <td>${srcTag}</td>
          <td><div class="postings-list">${postings}</div></td>
        </tr>`;
    })
    .join("");

  els.entriesBody.querySelectorAll("[data-pid]").forEach((btn) => {
    btn.addEventListener("click", () => openTimeline(btn.dataset.pid));
  });
}

function renderDrift(d) {
  const openCount = (d.open_incidents || []).length;
  const webhooks = d.recent_webhooks || [];
  const runs = d.recent_runs || [];

  els.tabCountWebhooks.textContent = webhooks.length;
  els.tabCountDrift.textContent = openCount;

  if (openCount > 0) {
    els.alertsBanner.classList.remove("hidden");
    els.alertsBanner.innerHTML = d.open_incidents
      .map(
        (inc) => `
          <div class="alert-line ${inc.severity === "critical" ? "critical" : ""}">
            <span><strong>${esc(inc.kind)}</strong> — <code>${esc(inc.entity_id)}</code>${
              inc.ledger_minor != null ? ` (ledger ${inc.ledger_minor}, api ${inc.api_minor} ${esc(inc.currency)})` : ""
            }</span>
            <span class="mono">${esc(inc.severity)}</span>
          </div>`
      )
      .join("");
  } else {
    els.alertsBanner.classList.add("hidden");
    els.alertsBanner.innerHTML = "";
  }

  if (!openCount) {
    els.incidentsList.innerHTML = `<div class="empty-state">No open drift incidents or dispute alerts.</div>`;
  } else {
    els.incidentsList.innerHTML = d.open_incidents
      .map(
        (inc) => `
          <div class="alert-line ${inc.severity === "critical" ? "critical" : ""}" style="margin-bottom:6px;">
            <span><strong>${esc(inc.kind)}</strong> · <code>${esc(inc.entity_id)}</code>${
              inc.ledger_minor != null ? ` (ledger=${inc.ledger_minor}, api=${inc.api_minor} ${esc(inc.currency)})` : ""
            }</span>
            <span class="mono">${esc(inc.severity)}</span>
          </div>`
      )
      .join("");
  }

  if (!webhooks.length) {
    els.webhooksBody.innerHTML = `<tr><td colspan="5" class="empty-state">No webhooks received yet.</td></tr>`;
  } else {
    els.webhooksBody.innerHTML = webhooks
      .map((w) => {
        let dot = "dot-muted";
        let cls = "tag-muted";
        if (w.status === "applied") { dot = "dot-ok"; cls = "tag-ok"; }
        else if (w.status === "superseded_by_reconciler" || w.status === "parked") { dot = "dot-warn"; cls = "tag-warn"; }
        else if (w.status === "failed") { dot = "dot-err"; cls = "tag-err"; }

        return `
          <tr>
            <td class="col-time">${esc(fmtTime(w.received_at))}</td>
            <td class="mono">${esc(w.webhook_id)}</td>
            <td class="mono">${esc(w.event_type)}</td>
            <td class="mono" style="color:var(--muted)">${esc(w.entity_id || "—")}</td>
            <td><span class="tag ${cls}"><span class="dot ${dot}"></span>${esc(w.status)}</span></td>
          </tr>`;
      })
      .join("");
  }

  if (!runs.length) {
    els.runsBody.innerHTML = `<tr><td colspan="6" class="empty-state">No reconciliation runs recorded yet.</td></tr>`;
  } else {
    els.runsBody.innerHTML = runs
      .map((r) => {
        const dot = r.status === "ok" ? "dot-ok" : "dot-err";
        return `
          <tr>
            <td class="mono">#${r.run_id}</td>
            <td class="col-time">${esc(fmtTime(r.started_at))}</td>
            <td><span class="tag"><span class="dot ${dot}"></span>${esc(r.status)}</span></td>
            <td class="num">${r.entities_checked || 0}</td>
            <td class="num">${r.repairs_posted || 0}</td>
            <td class="num">${r.incidents_opened || 0}</td>
          </tr>`;
      })
      .join("");
  }
}

async function openTimeline(paymentID) {
  try {
    const data = await fetchJSON(`/api/v1/timeline/${encodeURIComponent(paymentID)}`);
    els.timelinePid.textContent = paymentID;
    els.timelineBody.innerHTML = data.entries
      .map((e) => {
        const legs = (e.postings || [])
          .map((p) => {
            const cls = p.minor > 0 ? "pos" : "neg";
            const sign = p.minor > 0 ? "+" : "";
            return `<span><span class="posting-amt ${cls}">${sign}${esc(p.decimal)}</span> ${esc(p.account)}</span>`;
          })
          .join("");
        return `
          <div class="timeline-entry">
            <div class="timeline-meta">
              <span class="mono">#${e.id} · ${esc(e.event_type)} · ${esc(e.source)}</span>
              <span class="mono">${esc(fmtTime(e.posted_at || e.occurred_at))}</span>
            </div>
            <div class="timeline-legs">${legs}</div>
          </div>`;
      })
      .join("");
    els.timelinePanel.classList.remove("hidden");
    els.timelinePanel.scrollIntoView({ behavior: "smooth", block: "nearest" });
  } catch (err) {
    alert(err.message);
  }
}

function renderChaosReport(rep) {
  els.chaosOutput.classList.remove("hidden");
  const steps = (rep.steps || [])
    .map((s) => `<div class="run-step"><span class="run-step-tag">${esc(s.step)}</span>${esc(s.detail)}</div>`)
    .join("");
  els.chaosOutput.innerHTML = `
    <div class="run-log-head">
      <span>${esc(rep.title)}</span>
      <span>${rep.duration_ms} ms · balanced=${rep.balanced}</span>
    </div>
    ${steps}`;
}

async function refreshAll() {
  const curr = els.currencySelect.value;
  const balURL = curr ? `/api/v1/balances?currency=${encodeURIComponent(curr)}` : "/api/v1/balances";
  try {
    const [bal, inv, entries, drift, tel] = await Promise.all([
      fetchJSON(balURL),
      fetchJSON("/api/v1/invariants"),
      fetchJSON("/api/v1/entries?limit=50"),
      fetchJSON("/api/v1/drift"),
      fetchJSON("/api/v1/telemetry"),
    ]);
    renderBalances(bal.balances);
    renderInvariants(inv);
    renderEntries(entries.entries);
    renderDrift(drift);
    renderTelemetry(tel);
  } catch (err) {
    console.error("refresh error:", err);
  }
}

// Tabs
document.querySelectorAll(".tab").forEach((tab) => {
  tab.addEventListener("click", () => {
    const target = tab.dataset.tab;
    document.querySelectorAll(".tab").forEach((t) => {
      const active = t.dataset.tab === target;
      t.classList.toggle("active", active);
      t.setAttribute("aria-selected", String(active));
    });
    document.querySelectorAll(".tab-panel").forEach((p) => {
      p.classList.toggle("hidden", p.id !== `panel-${target}`);
    });
  });
});

// Fault simulator buttons
document.querySelectorAll(".sim-btn").forEach((btn) => {
  btn.addEventListener("click", async () => {
    const scenario = btn.dataset.scenario;
    btn.disabled = true;
    btn.classList.add("running");
    try {
      const rep = await fetchJSON("/api/v1/chaos/run", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ scenario }),
      });
      renderChaosReport(rep);
      await refreshAll();
    } catch (err) {
      alert(err.message);
    } finally {
      btn.disabled = false;
      btn.classList.remove("running");
    }
  });
});

els.btnReconcile.addEventListener("click", async () => {
  els.btnReconcile.disabled = true;
  try {
    await fetchJSON("/api/v1/reconcile", { method: "POST" });
    await refreshAll();
  } catch (err) {
    alert(err.message);
  } finally {
    els.btnReconcile.disabled = false;
  }
});

els.btnReset.addEventListener("click", async () => {
  els.btnReset.disabled = true;
  try {
    await fetchJSON("/api/v1/chaos/reset", { method: "POST" });
    els.chaosOutput.classList.add("hidden");
    els.timelinePanel.classList.add("hidden");
    await refreshAll();
  } catch (err) {
    alert(err.message);
  } finally {
    els.btnReset.disabled = false;
  }
});

els.btnCloseTimeline.addEventListener("click", () => {
  els.timelinePanel.classList.add("hidden");
});

els.currencySelect.addEventListener("change", refreshAll);

refreshAll();
setInterval(refreshAll, 5000);
