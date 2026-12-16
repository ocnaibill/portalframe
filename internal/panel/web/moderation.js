"use strict";
// Histórico de entradas e bans. Usa h(), api(), skin(), toast()... do app.js.

const OUTCOMES = {
  played: ["Jogou", "badge-ok"],
  offline: ["Servidor offline", "badge-warn"],
  banned: ["Banido", "badge-bad"],
  unknown: ["Endereço desconhecido", "badge-outline"],
};
const fmtAt = (iso) => new Date(iso).toLocaleString("pt-BR", { day: "2-digit", month: "2-digit", hour: "2-digit", minute: "2-digit" });

// ---------- histórico ----------
const hist = { view: "events", next: 0, pages: 1, loading: false, timer: null, liveTimer: null };
const filters = $("#history-filters");

function historyQuery(before) {
  const q = new URLSearchParams({ limit: "100" });
  for (const k of ["q", "route", "outcome"]) {
    const v = filters[k].value.trim();
    if (v && (k === "q" || hist.view === "events")) q.set(k, v);
  }
  if (before) q.set("before", before);
  return q.toString();
}

async function loadHistory(more = false) {
  if (hist.loading) return;
  hist.loading = true;
  fillRouteFilter();
  try {
    if (hist.view === "players") {
      const q = filters.q.value.trim();
      const data = await api("GET", "/api/history/players" + (q ? "?q=" + encodeURIComponent(q) : ""));
      renderHistoryPlayers(data.players);
      $("#history-more").hidden = true;
      return;
    }
    const data = await api("GET", "/api/history?" + historyQuery(more ? hist.next : 0));
    hist.pages = more ? hist.pages + 1 : 1;
    renderHistoryEvents(data.events, more);
    hist.next = data.next;
    $("#history-more").hidden = !data.next;
  } catch (e) {
    toast(e.message, "bad");
  } finally {
    hist.loading = false;
  }
}

function fillRouteFilter() {
  const sel = filters.route;
  const names = (state.saved?.config.routes || []).map((r) => r.name);
  const have = [...sel.options].slice(1).map((o) => o.value);
  if (sameJSON(names, have)) return;
  const cur = sel.value;
  sel.replaceChildren(h("option", { value: "" }, "Todos"), ...names.map((n) => h("option", { value: n }, n)));
  sel.value = names.includes(cur) ? cur : "";
}

function emptyHistory(text) {
  return h("div", { class: "empty" }, h("strong", {}, "Nada por aqui"), text);
}

function banButton(player, ip) {
  return h("button", {
    class: "btn btn-xs", type: "button",
    title: "Banir este jogador ou o IP dele",
    onclick: () => openBanDialog({ nick: player, ip }),
  }, icon("i-ban"), "Banir");
}

function renderHistoryEvents(events, append) {
  const wrap = $("#history");
  let tbody = wrap.querySelector("tbody.history-events");
  if (!append || !tbody) {
    if (!events.length) {
      const filtered = filters.q.value || filters.route.value || filters.outcome.value;
      wrap.replaceChildren(emptyHistory(filtered ? "Nenhuma entrada com esses filtros." : "Quando alguém entrar ou for barrado, aparece aqui."));
      return;
    }
    tbody = h("tbody", { class: "history-events" });
    wrap.replaceChildren(h("div", { class: "table-wrap" }, h("table", {},
      h("thead", {}, h("tr", {},
        ["Quando", "Jogador", "Servidor", "Endereço usado", "IP", "Resultado", "Duração", "Tráfego", ""].map((t) => h("th", {}, t)))),
      tbody)));
  }
  for (const e of events) {
    const [label, cls] = OUTCOMES[e.outcome] || [e.outcome, "badge-outline"];
    const known = e.player && e.player !== "?";
    tbody.append(h("tr", {},
      h("td", { class: "mono nowrap" }, fmtAt(e.started)),
      h("td", {}, known
        ? h("button", { class: "player link", type: "button", title: "Ver tudo deste jogador", onclick: () => searchHistory(e.player) }, skin(e.player), e.player)
        : h("span", { class: "faint" }, "—")),
      h("td", {}, e.route || h("span", { class: "faint" }, "—")),
      h("td", { class: "mono" }, h("span", { class: "dest" }, e.host)),
      h("td", { class: "mono" }, h("button", { class: "link mono", type: "button", title: "Ver tudo deste IP", onclick: () => searchHistory(e.ip) }, e.ip)),
      h("td", {}, h("span", { class: "badge " + cls }, label), e.reason ? h("div", { class: "reason faint small" }, e.reason) : null),
      h("td", { class: "mono" }, e.outcome === "played" ? fmtDuration(e.seconds) : "—"),
      h("td", { class: "traffic" }, e.outcome === "played" ? `↑ ${fmtBytes(e.bytes_in || 0)} · ↓ ${fmtBytes(e.bytes_out || 0)}` : "—"),
      h("td", {}, known ? banButton(e.player, e.ip) : null)));
  }
}

function renderHistoryPlayers(players) {
  const wrap = $("#history");
  if (!players.length) {
    wrap.replaceChildren(emptyHistory(filters.q.value ? "Nenhum jogador com essa busca." : "Quando alguém entrar, aparece aqui."));
    return;
  }
  wrap.replaceChildren(h("div", { class: "table-wrap" }, h("table", {},
    h("thead", {}, h("tr", {},
      ["Jogador", "Entradas", "Tempo jogado", "Barrado", "Primeira vez", "Última vez", "Último IP", ""].map((t) => h("th", {}, t)))),
    h("tbody", {}, players.map((p) => h("tr", {},
      h("td", {}, h("button", { class: "player link", type: "button", title: "Ver as entradas deste jogador", onclick: () => searchHistory(p.player, "events") },
        skin(p.player), p.player)),
      h("td", { class: "num" }, p.sessions),
      h("td", { class: "mono" }, fmtDuration(p.seconds)),
      h("td", { class: "num" }, p.blocked ? h("span", { class: "warn-text" }, p.blocked) : "0"),
      h("td", { class: "mono nowrap" }, fmtAt(p.first_seen)),
      h("td", { class: "mono nowrap" }, fmtAt(p.last_seen)),
      h("td", { class: "mono" }, p.last_ip, p.ips > 1 ? h("span", { class: "faint" }, ` +${p.ips - 1}`) : null),
      h("td", {}, banButton(p.player, p.last_ip))))))));
}

function searchHistory(text, view) {
  filters.q.value = text;
  if (view) setHistoryView(view);
  loadHistory();
}

function setHistoryView(view) {
  hist.view = view;
  for (const b of $$(".view-btn")) {
    b.classList.toggle("active", b.dataset.view === view);
    b.setAttribute("aria-pressed", b.dataset.view === view);
  }
  for (const el of $$(".events-only")) el.hidden = view !== "events";
}

for (const b of $$(".view-btn")) {
  b.addEventListener("click", () => { setHistoryView(b.dataset.view); loadHistory(); });
}
filters.addEventListener("submit", (ev) => { ev.preventDefault(); loadHistory(); });
filters.q.addEventListener("input", () => { clearTimeout(hist.timer); hist.timer = setTimeout(loadHistory, 250); });
filters.route.addEventListener("change", () => loadHistory());
filters.outcome.addEventListener("change", () => loadHistory());
$("#history-more").addEventListener("click", () => loadHistory(true));

// Chamado a cada evento ao vivo: se a aba está aberta e só a primeira página
// foi carregada, recarrega (com um respiro) para mostrar quem acabou de entrar/sair.
function historyLive() {
  if (hist.pages > 1) return;
  clearTimeout(hist.liveTimer);
  hist.liveTimer = setTimeout(() => { if (state.tab === "history") loadHistory(); }, 1000);
}

// ---------- bans ----------
let bansList = [];

async function loadBans() {
  try {
    bansList = (await api("GET", "/api/bans")).bans;
    renderBans();
  } catch (e) {
    if (e.status !== 401) toast(e.message, "bad");
  }
}

function fmtExpires(iso) {
  if (!iso) return h("span", { class: "badge badge-bad" }, "Permanente");
  const left = (Date.parse(iso) - Date.now()) / 1000;
  return h("span", { title: fmtDate(iso) }, left > 0 ? "em " + fmtDuration(left) : "vencido");
}

function renderBans() {
  $("#bans-count").textContent = bansList.length;
  const wrap = $("#bans");
  if (!bansList.length) {
    wrap.replaceChildren(h("div", { class: "empty" },
      h("strong", {}, "Ninguém banido"),
      "Use “Novo ban”, ou o botão Banir na aba Jogadores ou no Histórico."));
    return;
  }
  wrap.replaceChildren(h("div", { class: "table-wrap" }, h("table", {},
    h("thead", {}, h("tr", {}, ["Quem", "Tipo", "Motivo", "Por", "Desde", "Acaba", ""].map((t) => h("th", {}, t)))),
    h("tbody", {}, bansList.map((b) => h("tr", {},
      h("td", {}, b.kind === "nick"
        ? h("div", { class: "player" }, skin(b.value), b.value)
        : h("span", { class: "mono" }, b.value)),
      h("td", {}, h("span", { class: "badge badge-outline" }, b.kind === "nick" ? "Nick" : b.value.includes("/") ? "Faixa de IP" : "IP")),
      h("td", {}, b.reason || h("span", { class: "faint" }, "—")),
      h("td", {}, b.created_by || "—"),
      h("td", { class: "mono nowrap" }, fmtAt(b.created_at)),
      h("td", { class: "nowrap" }, fmtExpires(b.expires_at)),
      h("td", {}, h("button", { class: "btn btn-xs", type: "button", onclick: () => unban(b) }, "Desbanir"))))))));
}

async function unban(b) {
  if (!confirm(`Desbanir ${b.value}?`)) return;
  try {
    await api("DELETE", `/api/bans/${encodeURIComponent(b.id)}`);
    toast(`${b.value} foi desbanido.`, "ok");
  } catch (e) {
    toast(e.message, "bad");
  }
  loadBans();
}

// ---------- janela de ban ----------
const banDialog = $("#ban-dialog");
const banForm = $("#ban-form");
let banTarget = {};

function updateBanKind() {
  const ip = banForm.kind.value === "ip";
  $("#ban-value-label").textContent = ip ? "IP ou faixa" : "Nick";
  banForm.value.placeholder = ip ? "203.0.113.7 ou 203.0.113.0/24" : "Steve";
  if (ip && banTarget.ip) banForm.value.value = banTarget.ip;
  if (!ip && banTarget.nick) banForm.value.value = banTarget.nick;
  $("#ban-value-hint").textContent = ip
    ? "Por IP pega qualquer nick que entrar desse endereço. Cuidado com IP compartilhado (mesma casa, CGNAT)."
    : "Por nick pega a conta em qualquer IP. Sem diferenciar maiúsculas.";
}

function openBanDialog(target = {}) {
  banTarget = target;
  banForm.reset();
  banForm.kind.value = "nick";
  banForm.value.value = target.nick || "";
  $("#ban-dialog-title").textContent = target.nick ? `Banir ${target.nick}` : "Novo ban";
  $("#ban-error").hidden = true;
  updateBanKind();
  banDialog.showModal();
  (target.nick ? banForm.reason : banForm.value).focus();
}

banForm.kind.addEventListener("change", updateBanKind);
$("#ban-cancel").addEventListener("click", () => banDialog.close());
$("#ban-close").addEventListener("click", () => banDialog.close());
$("#add-ban").addEventListener("click", () => openBanDialog());

banForm.addEventListener("submit", async (ev) => {
  ev.preventDefault();
  const body = {
    kind: banForm.kind.value,
    value: banForm.value.value.trim(),
    reason: banForm.reason.value.trim(),
    minutes: Number(banForm.minutes.value),
  };
  try {
    const res = await api("POST", "/api/bans", body);
    banDialog.close();
    const who = body.value;
    toast(res.kicked ? `${who} foi banido e desconectado.` : `${who} foi banido.`, "ok");
    loadBans();
    if (state.tab === "history") loadHistory();
  } catch (e) {
    const err = $("#ban-error");
    err.textContent = e.message;
    err.hidden = false;
  }
});

setHistoryView("events");
