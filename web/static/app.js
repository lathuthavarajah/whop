const els = {
  invariantPill: document.getElementById("invariant-pill"),
  balancesGrid: document.getElementById("balances-grid"),
  currencySelect: document.getElementById("currency-select"),
  telemetryStrip: document.getElementById("telemetry-strip"),
  entriesBody: document.getElementById("entries-body"),
  entryCount: document.getElementById("entry-count"),
  incidentsList: document.getElementById("incidents-list"),
  webhooksBody: document.getElementById("webhooks-body"),
  driftSummary: document.getElementById("drift-summary"),
  chaosOutput: document.getElementById("chaos-output"),
  timelineCard: document.getElementById("timeline-card"),
  timelinePid: document.getElementById("timeline-pid"),
  timelineBody: document.getElementById("timeline-body"),
  btnReconcile: document.getElementById("btn-reconcile"),
  btnReset: document.getElementById("btn-reset"),
  btnCloseTimeline: document.getElementById("btn-close-timeline"),
};

function esc(str) {
  return String(str ?? "")
    .replaceAll("&", "&amp;")
    .replaceAll("<", "&lt;")
    .replaceAll(">", "&gt;")
    .replaceAll('"', "&quot;");
}

async function fetchJSON(url, opts) {
  const res = await fetch(url, opts);
  const data = await res.json();
  if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
  return data;
}

function renderBalances(balances) {
  if (!balances.length) {
    els.balancesGrid.innerHTML = `<p class="muted">No postings yet. Run a Chaos Sandbox Lab scenario above to generate signed webhook traffic.</p>`;
    return;
  }
  els.balancesGrid.innerHTML = balances
    .map((b) => {
      const hub = b.code === "whop_balance" ? " hub" : "";
      const neg = b.minor < 0 && b.code === "whop_balance" ? " neg" : "";
      return `
        <div class="bal-card${hub}">
          <div class="bal-code">${esc(b.code)} · ${esc(b.currency)}</div>
          <div class="bal-val${neg}">${esc(b.decimal)} ${esc(b.currency)}</div>
          <div class="bal-kind">${esc(b.kind)}</div>
        </div>`;
    })
    .join("");
}

function renderInvariants(inv) {
  if (inv.balanced) {
    els.invariantPill.className = "pill pill-ok";
    els.invariantPill.textContent = `sum(postings) = 0 · ${inv.entry_count} entries`;
  } else {
    els.invariantPill.className = "pill pill-err";
    els.invariantPill.textContent = `UNBALANCED (${inv.unbalanced_entries} bad entries)`;
  }
}

function renderTelemetry(t) {
  const items = [
    ["Webhooks in", t.receiver.received],
    ["Deduped (L1)", t.receiver.deduped],
    ["Superseded (L2)", t.applier.superseded],
    ["Parked / Unparked", `${t.applier.parked} / ${t.applier.unparked}`],
    ["Repairs posted", t.reconciler.repairs_posted],
    ["Ingest p50 / p99", `${t.receiver.p50_ms.toFixed(2)} / ${t.receiver.p99_ms.toFixed(2)} ms`],
    ["Commit lag p99", `${t.applier.lag_p99_ms.toFixed(2)} ms`],
  ];
  els.telemetryStrip.innerHTML = items
    .map(
      ([lbl, val]) => `
        <div class="metric-item">
          <span class="metric-lbl">${esc(lbl)}</span>
          <span class="metric-val">${esc(val)}</span>
        </div>`
    )
    .join("");
}

function renderEntries(entries) {
  els.entryCount.textContent = `${entries.length} entries`;
  if (!entries.length) {
    els.entriesBody.innerHTML = `<tr><td colspan="4" class="muted">No journal entries yet.</td></tr>`;
    return;
  }
  els.entriesBody.innerHTML = entries
    .map((e) => {
      const srcClass = e.source === "reconciler" ? "pill-warn" : "pill-neutral";
      const payCell = e.payment_id
        ? `<button class="link-btn" data-pid="${esc(e.payment_id)}">${esc(e.payment_id)}</button>`
        : `<span class="mono muted">${esc(e.entity_id)}</span>`;
      const postings = (e.postings || [])
        .map((p) => {
          const sign = p.minor > 0 ? "+" : "";
          const cls = p.minor > 0 ? "pos" : "neg-txt";
          return `<div class="posting-line"><span class="${cls}">${sign}${esc(p.decimal)}</span> ${esc(p.account)}</div>`;
        })
        .join("");
      return `
        <tr>
          <td><div class="mono">${esc(e.event_type)}</div><div class="muted mono">${esc(e.idempotency_key)}</div></td>
          <td>${payCell}</td>
          <td><span class="pill ${srcClass}">${esc(e.source)}</span></td>
          <td>${postings}</td>
        </tr>`;
    })
    .join("");

  els.entriesBody.querySelectorAll("[data-pid]").forEach((btn) => {
    btn.addEventListener("click", () => openTimeline(btn.dataset.pid));
  });
}

function renderDrift(d) {
  els.driftSummary.textContent = `${d.open_incidents.length} open · ${d.parked_count} parked · ${d.repairs_posted_total} repaired`;
  if (!d.open_incidents.length) {
    els.incidentsList.innerHTML = `<p class="muted">No open drift incidents or dispute alerts.</p>`;
  } else {
    els.incidentsList.innerHTML = d.open_incidents
      .map(
        (inc) => `
          <div class="incident-row ${inc.severity === "critical" ? "critical" : ""}">
            <strong>${esc(inc.kind)}</strong> · <span class="mono">${esc(inc.entity_id)}</span>
            ${inc.ledger_minor != null ? ` (ledger=${inc.ledger_minor}, api=${inc.api_minor} ${esc(inc.currency)})` : ""}
          </div>`
      )
      .join("");
  }

  if (!d.recent_webhooks.length) {
    els.webhooksBody.innerHTML = `<tr><td colspan="3" class="muted">No webhooks received yet.</td></tr>`;
    return;
  }
  els.webhooksBody.innerHTML = d.recent_webhooks
    .map((w) => {
      let cls = "pill-neutral";
      if (w.status === "applied") cls = "pill-ok";
      else if (w.status === "superseded_by_reconciler" || w.status === "parked") cls = "pill-warn";
      else if (w.status === "failed") cls = "pill-err";
      return `
        <tr>
          <td class="mono">${esc(w.webhook_id)}</td>
          <td class="mono">${esc(w.event_type)}</td>
          <td><span class="pill ${cls}">${esc(w.status)}</span></td>
        </tr>`;
    })
    .join("");
}

async function openTimeline(paymentID) {
  try {
    const data = await fetchJSON(`/api/v1/timeline/${encodeURIComponent(paymentID)}`);
    els.timelinePid.textContent = paymentID;
    els.timelineBody.innerHTML = data.entries
      .map((e) => {
        const legs = (e.postings || [])
          .map((p) => `${p.minor > 0 ? "DR +" : "CR "}${p.decimal} ${p.currency} ${p.account}`)
          .join("  |  ");
        return `
          <div class="bal-card">
            <div class="bal-code">#${e.id} · ${esc(e.event_type)} · source=${esc(e.source)} · ${esc(e.idempotency_key)}</div>
            <div class="mono" style="margin-top:6px;">${esc(legs)}</div>
          </div>`;
      })
      .join("");
    els.timelineCard.classList.remove("hidden");
    els.timelineCard.scrollIntoView({ behavior: "smooth", block: "nearest" });
  } catch (err) {
    alert(err.message);
  }
}

function renderChaosReport(rep) {
  els.chaosOutput.classList.remove("hidden");
  const steps = (rep.steps || [])
    .map((s) => `<div class="chaos-step">[${esc(s.step)}] ${esc(s.detail)}</div>`)
    .join("");
  els.chaosOutput.innerHTML = `
    <div class="chaos-log-head">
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

document.querySelectorAll(".chaos-btn").forEach((btn) => {
  btn.addEventListener("click", async () => {
    const scenario = btn.dataset.scenario;
    btn.disabled = true;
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
    els.timelineCard.classList.add("hidden");
    await refreshAll();
  } catch (err) {
    alert(err.message);
  } finally {
    els.btnReset.disabled = false;
  }
});

els.btnCloseTimeline.addEventListener("click", () => {
  els.timelineCard.classList.add("hidden");
});

els.currencySelect.addEventListener("change", refreshAll);

refreshAll();
setInterval(refreshAll, 5000);
