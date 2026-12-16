"use strict";

// ---------- estado ----------
const state = {
  saved: null,     // { revision, config } como está no proxy
  draft: null,     // config sendo editada no painel
  overview: null,  // status ao vivo (servidores e jogadores)
  editing: -1,     // índice do servidor aberto no editor (-1 = novo)
  tab: "servers",  // aba aberta
  timer: null,
};

const $ = (sel, root = document) => root.querySelector(sel);
const $$ = (sel, root = document) => [...root.querySelectorAll(sel)];
const clone = (v) => JSON.parse(JSON.stringify(v));

// h("div", {class: "x"}, "texto", filho...) — sempre usa textContent, nunca innerHTML.
function h(tag, attrs = {}, ...children) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs)) {
    if (v == null || v === false) continue;
    if (k === "class") el.className = v;
    else if (k === "style") Object.assign(el.style, v); // CSSOM: permitido pela CSP
    else if (k.startsWith("on")) el.addEventListener(k.slice(2), v);
    else el.setAttribute(k, v === true ? "" : v);
  }
  for (const c of children.flat()) {
    if (c == null || c === false) continue;
    el.append(c instanceof Node ? c : document.createTextNode(String(c)));
  }
  return el;
}

// Ícone do sprite do index.html: icon("i-add").
function icon(id, cls = "icon") {
  const NS = "http://www.w3.org/2000/svg";
  const svg = document.createElementNS(NS, "svg");
  svg.setAttribute("class", cls);
  svg.setAttribute("aria-hidden", "true");
  const use = document.createElementNS(NS, "use");
  use.setAttribute("href", "#" + id);
  svg.append(use);
  return svg;
}

// Carinha da skin (8x8, servida pelo portalframe; nick inválido vira carinha gerada).
// Cada vista guarda as suas imagens: ao redesenhar, a mesma <img> é reaproveitada
// e a carinha não pisca nem é baixada de novo.
const skinCaches = { servers: new Map(), players: new Map() };
function skin(name, cache) {
  const key = name.toLowerCase();
  let img = cache?.get(key);
  if (!img) {
    img = h("img", { class: "skin", src: `/api/skins/${encodeURIComponent(name)}`, alt: "", width: 24, height: 24 });
    cache?.set(key, img);
  }
  return img;
}

// ---------- API ----------
class ApiError extends Error {
  constructor(status, body) {
    super(body?.error || `Erro ${status}`);
    this.status = status;
    this.details = body?.details || [];
    this.body = body || {};
  }
}

async function api(method, path, body) {
  const res = await fetch(path, {
    method,
    headers: { "Content-Type": "application/json", "X-Portalframe": "1" },
    body: body === undefined ? undefined : JSON.stringify(body),
    credentials: "same-origin",
  });
  let data = null;
  try { data = await res.json(); } catch { /* sem corpo */ }
  if (res.status === 401 && !path.startsWith("/api/login") && !path.startsWith("/api/setup") && !path.startsWith("/api/account/password") && !path.startsWith("/api/account/2fa")) {
    showLogin();
    throw new ApiError(401, data);
  }
  if (!res.ok) throw new ApiError(res.status, data);
  return data;
}

// ---------- aviso ----------
let toastTimer;
// A primeira linha vira o título; o resto, o corpo.
function toast(msg, kind = "") {
  const el = $("#toast");
  const [title, ...rest] = String(msg).split("\n");
  $("#toast-title").textContent = title;
  $("#toast-body").textContent = rest.join("\n");
  $("#toast-body").hidden = !rest.length;
  $("#toast-icon").setAttribute("href", kind === "bad" ? "#i-alert" : kind === "ok" ? "#i-ok" : "#i-info");
  el.className = "toast " + kind;
  el.hidden = false;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => (el.hidden = true), kind === "bad" ? 9000 : 4500);
}
$("#toast-close").addEventListener("click", () => { $("#toast").hidden = true; });

// ---------- MOTD com códigos § ----------
function renderMotd(el, text) {
  el.replaceChildren();
  let color = "7";
  let fmt = new Set();
  let buf = "";
  const flush = () => {
    if (!buf) return;
    const span = h("span", { class: ["mc-" + color, ...[...fmt].map((f) => "mc-" + f)].join(" ") }, buf);
    el.append(span);
    buf = "";
  };
  const chars = [...(text || "")];
  for (let i = 0; i < chars.length; i++) {
    const c = chars[i];
    if (c === "§" && i + 1 < chars.length) {
      const code = chars[++i].toLowerCase();
      flush();
      if (/[0-9a-f]/.test(code)) { color = code; fmt = new Set(); }
      else if ("lmno".includes(code)) fmt.add(code);
      else if (code === "r") { color = "7"; fmt = new Set(); }
      continue;
    }
    buf += c;
  }
  flush();
  if (!el.childNodes.length) el.append(h("span", { class: "mc-8" }, " "));
}

// ---------- formatação ----------
function fmtDuration(seconds) {
  seconds = Math.max(0, Math.floor(seconds));
  const d = Math.floor(seconds / 86400), hh = Math.floor((seconds % 86400) / 3600);
  const m = Math.floor((seconds % 3600) / 60), s = seconds % 60;
  if (d) return `${d}d ${hh}h`;
  if (hh) return `${hh}h ${m}min`;
  if (m) return `${m}min`;
  return `${s}s`;
}

const fmtClock = (iso) => new Date(iso).toLocaleTimeString("pt-BR", { hour: "2-digit", minute: "2-digit" });

function fmtBytes(n) {
  const units = ["B", "KB", "MB", "GB", "TB"];
  let i = 0;
  while (n >= 1024 && i < units.length - 1) { n /= 1024; i++; }
  return `${n.toFixed(i && n < 10 ? 1 : 0)} ${units[i]}`;
}

function avatarColor(name) {
  let x = 0;
  for (const c of name) x = (x * 31 + c.charCodeAt(0)) >>> 0;
  return `hsl(${x % 360} 45% 38%)`;
}

const isIP = (host) => /^[\d.]+$/.test(host) || host.includes(":");

const sameJSON = (a, b) => JSON.stringify(a) === JSON.stringify(b);
const isDirty = () => state.saved && !sameJSON(state.draft, state.saved.config);

// ---------- telas ----------
function showScreen(id) {
  for (const s of ["login", "setup", "app"]) $("#" + s).hidden = s !== id;
}

function showLogin() {
  stopPolling();
  state.saved = null;
  showScreen("login");
  setLoginStep("credentials");
}

function showSetup() {
  stopPolling();
  showScreen("setup");
  $("#setup-form").token.focus();
}

async function showApp(user) {
  showScreen("app");
  $("#whoami").textContent = user?.username || "";
  await loadConfig();
  await refreshOverview();
  startPolling();
  loadBans();
}

// Decide a tela inicial: configuração (sem usuários), login ou o painel.
async function boot() {
  const s = await api("GET", "/api/session");
  if (s.setup_required) return showSetup();
  if (!s.authenticated) return showLogin();
  return showApp(s.user);
}

async function loadConfig() {
  state.saved = await api("GET", "/api/config");
  state.draft = clone(state.saved.config);
  renderAll();
}

function renderLive() {
  renderServers();
  renderPlayers();
  renderMeta();
  if (state.tab === "metrics") renderMetricsNow();
  if (state.tab === "history") historyLive();
}

async function refreshOverview() {
  try {
    state.overview = await api("GET", "/api/overview");
    renderLive();
  } catch (e) {
    if (e.status !== 401) console.warn(e);
  }
}

// Ao vivo: o servidor manda a visão geral assim que alguém entra ou sai
// (e a cada 3 s, para latência e contagem). Se cair, o navegador reconecta.
let events = null, reconnectTimer = null;
function startPolling() {
  stopPolling();
  events = new EventSource("/api/events");
  events.addEventListener("overview", (ev) => {
    state.overview = JSON.parse(ev.data);
    setLive(true);
    renderLive();
  });
  events.addEventListener("logout", () => { stopPolling(); showLogin(); });
  events.addEventListener("error", async () => {
    setLive(false);
    if (events?.readyState !== EventSource.CLOSED) return; // o navegador já está tentando de novo
    const s = await api("GET", "/api/session").catch(() => null);
    if (s && !s.authenticated) { stopPolling(); showLogin(); return; }
    clearTimeout(reconnectTimer);
    reconnectTimer = setTimeout(startPolling, 3000);
  });
}
function stopPolling() {
  events?.close();
  events = null;
  clearTimeout(reconnectTimer);
}

function setLive(ok) {
  $("#live-dot").className = "sq " + (ok ? "ok live" : "warn");
  $("#status-port").parentElement.classList.toggle("ok-text", ok);
  if (!ok) $("#status-port").textContent = "Reconectando…";
}

function renderAll() {
  renderServers();
  renderPlayers();
  renderSettings();
  renderMeta();
  updateDirty();
}

function renderMeta() {
  const o = state.overview;
  const online = o ? o.sessions.length : 0;
  $("#servers-count").textContent = state.draft?.routes.length ?? 0;
  const pc = $("#players-count");
  pc.textContent = online;
  pc.classList.toggle("zero", !online);
  if (!o) return;
  const port = o.listen.startsWith(":") ? o.listen : ":" + (o.listen.split(":").pop() || o.listen);
  $("#status-port").textContent = `Porta ${port} ativa`;
  $("#status-uptime").textContent = `No ar há ${fmtDuration(o.uptime)}`;
  $("#status-version").textContent = o.version;
}

// Resumo do que mudou e ainda não foi aplicado.
function describeChanges() {
  const saved = state.saved.config, draft = state.draft;
  const before = new Map(saved.routes.map((r) => [r.name, r]));
  const after = new Map(draft.routes.map((r) => [r.name, r]));
  let servers = 0;
  for (const [name, r] of after) if (!before.has(name) || !sameJSON(before.get(name), r)) servers++;
  for (const name of before.keys()) if (!after.has(name)) servers++;
  const strip = (c) => ({ ...c, routes: null });
  const general = !sameJSON(strip(saved), strip(draft));
  const parts = [];
  if (servers) parts.push(servers === 1 ? "1 servidor alterado" : `${servers} servidores alterados`);
  if (general) parts.push("configurações gerais alteradas");
  if (!parts.length && !sameJSON(saved.routes, draft.routes)) parts.push("ordem dos servidores alterada");
  return `Alterações não aplicadas — ${parts.join(" e ")}. Aplique para valerem no proxy.`;
}

function updateDirty() {
  const dirty = isDirty();
  $("#dirty-bar").hidden = !dirty;
  document.body.classList.toggle("has-dirty", dirty);
  if (dirty) $("#dirty-text").textContent = describeChanges();
  $("#servers-count").textContent = state.draft?.routes.length ?? 0;
}

// ---------- servidores ----------
function liveRoute(name) {
  return state.overview?.routes.find((r) => r.name === name);
}

function renderServers() {
  const wrap = $("#servers");
  const routes = state.draft?.routes || [];
  if (!routes.length) {
    wrap.replaceChildren(h("div", { class: "empty" },
      h("strong", {}, "Nenhum servidor ainda"),
      "Clique em “Novo servidor” para ligar um endereço a um servidor da sua rede."));
    return;
  }
  const cards = routes.map((r, i) => cachedCard(r, i));
  // Só mexe no DOM se algum card mudou: hover e cliques não são interrompidos.
  const same = cards.length === wrap.children.length && cards.every((c, i) => wrap.children[i] === c);
  if (!same) wrap.replaceChildren(...cards);
}

// Um card só é redesenhado quando o que ele mostra muda.
const cardCache = new Map();
function cachedCard(route, index) {
  const savedRoute = state.saved?.config.routes.find((x) => x.name === route.name);
  const live = savedRoute ? liveRoute(route.name) : null;
  const sig = JSON.stringify([index, route, savedRoute, live && {
    online: live.online, error: live.error, status: live.status,
    players: live.players.map((p) => [p.id, p.player, p.ip]),
  }]);
  const hit = cardCache.get(route.name);
  if (hit?.sig === sig) return hit.el;
  const el = serverCard(route, index, hit?.players);
  cardCache.set(route.name, { sig, el, players: new Set((live?.players || []).map((p) => p.id)) });
  return el;
}

const MAX_HEADS = 8, NAMED_HEADS = 3;

function serverCard(route, index, seen) {
  const savedRoute = state.saved?.config.routes.find((x) => x.name === route.name);
  const pending = !savedRoute || !sameJSON(savedRoute, route);
  // Editado mas com o mesmo nome: o status ao vivo ainda é o da versão aplicada.
  const live = savedRoute ? liveRoute(route.name) : null;
  const online = !!live?.online;
  const st = live?.status;

  let sq = "", badge;
  if (pending) { sq = "pending"; badge = h("span", { class: "badge badge-accent" }, "Não aplicado"); }
  else if (online) { sq = "ok"; badge = h("span", { class: "badge badge-ok" }, "Online"); }
  else if (live) { sq = "bad"; badge = h("span", { class: "badge badge-bad" }, "Offline"); }
  else badge = h("span", { class: "badge" }, "Verificando…");

  // Linha técnica: versão, destino e latência (ou o erro).
  const meta = h("div", { class: "server-meta" });
  if (st?.version) meta.append(h("span", { class: "ver" }, st.version.match(/^\d/) ? "v" + st.version : st.version));
  meta.append(h("span", { class: "dest" }, route.backend));
  if (online) meta.append(h("span", { class: "lat" }, `${st.latency_ms} ms`));
  else if (live?.error) meta.append(h("span", { class: "err", title: live.error }, live.error));

  // MOTD: o do servidor quando online; senão, o que o proxy mostra no lugar.
  const motd = h("div", { class: "motd" });
  renderMotd(motd, online ? st.motd : route.offline_motd);
  const well = h("div", { class: "well" + (online ? "" : live ? " bad" : " idle") }, motd);
  if (!online && live) well.append(h("p", { class: "well-note" }, "MOTD offline ativo no proxy"));
  if (pending) well.append(h("p", { class: "well-note" }, savedRoute ? "Status da versão aplicada. Aplique para valer a edição." : "Aplique as alterações para ver o status."));

  const addresses = h("div", { class: "addresses" },
    h("span", { class: "label" }, route.hosts.length > 1 ? "Endereços:" : "Endereço:"),
    route.hosts.map((host) => h("span", { class: "addr" + (isIP(host) ? " ip" : "") }, host)));

  const title = h("div", { class: "server-title" },
    h("span", { class: "sq sq-lg " + sq, "aria-hidden": "true" }),
    h("h2", {}, route.name),
    badge,
    route.proxy_protocol ? h("span", { class: "badge badge-outline", title: "Envia o IP real do jogador (PROXY protocol)" }, "PROXY") : null);

  // Jogadores: carinhas de quem entrou pelo proxy.
  const players = live?.players || [];
  const count = online ? `${st.players_online} / ${st.players_max}` : live ? "0" : "—";
  // Quem acabou de entrar aparece com uma animação curta.
  const heads = players.slice(0, MAX_HEADS).map((p, i) => h("div", {
    class: "head" + (i < NAMED_HEADS ? " named" : "") + (seen && !seen.has(p.id) ? " joined" : ""),
    title: `${p.player} · ${p.ip} · entrou às ${fmtClock(p.started)}`,
  }, skin(p.player, skinCaches.servers), i < NAMED_HEADS ? h("span", {}, p.player) : null));
  if (players.length > MAX_HEADS) heads.push(h("span", { class: "more" }, `+${players.length - MAX_HEADS}`));

  const side = h("div", { class: "server-side" },
    h("div", {},
      h("div", { class: "side-head" },
        h("span", { class: "label muted" }, "Jogadores logados"),
        h("span", { class: "count" }, count)),
      heads.length ? h("div", { class: "heads" }, heads)
        : h("p", { class: "no-players" }, online && st.players_online ? "Ninguém entrou pelo proxy." : "Nenhum jogador conectado.")),
    h("div", { class: "server-actions" },
      h("button", { class: "btn btn-sm btn-edit", type: "button", onclick: () => openEditor(index) }, "Editar"),
      h("button", { class: "btn btn-sm btn-danger", type: "button", onclick: () => removeServer(index) }, "Remover")));

  return h("article", { class: "server" + (pending ? " pending" : live && !online ? " offline" : "") },
    h("div", { class: "server-main" },
      h("div", { class: "server-head" }, title, meta),
      well,
      addresses),
    side);
}

function removeServer(index) {
  const r = state.draft.routes[index];
  if (!confirm(`Remover o servidor “${r.name}”? Só vale depois de clicar em Aplicar.`)) return;
  state.draft.routes.splice(index, 1);
  renderServers();
  updateDirty();
}

// ---------- editor de servidor ----------
const dialog = $("#server-dialog");
const form = $("#server-form");

function openEditor(index) {
  state.editing = index;
  const r = index >= 0 ? state.draft.routes[index]
    : { name: "", hosts: [], backend: "", offline_motd: "", offline_kick: "", proxy_protocol: false };
  $("#server-dialog-title").textContent = index >= 0 ? `Editar ${r.name}` : "Novo servidor";
  form.name.value = r.name;
  form.hosts.value = r.hosts.join("\n");
  form.backend.value = r.backend;
  form.offline_motd.value = r.offline_motd;
  form.offline_kick.value = r.offline_kick;
  form.proxy_protocol.checked = r.proxy_protocol;
  setTestResult("", "");
  updateOfflinePreview();
  dialog.showModal();
  (index >= 0 ? form.hosts : form.name).focus();
}

// Sem MOTD próprio, mostra o padrão que o servidor vai usar (muda com o nome).
function updateOfflinePreview() {
  const name = form.name.value.trim() || "servidor";
  form.offline_motd.placeholder = `§7${name} §cestá offline`;
  form.offline_kick.placeholder = `O servidor ${name} está offline no momento.`;
  renderMotd($("#offline-motd-preview"), form.offline_motd.value || form.offline_motd.placeholder);
}
form.name.addEventListener("input", updateOfflinePreview);
form.offline_motd.addEventListener("input", updateOfflinePreview);

function readEditor() {
  return {
    name: form.name.value.trim(),
    hosts: form.hosts.value.split(/[\s,]+/).map((s) => s.trim().toLowerCase().replace(/\.$/, "")).filter(Boolean),
    backend: form.backend.value.trim(),
    offline_motd: form.offline_motd.value,
    offline_kick: form.offline_kick.value,
    proxy_protocol: form.proxy_protocol.checked,
  };
}

form.addEventListener("submit", (ev) => {
  ev.preventDefault();
  const r = readEditor();
  const others = state.draft.routes.filter((_, i) => i !== state.editing);
  const problems = [];
  if (!r.name) problems.push("Dê um nome ao servidor.");
  if (others.some((o) => o.name === r.name)) problems.push(`Já existe um servidor chamado “${r.name}”.`);
  if (!r.hosts.length) problems.push("Informe pelo menos um endereço.");
  for (const host of r.hosts) {
    const owner = others.find((o) => o.hosts.includes(host));
    if (owner) problems.push(`O endereço ${host} já está em “${owner.name}”.`);
  }
  if (!/^.+:\d{1,5}$/.test(r.backend)) problems.push("O destino precisa estar no formato ip:porta.");
  if (problems.length) { toast(problems.join("\n"), "bad"); return; }

  // Mensagens vazias recebem o padrão do servidor ao aplicar.
  if (!r.offline_motd) r.offline_motd = `§7${r.name} §cestá offline`;
  if (!r.offline_kick) r.offline_kick = `O servidor ${r.name} está offline no momento.`;

  if (state.editing >= 0) state.draft.routes[state.editing] = r;
  else state.draft.routes.push(r);
  dialog.close();
  renderServers();
  updateDirty();
});

$("#server-cancel").addEventListener("click", () => dialog.close());
$("#server-close").addEventListener("click", () => dialog.close());
$("#add-server").addEventListener("click", () => openEditor(-1));

function setTestResult(kind, text) {
  const out = $("#test-result");
  out.className = "test-result " + kind;
  out.replaceChildren();
  if (!text) return;
  const sq = { ok: "ok", bad: "bad" }[kind] || "";
  out.append(h("span", { class: "sq " + sq, "aria-hidden": "true" }), h("span", {}, text));
}

$("#test-backend").addEventListener("click", async () => {
  const r = readEditor();
  const btn = $("#test-backend");
  btn.disabled = true;
  setTestResult("busy", "Testando…");
  try {
    const res = await api("POST", "/api/test-backend", { backend: r.backend, host: r.hosts[0] || "" });
    if (res.online) {
      const st = res.status;
      setTestResult("ok", `Conectado em ${st.latency_ms} ms · ${st.version} · ${st.players_online}/${st.players_max} jogadores`);
    } else {
      setTestResult("bad", res.error);
    }
  } catch (e) {
    setTestResult("bad", e.message);
  } finally {
    btn.disabled = false;
  }
});

// Prévia do MOTD enquanto digita.
document.addEventListener("input", (ev) => {
  const target = ev.target.dataset?.motdPreview;
  if (target) renderMotd(document.getElementById(target), ev.target.value);
});

// ---------- jogadores ----------
// A tabela é montada uma vez; cada linha fica guardada pelo id da sessão e
// só os números (tempo e tráfego) são atualizados a cada evento.
const playerRows = new Map();
let playersTable = null;

function renderPlayers() {
  const wrap = $("#players");
  const sessions = state.overview?.sessions || [];
  if (!sessions.length) {
    playerRows.clear();
    playersTable = null;
    if (!wrap.querySelector(".empty")) {
      wrap.replaceChildren(h("div", { class: "empty" },
        h("strong", {}, "Ninguém jogando agora"),
        "Quando alguém entrar por um dos endereços, aparece aqui."));
    }
    return;
  }
  if (!playersTable) {
    playersTable = h("tbody");
    wrap.replaceChildren(h("div", { class: "table-wrap" }, h("table", {},
      h("thead", {}, h("tr", {},
        ["Jogador", "Servidor", "Endereço usado", "IP", "Conectado há", "Tráfego", ""].map((t) => h("th", {}, t)))),
      playersTable)));
  }
  const now = Date.now();
  const ids = new Set(sessions.map((s) => s.id));
  for (const id of playerRows.keys()) if (!ids.has(id)) playerRows.delete(id);
  const rows = sessions.map((s) => {
    let row = playerRows.get(s.id);
    if (!row) {
      const dur = h("td", { class: "mono" });
      const traffic = h("td", { class: "traffic" });
      const tr = h("tr", { class: playerRows.size || playersTable.children.length ? "joined" : "" },
        h("td", {}, h("div", { class: "player" }, skin(s.player, skinCaches.players), s.player)),
        h("td", {}, s.route),
        h("td", { class: "mono" }, h("span", { class: "dest" }, s.host)),
        h("td", { class: "mono" }, s.ip),
        dur, traffic,
        h("td", {}, h("div", { class: "row-actions" },
          h("button", {
            class: "btn btn-sm",
            type: "button",
            title: "Fecha a conexão. O jogador vê “conexão perdida”.",
            onclick: () => kick(s),
          }, "Desconectar"),
          h("button", {
            class: "btn btn-sm btn-danger",
            type: "button",
            title: "Banir por nick ou IP. Ele é desconectado na hora.",
            onclick: () => openBanDialog({ nick: s.player, ip: s.ip }),
          }, "Banir"))));
      row = { tr, dur, traffic };
      playerRows.set(s.id, row);
    }
    row.dur.textContent = fmtDuration((now - Date.parse(s.started)) / 1000);
    row.traffic.textContent = `↑ ${fmtBytes(s.bytes_in)} · ↓ ${fmtBytes(s.bytes_out)}`;
    return row.tr;
  });
  const same = rows.length === playersTable.children.length && rows.every((r, i) => playersTable.children[i] === r);
  if (!same) playersTable.replaceChildren(...rows);
}

async function kick(s) {
  if (!confirm(`Desconectar ${s.player} de ${s.route}?`)) return;
  try {
    await api("DELETE", `/api/sessions/${s.id}`);
    toast(`${s.player} foi desconectado.`, "ok");
  } catch (e) {
    toast(e.message, "bad");
  }
  refreshOverview();
}

// ---------- configurações ----------
const settings = $("#settings");

function renderSettings() {
  const c = state.draft;
  if (!c) return;
  settings.unknown_motd.value = c.unknown_host.motd;
  settings.unknown_kick.value = c.unknown_host.kick_message;
  settings.per_minute.value = c.rate_limit.per_minute;
  settings.burst.value = c.rate_limit.burst;
  settings.max_concurrent.value = c.rate_limit.max_concurrent_per_ip;
  settings.handshake.value = c.timeouts.handshake;
  settings.dial.value = c.timeouts.dial;
  settings.log_level.value = c.log_level;
  settings.listen.value = c.listen;
  renderMotd($("#unknown-motd-preview"), c.unknown_host.motd);
}

settings.addEventListener("input", () => {
  const c = state.draft;
  const num = (v) => (v === "" ? 0 : Math.max(0, parseInt(v, 10) || 0));
  c.unknown_host.motd = settings.unknown_motd.value;
  c.unknown_host.kick_message = settings.unknown_kick.value;
  c.rate_limit.per_minute = num(settings.per_minute.value);
  c.rate_limit.burst = num(settings.burst.value);
  c.rate_limit.max_concurrent_per_ip = num(settings.max_concurrent.value);
  c.timeouts.handshake = settings.handshake.value.trim();
  c.timeouts.dial = settings.dial.value.trim();
  c.log_level = settings.log_level.value;
  c.listen = settings.listen.value.trim();
  updateDirty();
});
settings.addEventListener("submit", (ev) => ev.preventDefault());

// ---------- aplicar / descartar ----------
$("#apply").addEventListener("click", async () => {
  const btn = $("#apply");
  btn.disabled = true;
  try {
    const res = await api("PUT", "/api/config", { revision: state.saved.revision, config: state.draft });
    await loadConfig();
    await refreshOverview();
    toast(res.warning ? `Aplicado.\n${res.warning}` : "Alterações aplicadas. Já estão valendo.", res.warning ? "" : "ok");
  } catch (e) {
    if (e.status === 409) {
      if (confirm(`${e.message}\n\nRecarregar agora? Suas alterações não aplicadas serão perdidas.`)) await loadConfig();
    } else {
      toast([e.message, ...e.details].join("\n"), "bad");
    }
  } finally {
    btn.disabled = false;
  }
});

$("#discard").addEventListener("click", () => {
  if (!confirm("Descartar todas as alterações não aplicadas?")) return;
  state.draft = clone(state.saved.config);
  renderAll();
});

window.addEventListener("beforeunload", (ev) => {
  if (isDirty()) ev.preventDefault();
});

// ---------- abas ----------
for (const tab of $$(".tab")) {
  tab.addEventListener("click", () => {
    for (const t of $$(".tab")) {
      t.classList.toggle("active", t === tab);
      t.setAttribute("aria-selected", t === tab);
    }
    for (const p of $$(".tab-panel")) p.hidden = p.id !== "tab-" + tab.dataset.tab;
    state.tab = tab.dataset.tab;
    if (state.tab === "account") loadAccount().catch((e) => toast(e.message, "bad"));
    if (state.tab === "metrics") startMetrics(); else stopMetrics();
    if (state.tab === "history") loadHistory();
    if (state.tab === "bans") loadBans();
  });
}

// ---------- login ----------
const loginForm = $("#login-form");

function setLoginStep(step) {
  const code = step === "code";
  $("#login-credentials").hidden = code;
  $("#login-code").hidden = !code;
  $("#login-back").hidden = !code;
  loginForm.code.required = code;
  if (!code) loginForm.code.value = "";
  (code ? loginForm.code : (loginForm.username.value ? loginForm.password : loginForm.username)).focus();
}

function formError(el, e) {
  el.textContent = e ? [e.message, ...(e.details || [])].join("\n") : "";
  el.hidden = !e;
}

loginForm.addEventListener("submit", async (ev) => {
  ev.preventDefault();
  const err = $("#login-error");
  formError(err, null);
  const btn = loginForm.querySelector("[type=submit]");
  btn.disabled = true;
  try {
    await api("POST", "/api/login", {
      username: loginForm.username.value,
      password: loginForm.password.value,
      code: loginForm.code.value,
    });
    loginForm.password.value = "";
    loginForm.code.value = "";
    await boot();
  } catch (e) {
    if (e.body.need_code) {
      const wasCodeStep = !$("#login-code").hidden;
      setLoginStep("code");
      if (wasCodeStep) { formError(err, e); loginForm.code.select(); }
    } else {
      setLoginStep("credentials");
      formError(err, e);
      loginForm.password.select();
    }
  } finally {
    btn.disabled = false;
  }
});

$("#login-back").addEventListener("click", () => { formError($("#login-error"), null); setLoginStep("credentials"); });

// ---------- configuração inicial ----------
const setupForm = $("#setup-form");
setupForm.addEventListener("submit", async (ev) => {
  ev.preventDefault();
  const err = $("#setup-error");
  formError(err, null);
  if (setupForm.password.value !== setupForm.password2.value) {
    formError(err, new Error("As senhas não conferem."));
    return;
  }
  try {
    await api("POST", "/api/setup", {
      token: setupForm.token.value,
      username: setupForm.username.value,
      password: setupForm.password.value,
    });
    setupForm.reset();
    await boot();
  } catch (e) {
    formError(err, e);
  }
});

async function logout() {
  if (isDirty() && !confirm("Você tem alterações não aplicadas. Sair mesmo assim?")) return;
  await api("POST", "/api/logout").catch(() => {});
  showLogin();
}
$("#logout").addEventListener("click", logout);
$("#logout-mobile").addEventListener("click", logout);

// ---------- conta ----------
const fmtDate = (iso) => iso ? new Date(iso).toLocaleString("pt-BR", { dateStyle: "short", timeStyle: "short" }) : "—";

function describeAgent(ua) {
  if (!ua) return "Navegador desconhecido";
  const browser = /Edg\//.test(ua) ? "Edge" : /Firefox\//.test(ua) ? "Firefox" : /Chrome\//.test(ua) ? "Chrome" : /Safari\//.test(ua) ? "Safari" : "Navegador";
  const os = /Android/.test(ua) ? "Android" : /iPhone|iPad/.test(ua) ? "iOS" : /Mac OS X/.test(ua) ? "macOS" : /Windows/.test(ua) ? "Windows" : /Linux/.test(ua) ? "Linux" : "";
  return os ? `${browser} no ${os}` : browser;
}

async function loadAccount() {
  const a = await api("GET", "/api/account");
  state.account = a;

  const badge = $("#totp-badge");
  badge.textContent = a.totp ? "ligado" : "desligado";
  badge.className = "badge " + (a.totp ? "badge-ok" : "");
  $("#totp-off").hidden = a.totp || !$("#totp-enroll").hidden;
  $("#totp-on").hidden = !a.totp;
  if (a.totp) $("#totp-enroll").hidden = true;

  $("#sessions-list").replaceChildren(...a.sessions.map((s) => h("div", { class: "list-item" },
    h("div", { class: "grow" },
      h("div", { class: "title" }, describeAgent(s.user_agent), s.current ? h("span", { class: "badge badge-accent" }, "esta sessão") : null),
      h("div", { class: "sub" }, `IP ${s.ip} · entrou ${fmtDate(s.created)} · ativa ${fmtDate(s.last_seen)}`)),
    s.current ? null : h("button", { class: "btn btn-sm btn-danger", type: "button", onclick: () => revokeSession(s) }, "Encerrar"))));
  $("#revoke-others").disabled = a.sessions.length < 2;

  $("#users-list").replaceChildren(...a.users.map((u) => h("div", { class: "list-item" },
    h("span", { class: "avatar", style: { background: avatarColor(u.username) } }, u.username.slice(0, 1).toUpperCase()),
    h("div", { class: "grow" },
      h("div", { class: "title" }, u.username,
        u.username === a.username ? h("span", { class: "badge badge-accent" }, "você") : null,
        u.totp ? h("span", { class: "badge badge-ok" }, "2FA") : h("span", { class: "badge" }, "sem 2FA")),
      h("div", { class: "sub" }, `criado ${fmtDate(u.created_at)} · último login ${u.last_login ? fmtDate(u.last_login) : "nunca"}`)),
    u.username === a.username ? null : h("button", { class: "btn btn-sm btn-danger", type: "button", onclick: () => removeUser(u.username) }, "Remover"))));
}

async function revokeSession(s) {
  try {
    await api("DELETE", `/api/account/sessions/${encodeURIComponent(s.id)}`);
    toast("Sessão encerrada.", "ok");
  } catch (e) { toast(e.message, "bad"); }
  loadAccount();
}

$("#revoke-others").addEventListener("click", async () => {
  if (!confirm("Encerrar todas as suas outras sessões? Elas vão precisar fazer login de novo.")) return;
  try {
    const r = await api("POST", "/api/account/sessions/revoke-others");
    toast(`${r.revoked} sessão(ões) encerrada(s).`, "ok");
  } catch (e) { toast(e.message, "bad"); }
  loadAccount();
});

async function removeUser(name) {
  if (!confirm(`Remover o usuário “${name}”? As sessões dele são encerradas na hora.`)) return;
  try {
    await api("DELETE", `/api/users/${encodeURIComponent(name)}`);
    toast(`Usuário ${name} removido.`, "ok");
  } catch (e) { toast(e.message, "bad"); }
  loadAccount();
}

const userForm = $("#user-form");
userForm.addEventListener("submit", async (ev) => {
  ev.preventDefault();
  try {
    await api("POST", "/api/users", { username: userForm.username.value, password: userForm.password.value });
    toast(`Usuário ${userForm.username.value.trim().toLowerCase()} criado.`, "ok");
    userForm.reset();
  } catch (e) { toast(e.message, "bad"); }
  loadAccount();
});

const pwForm = $("#password-form");
pwForm.addEventListener("submit", async (ev) => {
  ev.preventDefault();
  if (pwForm.new.value !== pwForm.new2.value) { toast("As senhas novas não conferem.", "bad"); return; }
  try {
    const r = await api("POST", "/api/account/password", { current: pwForm.current.value, new: pwForm.new.value });
    pwForm.reset();
    toast(r.revoked ? `Senha trocada. ${r.revoked} outra(s) sessão(ões) encerrada(s).` : "Senha trocada.", "ok");
  } catch (e) { toast(e.message, "bad"); }
  loadAccount();
});

$("#totp-start").addEventListener("click", async () => {
  try {
    const r = await api("POST", "/api/account/2fa/start");
    $("#totp-qr").src = r.qr;
    $("#totp-secret").textContent = r.secret.match(/.{1,4}/g).join(" ");
    $("#totp-off").hidden = true;
    $("#totp-enroll").hidden = false;
    $("#totp-enroll").code.value = "";
    $("#totp-enroll").code.focus();
  } catch (e) { toast(e.message, "bad"); }
});

$("#totp-cancel").addEventListener("click", () => {
  $("#totp-enroll").hidden = true;
  $("#totp-qr").removeAttribute("src");
  $("#totp-secret").textContent = "";
  loadAccount();
});

$("#totp-enroll").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  try {
    await api("POST", "/api/account/2fa/enable", { code: ev.target.code.value });
    $("#totp-enroll").hidden = true;
    $("#totp-qr").removeAttribute("src");
    $("#totp-secret").textContent = "";
    toast("2FA ligado! A partir de agora o login pede o código do app.", "ok");
  } catch (e) { toast(e.message, "bad"); ev.target.code.select(); }
  loadAccount();
});

$("#totp-on").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  if (!confirm("Desligar o 2FA? Sua conta fica protegida só pela senha.")) return;
  try {
    await api("POST", "/api/account/2fa/disable", { password: ev.target.password.value, code: ev.target.code.value });
    ev.target.reset();
    toast("2FA desligado.", "ok");
  } catch (e) { toast(e.message, "bad"); }
  loadAccount();
});

// ---------- início ----------
boot().catch((e) => { if (e.status !== 401) toast(e.message, "bad"); });
