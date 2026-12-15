"use strict";
// Aba Métricas: números do período, gráficos (SVG feito à mão, sem bibliotecas)
// e a tabela por servidor. Usa h, $, api, fmtBytes etc. do app.js.

const SVG_NS = "http://www.w3.org/2000/svg";
const MAX_SERIES = 6; // a partir do 7º servidor, junta em "Outros"
const RANGES = {
  "1h": { label: "1 hora", tick: 10 * 60 },
  "24h": { label: "24 horas", tick: 4 * 3600 },
  "7d": { label: "7 dias", tick: 24 * 3600 },
};

const metricsState = { range: "1h", data: null, timer: null, charts: [] };

function svg(tag, attrs = {}) {
  const el = document.createElementNS(SVG_NS, tag);
  for (const [k, v] of Object.entries(attrs)) if (v != null) el.setAttribute(k, v);
  return el;
}

const seriesColor = (i) => (i < MAX_SERIES ? `var(--series-${i + 1})` : "var(--series-other)");
const fmtInt = (n) => Math.round(n).toLocaleString("pt-BR");
const fmtRate = (n) => `${fmtBytes(n)}/s`;

function fmtTick(t, range) {
  const d = new Date(t * 1000);
  if (range === "7d") return d.toLocaleDateString("pt-BR", { weekday: "short", day: "2-digit" }).replace(".", "");
  return d.toLocaleTimeString("pt-BR", { hour: "2-digit", minute: "2-digit" });
}
function fmtWhen(t, step) {
  const d = new Date(t * 1000);
  const opts = step >= 3600
    ? { weekday: "short", day: "2-digit", hour: "2-digit", minute: "2-digit" }
    : { hour: "2-digit", minute: "2-digit", second: step < 60 ? "2-digit" : undefined };
  return d.toLocaleString("pt-BR", opts);
}

// Escala "bonita" para o eixo y: 0..topo em 3-5 passos redondos (1, 2 ou 5 × 10ⁿ).
// Bytes escolhem antes a unidade (B, KB, MB...) para os passos caírem redondos nela.
function niceScale(max, bytes) {
  if (!(max > 0)) max = 1;
  let unit = 1;
  if (bytes) while (max / unit >= 1024) unit *= 1024;
  const m = max / unit, raw = m / 4;
  let step = Math.pow(10, Math.floor(Math.log10(raw)));
  for (const k of [1, 2, 5, 10]) {
    if (step * k >= raw) { step *= k; break; }
  }
  if (step < 1 && unit === 1) step = 1; // contagens e B/s não têm fração
  const n = Math.max(1, Math.ceil(m / step - 1e-9));
  const ticks = [];
  for (let i = 0; i <= n; i++) ticks.push(i * step * unit);
  return { top: n * step * unit, ticks };
}

// ---------- gráfico de linhas / área empilhada ----------
// opts: { times, series: [{name, color, values}], stacked, fmt, bytes, range, step, empty }
function lineChart(container, opts) {
  const W = Math.max(container.clientWidth, 280), H = 200;
  const m = { top: 12, right: 12, bottom: 24, left: opts.bytes ? 64 : 40 };
  const iw = W - m.left - m.right, ih = H - m.top - m.bottom;
  const n = opts.times.length;
  const x = (i) => m.left + (n <= 1 ? iw / 2 : (i / (n - 1)) * iw);

  // Valores empilhados (base e topo de cada camada).
  const tops = opts.series.map(() => new Array(n).fill(null));
  const bases = opts.series.map(() => new Array(n).fill(null));
  let max = 0;
  for (let i = 0; i < n; i++) {
    let acc = 0;
    opts.series.forEach((s, k) => {
      const v = s.values[i];
      if (v == null) return;
      bases[k][i] = opts.stacked ? acc : 0;
      acc = opts.stacked ? acc + v : v;
      tops[k][i] = acc;
      max = Math.max(max, acc);
    });
  }
  const { top, ticks } = niceScale(max, opts.bytes);
  const y = (v) => m.top + ih - (v / top) * ih;

  const root = svg("svg", { class: "chart-svg", viewBox: `0 0 ${W} ${H}`, width: W, height: H, role: "img", "aria-label": opts.label });

  // Grade e eixo y.
  for (const v of ticks) {
    root.append(svg("line", { class: v === 0 ? "axis" : "grid", x1: m.left, x2: W - m.right, y1: y(v), y2: y(v) }));
    const t = svg("text", { class: "tick", x: m.left - 8, y: y(v) + 4, "text-anchor": "end" });
    t.textContent = opts.fmt(v);
    root.append(t);
  }
  // Eixo x: rótulos em horários redondos.
  const tick = RANGES[opts.range].tick;
  for (let i = 0; i < n; i++) {
    const t = opts.times[i];
    if (t % tick !== 0) continue;
    const lx = x(i);
    if (lx < m.left + 20 || lx > W - m.right - 20) continue;
    const label = svg("text", { class: "tick", x: lx, y: H - 6, "text-anchor": "middle" });
    label.textContent = fmtTick(t, opts.range);
    root.append(label);
  }

  // Desenha de baixo para cima; buracos (proxy desligado) quebram a linha.
  const segments = (k) => {
    const out = [];
    let cur = [];
    for (let i = 0; i < n; i++) {
      if (tops[k][i] == null) { if (cur.length) out.push(cur); cur = []; continue; }
      cur.push(i);
    }
    if (cur.length) out.push(cur);
    return out;
  };
  opts.series.forEach((s, k) => {
    for (const seg of segments(k)) {
      const line = seg.map((i, j) => `${j ? "L" : "M"}${x(i).toFixed(1)},${y(tops[k][i]).toFixed(1)}`).join("");
      if (opts.stacked) {
        const back = [...seg].reverse().map((i) => `L${x(i).toFixed(1)},${y(bases[k][i]).toFixed(1)}`).join("");
        const area = svg("path", { class: "area", d: line + back + "Z" });
        area.style.fill = s.color;
        root.append(area);
      }
      const path = svg("path", { class: "line", d: seg.length === 1 ? line + "h0.1" : line });
      path.style.stroke = s.color;
      root.append(path);
    }
  });

  // Camada de hover: linha vertical + pontos + tooltip com todas as séries.
  const cross = svg("line", { class: "crosshair", y1: m.top, y2: m.top + ih, visibility: "hidden" });
  root.append(cross);
  const dots = opts.series.map((s) => {
    const c = svg("rect", { class: "dot", width: 8, height: 8, visibility: "hidden" });
    c.style.fill = s.color;
    root.append(c);
    return c;
  });
  const hit = svg("rect", { class: "hit", x: m.left, y: m.top, width: iw, height: ih, tabindex: 0 });
  root.append(hit);

  const tip = h("div", { class: "chart-tip", hidden: true });
  const show = (i) => {
    const cx = x(i);
    cross.setAttribute("x1", cx);
    cross.setAttribute("x2", cx);
    cross.setAttribute("visibility", "visible");
    const rows = [];
    let total = 0;
    opts.series.forEach((s, k) => {
      const v = s.values[i];
      if (tops[k][i] == null) { dots[k].setAttribute("visibility", "hidden"); return; }
      dots[k].setAttribute("x", cx - 4);
      dots[k].setAttribute("y", y(tops[k][i]) - 4);
      dots[k].setAttribute("visibility", "visible");
      total += v;
      rows.push(h("div", { class: "tip-row" },
        h("span", { class: "swatch", style: { background: s.color } }),
        h("span", { class: "tip-name" }, s.name),
        h("strong", {}, opts.fmt(v))));
    });
    // Área empilhada: a ordem do tooltip segue a do gráfico (camada de cima primeiro).
    if (opts.stacked) rows.reverse();
    if (!rows.length) rows.push(h("div", { class: "tip-row faint" }, "Sem dados (proxy desligado)"));
    else if (opts.stacked && opts.series.length > 1) rows.push(h("div", { class: "tip-row tip-total" }, h("span", { class: "tip-name" }, "Total"), h("strong", {}, opts.fmt(total))));
    tip.replaceChildren(h("div", { class: "tip-time" }, fmtWhen(opts.times[i], opts.step)), ...rows);
    tip.hidden = false;
    const left = (cx / W) * container.clientWidth;
    Object.assign(tip.style, {
      left: `${Math.min(left + 12, container.clientWidth - tip.offsetWidth - 4)}px`,
      top: "8px",
    });
    if (left + 12 + tip.offsetWidth > container.clientWidth) tip.style.left = `${Math.max(4, left - tip.offsetWidth - 12)}px`;
  };
  const hide = () => {
    tip.hidden = true;
    cross.setAttribute("visibility", "hidden");
    dots.forEach((d) => d.setAttribute("visibility", "hidden"));
  };
  let focusIdx = n - 1;
  hit.addEventListener("pointermove", (ev) => {
    const r = root.getBoundingClientRect();
    const px = ((ev.clientX - r.left) / r.width) * W;
    focusIdx = Math.max(0, Math.min(n - 1, Math.round(((px - m.left) / iw) * (n - 1))));
    show(focusIdx);
  });
  hit.addEventListener("pointerleave", hide);
  hit.addEventListener("focus", () => show(focusIdx));
  hit.addEventListener("blur", hide);
  hit.addEventListener("keydown", (ev) => {
    if (ev.key === "ArrowLeft") focusIdx = Math.max(0, focusIdx - 1);
    else if (ev.key === "ArrowRight") focusIdx = Math.min(n - 1, focusIdx + 1);
    else return;
    ev.preventDefault();
    show(focusIdx);
  });

  container.replaceChildren(root, tip);
}

function legend(series) {
  if (series.length < 2) return null;
  return h("div", { class: "legend" }, series.map((s) =>
    h("span", { class: "legend-item" }, h("span", { class: "swatch", style: { background: s.color } }), s.name)));
}

// ---------- dados ----------
// Monta o eixo do tempo completo (com buracos onde não há amostra).
function buildSeries(data) {
  const { step, span, now, points } = data;
  const end = now - (now % step);
  const times = [];
  for (let t = end - span + step; t <= end; t += step) times.push(t);
  const byT = new Map((points || []).map((p) => [p.t, p]));
  const rows = times.map((t) => byT.get(t) || null);

  // Servidores: os da configuração atual, na ordem dela; o 7º em diante vira "Outros".
  const names = [...data.routes];
  for (const p of points || []) for (const name of Object.keys(p.routes || {})) if (!names.includes(name)) names.push(name);
  const shown = names.slice(0, MAX_SERIES);
  const others = names.slice(MAX_SERIES);
  return { times, rows, shown, others };
}

function sum(rows, fn) { return rows.reduce((a, p) => a + (p ? fn(p) : 0), 0); }

async function loadMetrics() {
  try {
    metricsState.data = await api("GET", `/api/metrics?range=${metricsState.range}`);
    renderMetrics();
  } catch (e) {
    if (e.status !== 401) toast(e.message, "bad");
  }
}

function startMetrics() {
  stopMetrics();
  loadMetrics();
  metricsState.timer = setInterval(() => { if (!document.hidden) loadMetrics(); }, 10000);
}
function stopMetrics() { clearInterval(metricsState.timer); metricsState.timer = null; }

for (const btn of $$(".range-btn")) {
  btn.addEventListener("click", () => {
    metricsState.range = btn.dataset.range;
    for (const b of $$(".range-btn")) {
      b.classList.toggle("active", b === btn);
      b.setAttribute("aria-pressed", b === btn);
    }
    loadMetrics();
  });
}

// Só o "agora" muda a cada evento ao vivo; o resto vem de /api/metrics.
function renderMetricsNow() {
  const el = $("#m-now");
  if (el) el.textContent = fmtInt(state.overview?.sessions.length ?? 0);
}

function tile(label, value, sub, id) {
  return h("div", { class: "tile" },
    h("span", { class: "label muted" }, label),
    h("span", { class: "tile-value", id }, value),
    h("span", { class: "hint" }, sub));
}

function renderMetrics() {
  const data = metricsState.data;
  if (!data) return;
  const { times, rows, shown, others } = buildSeries(data);
  const step = data.step, range = data.range;
  const has = rows.some(Boolean);

  // Números do período.
  const nowPlayers = state.overview?.sessions.length ?? 0;
  const peak = Math.max(nowPlayers, ...rows.map((p) => p?.players ?? 0));
  const logins = sum(rows, (p) => p.logins);
  const offline = sum(rows, (p) => Object.values(p.routes || {}).reduce((a, r) => a + r.offline, 0));
  const bytesIn = sum(rows, (p) => p.in), bytesOut = sum(rows, (p) => p.out);
  const rejected = sum(rows, (p) => p.rejected);
  const pings = sum(rows, (p) => p.pings);
  const label = RANGES[range].label;
  $("#metrics-tiles").replaceChildren(
    tile("Jogadores agora", fmtInt(state.overview?.sessions.length ?? 0), `pico de ${fmtInt(peak)} em ${label}`, "m-now"),
    tile("Entradas", fmtInt(logins), offline ? `${fmtInt(offline)} com o servidor offline` : `${fmtInt(pings)} consultas da lista`),
    tile("Tráfego", fmtBytes(bytesIn + bytesOut), `↓ ${fmtBytes(bytesOut)} enviados · ↑ ${fmtBytes(bytesIn)} recebidos`),
    tile("Recusadas", fmtInt(rejected), "limite por IP, endereço desconhecido ou inválidas"));

  // Jogadores online: área empilhada por servidor.
  const playerSeries = shown.map((name, i) => ({
    name, color: seriesColor(i),
    values: rows.map((p) => (p ? p.routes?.[name]?.players ?? 0 : null)),
  }));
  if (others.length) playerSeries.push({
    name: `Outros (${others.length})`, color: seriesColor(MAX_SERIES),
    values: rows.map((p) => (p ? others.reduce((a, n) => a + (p.routes?.[n]?.players ?? 0), 0) : null)),
  });
  const trafficSeries = [
    { name: "Enviado aos jogadores", color: seriesColor(0), values: rows.map((p) => (p ? p.out / step : null)) },
    { name: "Recebido dos jogadores", color: seriesColor(1), values: rows.map((p) => (p ? p.in / step : null)) },
  ];
  const connSeries = [
    { name: "Entradas", color: seriesColor(0), values: rows.map((p) => (p ? p.logins : null)) },
    { name: "Consultas da lista", color: seriesColor(1), values: rows.map((p) => (p ? p.pings : null)) },
    { name: "Recusadas", color: seriesColor(2), values: rows.map((p) => (p ? p.rejected : null)) },
  ];

  const per = step < 60 ? `${step} s` : step < 3600 ? `${step / 60} min` : "hora";
  const charts = [
    { id: "chart-players", title: "Jogadores online", sub: `pico por intervalo de ${per}`, series: playerSeries, stacked: true, fmt: fmtInt },
    { id: "chart-traffic", title: "Tráfego", sub: "média por segundo", series: trafficSeries, fmt: fmtRate, bytes: true },
    { id: "chart-conns", title: "Conexões", sub: `por intervalo de ${per}`, series: connSeries, fmt: fmtInt },
  ];
  metricsState.charts = charts.map((c) => ({ ...c, times, range, step }));
  $("#metrics-charts").replaceChildren(...charts.map((c) => h("section", { class: "card chart-card" },
    h("div", { class: "chart-head" },
      h("div", {}, h("h3", {}, c.title), h("span", { class: "hint" }, c.sub)),
      legend(c.series)),
    h("div", { class: "chart", id: c.id }))));
  if (!has) {
    for (const c of charts) $("#" + c.id).replaceChildren(h("p", { class: "chart-empty" }, "Coletando dados… a primeira amostra sai em até 10 s."));
  } else drawCharts();

  // Tabela por servidor.
  const names = [...shown, ...others];
  const lastRow = [...rows].reverse().find(Boolean);
  const live = new Map((state.overview?.routes || []).map((r) => [r.name, r]));
  $("#metrics-table").replaceChildren(h("div", { class: "table-wrap" }, h("table", {},
    h("thead", {}, h("tr", {}, ["Servidor", "Agora", "Pico", "Entradas", "Tráfego", "Latência média", "Respondeu"].map((t) => h("th", {}, t)))),
    h("tbody", {}, names.map((name, i) => {
      let checks = 0, up = 0, lat = 0, rp = 0, lg = 0, tr = 0;
      for (const p of rows) {
        const r = p?.routes?.[name];
        if (!r) continue;
        checks += r.checks; up += r.up; lat += r.lat_sum;
        rp = Math.max(rp, r.players); lg += r.logins; tr += r.in + r.out;
      }
      const now = live.get(name)?.players.length ?? lastRow?.routes?.[name]?.players ?? 0;
      const avail = checks ? (up / checks) * 100 : null;
      const availClass = avail == null ? "faint" : avail >= 99 ? "ok-text" : avail >= 90 ? "warn-text" : "bad-text";
      return h("tr", {},
        h("td", {}, h("span", { class: "player" }, h("span", { class: "swatch", style: { background: seriesColor(Math.min(i, MAX_SERIES)) } }), name)),
        h("td", { class: "mono" }, fmtInt(now)),
        h("td", { class: "mono" }, fmtInt(rp)),
        h("td", { class: "mono" }, fmtInt(lg)),
        h("td", { class: "mono" }, fmtBytes(tr)),
        h("td", { class: "mono" }, up ? `${Math.round(lat / up)} ms` : "—"),
        h("td", { class: "mono " + availClass }, avail == null ? "—" : `${avail.toFixed(avail >= 99.95 || avail === 0 ? 0 : 1)}%`));
    })))));

  const t = data.totals;
  const routesTotal = Object.values(t.routes || {});
  $("#metrics-foot").textContent =
    `Desde que o portalframe ligou (há ${fmtDuration(data.now - data.started)}): ${fmtInt(t.connections)} conexões, ` +
    `${fmtInt(routesTotal.reduce((a, r) => a + r.logins, 0))} entradas, ${fmtInt(t.rate_limited)} barradas pelo limite por IP, ` +
    `${fmtInt(t.unknown_host)} por endereço desconhecido. O histórico de 24 horas e 7 dias é salvo em metrics.json.`;
}

function drawCharts() {
  for (const c of metricsState.charts) {
    const el = document.getElementById(c.id);
    if (el && !el.querySelector(".chart-empty")) lineChart(el, { ...c, label: c.title });
  }
}

let resizeTimer;
new ResizeObserver(() => {
  clearTimeout(resizeTimer);
  resizeTimer = setTimeout(() => { if (state.tab === "metrics" && metricsState.data) drawCharts(); }, 100);
}).observe($("#tab-metrics"));
