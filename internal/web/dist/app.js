'use strict';
// QuasarACS — interface do painel (sem framework; tudo escapado com esc()).
const $app = document.getElementById('app');
const esc = s => String(s ?? '').replace(/[&<>"']/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
let ME = null;

async function api(path, opts = {}) {
  const o = { method: opts.method || 'GET', headers: { 'X-QACS': '1' }, credentials: 'same-origin' };
  if (opts.body !== undefined) { o.headers['Content-Type'] = 'application/json'; o.body = typeof opts.body === 'string' ? opts.body : JSON.stringify(opts.body); }
  const r = await fetch('/api/v1' + path, o);
  let data = null; try { data = await r.json(); } catch (_) {}
  if (r.status === 403 && data && data.error === 'license_blocked') { blocked(data.message); throw new Error('license'); }
  if (r.status === 401 && data && data.error === 'unauthenticated') { ME = null; route(); throw new Error('auth'); }
  if (!r.ok) { const e = new Error((data && data.message) || ('Erro ' + r.status)); e.code = data && data.error; e.status = r.status; throw e; }
  return data;
}
const can = p => ME && ME.permissions.includes(p);
const fmtDate = s => s ? new Date(s).toLocaleString('pt-BR') : '—';
const ago = s => { if (!s) return 'nunca'; const d = (Date.now() - new Date(s)) / 1000; if (d < 60) return 'agora'; if (d < 3600) return Math.floor(d/60) + ' min'; if (d < 86400) return Math.floor(d/3600) + ' h'; return Math.floor(d/86400) + ' d'; };
const dur = s => { if (s == null) return '—'; s = +s; const d = Math.floor(s/86400), h = Math.floor(s%86400/3600), m = Math.floor(s%3600/60); return (d? d+'d ' : '') + h + 'h ' + m + 'm'; };
const fmtBytes = n => n == null ? '—' : n < 1e6 ? Math.max(1, Math.round(n / 1e3)) + ' KB' : n < 1e9 ? (n / 1e6).toFixed(1).replace('.', ',') + ' MB' : (n / 1e9).toFixed(2).replace('.', ',') + ' GB';
const dbm = v => v == null ? '—' : (+v).toFixed(2) + ' dBm';
const STATUS = { online: 'Online', offline: 'Offline', critical_signal: 'Sinal crítico' };
const pill = s => `<span class="pill ${esc(s)}">${esc(STATUS[s] || s)}</span>`;
const TASKS = { sync: 'Sincronizar agora', ping: 'Ping', traceroute: 'Traceroute', reboot: 'Reiniciar' };
const TSTATUS = { queued: 'Na fila', running: 'Rodando', done: 'Concluída', failed: 'Falhou', expired: 'Venceu' };

function blocked(msg) {
  $app.innerHTML = `<div class="center"><div class="card auth"><div class="brand">QuasarACS</div><h1>Acesso suspenso</h1>
    <p class="muted">${esc(msg || 'A licença deste servidor não está liberada na Central NQ.')}</p>
    <p class="small muted">As CPEs continuam sendo atendidas normalmente; só o painel fica bloqueado. Fale com o fornecedor do sistema.</p>
    <button class="btn block" id="retry">Verificar novamente</button></div></div>`;
  document.getElementById('retry').onclick = () => location.reload();
}

async function boot() {
  try {
    const lic = await api('/license/status');
    if (lic.enabled && !lic.allowed) return blocked(lic.reason);
    const st = await api('/setup/status');
    if (st.needs_setup) return setupScreen();
    try { ME = await api('/auth/me'); } catch (_) { ME = null; }
    route();
  } catch (e) { if (e.message !== 'license' && e.message !== 'auth') $app.innerHTML = `<div class="center err">${esc(e.message)}</div>`; }
}

function setupScreen() {
  $app.innerHTML = `<div class="center"><form class="card auth" id="f"><div class="brand">QuasarACS</div><h1>Configuração inicial</h1>
    <p class="muted small">Crie o primeiro administrador. Depois disso esta tela não aparece mais.</p>
    <label>Nome</label><input name="name" required autocomplete="name">
    <label>E-mail</label><input name="email" type="email" required autocomplete="username">
    <label>Senha (mínimo 8)</label><input name="password" type="password" minlength="8" required autocomplete="new-password">
    <label>Repita a senha</label><input name="password2" type="password" required autocomplete="new-password">
    <button class="btn primary block">Criar administrador</button><div class="err" id="e"></div></form></div>`;
  const f = document.getElementById('f');
  f.onsubmit = async ev => { ev.preventDefault(); const d = Object.fromEntries(new FormData(f));
    if (d.password !== d.password2) return document.getElementById('e').textContent = 'As senhas não conferem.';
    try { await api('/setup', { method: 'POST', body: d }); ME = await api('/auth/me'); history.replaceState(null, '', '/adocao'); route(); }
    catch (e) { document.getElementById('e').textContent = e.message; } };
}

function loginScreen() {
  $app.innerHTML = `<div class="center"><form class="card auth" id="f"><div class="brand">QuasarACS</div><h1>Entrar</h1>
    <label>E-mail</label><input name="email" type="email" required autocomplete="username">
    <label>Senha</label><input name="password" type="password" required autocomplete="current-password">
    <div id="t" hidden><label>Código do autenticador (2FA)</label><input name="totp" inputmode="numeric" maxlength="6" autocomplete="one-time-code"></div>
    <button class="btn primary block">Entrar</button><div class="err" id="e"></div></form></div>`;
  const f = document.getElementById('f');
  f.onsubmit = async ev => { ev.preventDefault();
    try { await api('/auth/login', { method: 'POST', body: Object.fromEntries(new FormData(f)) }); ME = await api('/auth/me'); route(); }
    catch (e) { if (e.code === 'totp_required') { document.getElementById('t').hidden = false; f.totp.focus(); }
      document.getElementById('e').textContent = e.message; } };
}

// ---------- navegação ----------
const PAGES = [
  ['/', 'Painel', 'cpes.view', pageDashboard],
  ['/cpes', 'CPEs', 'cpes.view', pageCPEs],
  ['/alertas', 'Alertas', 'cpes.view', pageAlerts],
  ['/sem-vinculo', 'Sem vínculo', 'cpes.view', pageUnlinked],
  ['/adocao', 'Adoção', 'settings.manage', pageAdoption],
  ['/drivers', 'Drivers', 'cpes.view', pageDrivers],
  ['/configuracoes', 'Configurações', 'settings.manage', pageSettings],
  ['/usuarios', 'Usuários', 'users.manage', pageUsers],
  ['/auditoria', 'Auditoria', 'audit.view', pageAudit],
  ['/sistema', 'Sistema', null, pageSystem],
  ['/conta', 'Minha conta', null, pageAccount],
];
function go(path) { history.pushState(null, '', path); route(); }
window.addEventListener('popstate', route);
document.addEventListener('click', e => { const a = e.target.closest('a[data-go]'); if (a) { e.preventDefault(); go(a.getAttribute('href')); } });

function route() {
  if (!ME) return loginScreen();
  const p = location.pathname;
  if (p.startsWith('/campo')) return fieldMode();
  if (p === '/abrir') return openLink();
  if (!can('cpes.view') && can('field.use')) return go('/campo');
  const nav = PAGES.filter(x => !x[2] || can(x[2]));
  $app.innerHTML = `<div class="layout"><nav class="side"><span class="brand">QuasarACS</span>
    ${nav.map(x => `<a href="${x[0]}" data-go data-nav="${x[0]}" class="${(x[0] === '/' ? p === '/' : p.startsWith(x[0])) ? 'active' : ''}">${x[1]}</a>`).join('')}
    ${can('field.use') ? '<a href="/campo" data-go>Modo Campo</a>' : ''}
    <div class="who">${esc(ME.name)}<br>${esc(ME.role_name)}<br><a href="#" id="logout">Sair</a></div></nav>
    <main class="main"><div id="topban"></div><div id="main"></div></main></div>`;
  document.getElementById('logout').onclick = async e => { e.preventDefault(); await api('/auth/logout', { method: 'POST' }); ME = null; go('/'); };
  if (can('cpes.view')) refreshSummary();
  const main = document.getElementById('main');
  const m = p.match(/^\/cpes\/([0-9a-f-]{36})/);
  if (m) return pageCPE(main, m[1]);
  const page = nav.find(x => x[0] === p) || nav[0];
  page[3](main).catch(e => { if (e.message !== 'auth' && e.message !== 'license') main.innerHTML = `<div class="err">${esc(e.message)}</div>`; });
}

// Alertas abertos no menu e aviso da guarda de disco no topo de toda tela.
async function refreshSummary() {
  try {
    const s = await api('/alerts/summary');
    const a = document.querySelector('a[data-nav="/alertas"]');
    if (a) a.innerHTML = 'Alertas' + (s.open ? `<span class="badge ${s.critical ? '' : 'warn'}">${s.open}</span>` : '');
    const b = document.getElementById('topban');
    if (b) b.innerHTML = s.disk_guard ? '<div class="banner bad">Histórico pausado por falta de espaço em disco (acima de 85%). O estado atual das CPEs continua sendo atualizado; o histórico volta sozinho abaixo de 80%.</div>' : '';
  } catch (_) {}
}

const ALERTS = { signal_critical: 'Sinal crítico', signal_degradation: 'Degradação de sinal', reboot_loop: 'CPE reiniciando',
  mass_offline: 'Queda em massa', high_temperature: 'Temperatura alta', disk_guard: 'Guarda de disco' };
const cpeLabel = a => a.cpe_id ? `<a href="/cpes/${esc(a.cpe_id)}" data-go class="mono">${esc(a.serial_number || a.cpe_id.slice(0, 8))}</a>` : '<span class="muted">—</span>';

// ---------- páginas ----------
async function pageDashboard(el) {
  const d = await api('/dashboard');
  const k = (v, l) => `<div class="card kpi"><div class="v">${esc(v ?? 0)}</div><div class="l">${l}</div></div>`;
  el.innerHTML = `<h2>Painel</h2><div class="kpis">${k(d.cpes_total, 'CPEs')}${k(d.cpes_online, 'Online')}${k(d.cpes_critical, 'Sinal crítico')}
    ${k(d.cpes_offline, 'Offline')}${k(d.cpes_unlinked, 'Sem vínculo')}${k(d.alerts_open, 'Alertas abertos')}${k(d.informs_per_min, 'Informes/min')}${k(d.queue_backlog, 'Fila')}</div>
    ${d.cpes_total ? '' : `<div class="banner">Nenhuma CPE informou ainda. Veja em <a href="/adocao" data-go>Adoção</a> o que configurar nas CPEs.</div>`}
    ${(d.alerts || []).length ? `<div class="card" style="margin-bottom:14px"><h3 style="margin-top:0">Alertas abertos</h3><table><tr><th>Tipo</th><th>Alerta</th><th>CPE</th><th>Desde</th></tr>
      ${d.alerts.map(a => `<tr><td><span class="pill ${esc(a.severity)}">${esc(ALERTS[a.type] || a.type)}</span></td><td>${esc(a.title)}</td><td>${cpeLabel(a)}</td><td>${ago(a.opened_at)}</td></tr>`).join('')}</table>
      <div class="small" style="margin-top:8px"><a href="/alertas" data-go>Ver todos</a></div></div>` : ''}
    <div class="card"><h3 style="margin-top:0">Por fabricante</h3><table><tr><th>Fabricante</th><th>CPEs</th></tr>
    ${(d.by_manufacturer || []).map(x => `<tr><td>${esc(x.manufacturer || '(sem nome)')}</td><td>${x.count}</td></tr>`).join('') || '<tr><td colspan=2 class="muted">—</td></tr>'}</table></div>`;
}

async function pageCPEs(el) {
  const qs = new URLSearchParams(location.search);
  el.innerHTML = `<h2>CPEs</h2><div class="toolbar"><input id="q" placeholder="Serial, login PPPoE, MAC, IP, modelo, assinante" value="${esc(qs.get('q') || '')}">
    <select id="st"><option value="">Todas</option><option value="online">Online</option><option value="critical_signal">Sinal crítico</option>
    <option value="offline">Offline</option><option value="unlinked">Sem vínculo</option><option value="generic">Driver genérico</option></select>
    ${can('cpes.sync') ? '<button class="btn" id="bulk">Sincronizar a lista</button>' : ''}<span id="bm" class="small muted" style="align-self:center"></span></div>
    <div class="card tbl" id="list"></div>`;
  const q = el.querySelector('#q'), st = el.querySelector('#st'); st.value = qs.get('status') || '';
  const bulk = el.querySelector('#bulk');
  if (bulk) bulk.onclick = async () => {
    const r0 = await api(`/cpes?q=${encodeURIComponent(q.value)}&status=${st.value}&page=1`);
    if (!r0.total) return;
    if (!confirm(`Pedir "Sincronizar agora" para ${r0.total} CPE(s) da lista (máximo 500 por vez)?`)) return;
    try { const r = await api('/cpes/bulk-sync', { method: 'POST', body: { q: q.value, status: st.value } }); el.querySelector('#bm').textContent = r.message; }
    catch (e) { el.querySelector('#bm').textContent = e.message; } };
  let page = 1, t;
  const load = async () => {
    const r = await api(`/cpes?q=${encodeURIComponent(q.value)}&status=${st.value}&page=${page}`);
    const pages = Math.max(1, Math.ceil(r.total / r.per_page));
    el.querySelector('#list').innerHTML = `<table><tr><th>Situação</th><th>Serial</th><th>Modelo</th><th>Login PPPoE</th><th>Assinante</th><th>Sinal RX</th><th>IP</th><th>Último informe</th></tr>
      ${r.items.map(c => `<tr class="click" data-id="${esc(c.id)}"><td>${pill(c.status)}</td><td class="mono">${esc(c.serial_number)}</td>
        <td>${esc(c.manufacturer)} ${esc(c.product_class)} ${c.driver_slug.startsWith('generic-') ? '<span class="pill generic">genérico</span>' : ''}</td>
        <td>${esc(c.pppoe_username || '—')}</td><td>${esc(c.subscriber_name || (c.pppoe_username ? '' : 'Sem vínculo'))}</td>
        <td>${dbm(c.rx_power)}</td><td class="mono">${esc(c.remote_ip || '')}</td><td>${ago(c.last_inform_at)}</td></tr>`).join('') || '<tr><td colspan=8 class="muted">Nenhuma CPE.</td></tr>'}</table>
      <div class="toolbar" style="margin-top:10px"><span class="muted">${r.total} CPEs · página ${page} de ${pages}</span>
      <button class="btn" id="prev" ${page <= 1 ? 'disabled' : ''}>Anterior</button><button class="btn" id="next" ${page >= pages ? 'disabled' : ''}>Próxima</button></div>`;
    el.querySelectorAll('tr[data-id]').forEach(tr => tr.onclick = () => go('/cpes/' + tr.dataset.id));
    el.querySelector('#prev').onclick = () => { page--; load(); }; el.querySelector('#next').onclick = () => { page++; load(); };
  };
  q.oninput = () => { clearTimeout(t); t = setTimeout(() => { page = 1; load(); }, 300); };
  st.onchange = () => { page = 1; load(); };
  await load();
}

async function pageAlerts(el) {
  const qs = new URLSearchParams(location.search);
  const status = qs.get('status') === 'closed' ? 'closed' : 'open', type = qs.get('type') || '';
  const list = await api(`/alerts?status=${status}&type=${encodeURIComponent(type)}`);
  const set = (k, v) => { const u = new URLSearchParams(location.search); v ? u.set(k, v) : u.delete(k); history.replaceState(null, '', '/alertas?' + u); pageAlerts(el); };
  el.innerHTML = `<h2>Alertas</h2>
    <div class="tabs"><a href="#" data-s="open" class="${status === 'open' ? 'active' : ''}">Abertos</a><a href="#" data-s="closed" class="${status === 'closed' ? 'active' : ''}">Fechados (30 dias)</a></div>
    <div class="toolbar"><select id="ty"><option value="">Todos os tipos</option>${Object.entries(ALERTS).map(([k, v]) => `<option value="${k}" ${k === type ? 'selected' : ''}>${v}</option>`).join('')}</select></div>
    <p class="small muted">Um alerta fecha sozinho quando a condição some. Reconhecer só registra que alguém já está cuidando.</p>
    <div class="card tbl"><table><tr><th>Tipo</th><th>Alerta</th><th>CPE</th><th>Assinante</th><th>Aberto</th><th>${status === 'open' ? 'Última verificação' : 'Fechado'}</th><th>Reconhecido</th></tr>
    ${list.map(a => `<tr><td><span class="pill ${esc(a.severity)}">${esc(ALERTS[a.type] || a.type)}</span></td><td style="white-space:normal">${esc(a.title)}</td>
      <td>${cpeLabel(a)}<div class="small muted">${esc([a.manufacturer, a.product_class].filter(Boolean).join(' '))}</div></td>
      <td>${esc(a.subscriber_name || a.pppoe_username || '')}</td><td title="${esc(fmtDate(a.opened_at))}">${ago(a.opened_at)}</td>
      <td>${status === 'open' ? ago(a.last_seen_at) : fmtDate(a.closed_at)}</td>
      <td>${a.ack_by ? esc(a.ack_by) + ' <span class="small muted">' + ago(a.ack_at) + '</span>' : (status === 'open' && can('alerts.manage') ? `<a href="#" data-ack="${a.id}">Reconhecer</a>` : '—')}</td></tr>`).join('')
      || `<tr><td colspan=7 class="muted">${status === 'open' ? 'Nenhum alerta aberto.' : 'Nenhum alerta fechado.'}</td></tr>`}</table></div>
    <div class="card" id="rules" style="margin-top:14px"></div>`;
  el.querySelectorAll('[data-s]').forEach(a => a.onclick = e => { e.preventDefault(); set('status', a.dataset.s === 'closed' ? 'closed' : ''); });
  el.querySelector('#ty').onchange = e => set('type', e.target.value);
  el.querySelectorAll('[data-ack]').forEach(a => a.onclick = async e => { e.preventDefault(); await api(`/alerts/${a.dataset.ack}/ack`, { method: 'POST' }); pageAlerts(el); });
  const R = el.querySelector('#rules'), rr = await api('/alert-rules'), edit = can('alerts.manage');
  const desc = {
    signal_critical: ['Sinal crítico', `RX abaixo de ${rr.signal_critical_dbm} dBm (ajuste em Adoção) ou acima do limite (saturação)`, 'acima de (dBm)', null],
    signal_degradation: ['Degradação de sinal', 'RX da última hora caiu, comparado com a mesma hora da janela', 'queda (dB)', 'janela (min)'],
    reboot_loop: ['CPE reiniciando', 'Número de reinícios dentro da janela', 'reinícios', 'janela (min)'],
    mass_offline: ['Queda em massa', 'CPEs que pararam de informar na mesma janela: um alerta só, não um por CPE', 'CPEs', 'janela (min)'],
    high_temperature: ['Temperatura alta', 'Temperatura do transceptor', 'acima de (°C)', null],
  };
  R.innerHTML = `<h3 style="margin-top:0">Regras</h3>${rr.rules.map(x => { const d = desc[x.type] || [x.type, '', 'limite', 'janela'];
    return `<div class="rule" data-rule="${esc(x.type)}"><div><b>${d[0]}</b><div class="small muted">${d[1]}</div></div>
      <div><div class="small muted">${d[2]}</div><input type="number" step="0.5" name="threshold" value="${esc(x.threshold)}" ${edit ? '' : 'disabled'}></div>
      <div>${d[3] ? `<div class="small muted">${d[3]}</div><input type="number" name="window_min" value="${esc(x.window_min)}" ${edit ? '' : 'disabled'}>` : ''}</div>
      <div><label style="margin:0"><input type="checkbox" name="enabled" ${x.enabled ? 'checked' : ''} ${edit ? '' : 'disabled'} style="width:auto"> ligada</label></div></div>`; }).join('')}
    ${edit ? '<div class="actions" style="margin-top:12px"><button class="btn primary" id="sv">Salvar regras</button><span id="rm" class="small muted" style="align-self:center"></span></div>' : ''}`;
  const sv = R.querySelector('#sv');
  if (sv) sv.onclick = async () => {
    try { for (const row of R.querySelectorAll('[data-rule]')) {
        const body = { enabled: row.querySelector('[name=enabled]').checked, threshold: +row.querySelector('[name=threshold]').value };
        const wi = row.querySelector('[name=window_min]'); if (wi) body.window_min = +wi.value;
        await api('/alert-rules/' + row.dataset.rule, { method: 'PUT', body }); }
      R.querySelector('#rm').textContent = 'Salvo. Vale na próxima verificação (até 1 minuto).'; }
    catch (e) { R.querySelector('#rm').textContent = e.message; } };
}

async function pageUnlinked(el) {
  const r = await api('/cpes?status=unlinked&page=1');
  el.innerHTML = `<h2>Sem vínculo</h2><p class="muted">CPEs sem login PPPoE lido (bridge, IPoE, IP fixo) e sem vínculo manual. Informe o login ou o código do assinante para vincular.</p>
    <div class="card tbl"><table><tr><th>Serial</th><th>Modelo</th><th>IP</th><th>Situação</th><th>Vista pela 1.ª vez</th><th>Último informe</th>${can('cpes.link') ? '<th>Vincular a</th>' : ''}</tr>
    ${r.items.map(c => `<tr><td class="mono"><a href="/cpes/${esc(c.id)}" data-go>${esc(c.serial_number)}</a></td><td>${esc(c.manufacturer)} ${esc(c.product_class)}</td>
      <td class="mono">${esc(c.remote_ip || '')}</td><td>${pill(c.status)}</td><td>${ago(c.first_seen_at)}</td><td>${ago(c.last_inform_at)}</td>
      ${can('cpes.link') ? `<td><div class="copy"><input data-lk="${esc(c.id)}" placeholder="Login ou código" style="min-width:160px"><button class="btn" data-lkb="${esc(c.id)}">Vincular</button></div><div class="small err" id="lm-${esc(c.id)}"></div></td>` : ''}</tr>`).join('')
      || `<tr><td colspan=7 class="muted">Todas as CPEs estão vinculadas.</td></tr>`}</table>
    ${r.total > r.items.length ? `<div class="small muted" style="margin-top:8px">Mostrando ${r.items.length} de ${r.total}. Use a busca em <a href="/cpes?status=unlinked" data-go>CPEs</a> para achar as outras.</div>` : ''}</div>`;
  el.querySelectorAll('[data-lkb]').forEach(b => b.onclick = async () => { const id = b.dataset.lkb, v = el.querySelector(`[data-lk="${id}"]`).value;
    try { await api(`/cpes/${id}/link`, { method: 'PUT', body: { login: v } }); pageUnlinked(el); } catch (e) { el.querySelector('#lm-' + id).textContent = e.message; } });
}

function chart(points, key, label, unit) {
  const pts = points.filter(p => p[key] != null);
  if (pts.length < 2) return `<div class="muted small">${label}: sem histórico suficiente.</div>`;
  const W = 600, H = 150, vs = pts.map(p => +p[key]), t0 = new Date(pts[0].ts), t1 = new Date(pts[pts.length - 1].ts);
  let mn = Math.min(...vs), mx = Math.max(...vs); if (mx - mn < 1) { mn -= 1; mx += 1; }
  const x = p => (new Date(p.ts) - t0) / Math.max(1, t1 - t0) * (W - 40) + 35, y = v => H - 18 - (v - mn) / (mx - mn) * (H - 30);
  const path = pts.map((p, i) => (i ? 'L' : 'M') + x(p).toFixed(1) + ' ' + y(+p[key]).toFixed(1)).join(' ');
  return `<div class="small muted">${label} (${unit})</div><svg class="chart" viewBox="0 0 ${W} ${H}" preserveAspectRatio="none">
    <text x="0" y="${y(mx) + 4}" fill="#8b97b0" font-size="10">${mx.toFixed(1)}</text><text x="0" y="${y(mn) + 4}" fill="#8b97b0" font-size="10">${mn.toFixed(1)}</text>
    <path d="${path}" fill="none" stroke="#4f8cff" stroke-width="1.6"/></svg>`;
}

async function pageCPE(el, id) {
  const c = await api('/cpes/' + id);
  const tab = new URLSearchParams(location.search).get('tab') || 'geral';
  const wifi = (c.wifi || []).map(w => `${esc(w.ssid || 'rede ' + w.index)} (${esc(w.band || '?')} GHz${w.channel ? ', canal ' + w.channel : ''}): ${w.clients} cliente(s)${w.enabled ? '' : ' — desligada'}`).join('<br>') || '—';
  const res = c.resources || {};
  el.innerHTML = `<div class="toolbar"><a href="/cpes" data-go>← CPEs</a></div>
    <h2>${esc(c.manufacturer)} ${esc(c.product_class)} <span class="mono muted">${esc(c.serial_number)}</span> ${pill(c.status)}</h2>
    <div class="actions">${can('cpes.sync') ? '<button class="btn" data-t="sync">Sincronizar agora</button>' : ''}
      ${can('cpes.diagnostics') ? '<button class="btn" data-t="ping">Ping</button><button class="btn" data-t="traceroute">Traceroute</button>' : ''}
      ${can('cpes.reboot') ? '<button class="btn danger" data-t="reboot">Reiniciar</button>' : ''}</div><div id="tmsg" class="okmsg"></div>
    <div class="tabs">${[['geral','Geral'],['historico','Histórico'],['hosts','Dispositivos'],['acoes','Ações'],['eventos','Eventos']].map(t => `<a href="?tab=${t[0]}" data-tab="${t[0]}" class="${tab === t[0] ? 'active' : ''}">${t[1]}</a>`).join('')}</div>
    <div id="tab"></div>`;
  el.querySelectorAll('[data-tab]').forEach(a => a.onclick = e => { e.preventDefault(); history.replaceState(null, '', '?tab=' + a.dataset.tab); pageCPE(el, id); });
  el.querySelectorAll('[data-t]').forEach(b => b.onclick = async () => {
    const t = b.dataset.t; let host;
    if (t === 'reboot' && !confirm('Reiniciar esta CPE? O cliente fica sem internet por 1 a 3 minutos.')) return;
    if (t === 'ping' || t === 'traceroute') { host = prompt('Destino (IP ou nome):', '8.8.8.8'); if (!host) return; }
    try { const r = await api(`/cpes/${id}/tasks`, { method: 'POST', body: { type: t, host } }); el.querySelector('#tmsg').textContent = TASKS[t] + ': ' + (r.message || 'na fila.'); }
    catch (e) { el.querySelector('#tmsg').textContent = e.message; }
  });
  const T = el.querySelector('#tab');
  if (tab === 'geral') {
    T.innerHTML = `<div class="grid2"><div class="card"><h3 style="margin-top:0">Fibra e conexão</h3><div class="kv">
      <div>Sinal RX</div><div>${dbm(c.rx_power)}</div><div>Sinal TX</div><div>${dbm(c.tx_power)}</div>
      <div>Temperatura</div><div>${c.temperature == null ? '—' : esc(c.temperature) + ' °C'}</div>
      <div>PPPoE</div><div>${esc(c.pppoe_username || '—')} ${c.pppoe_status ? '(' + esc(c.pppoe_status) + ')' : ''}</div>
      <div>PPPoE conectado há</div><div>${dur(c.pppoe_uptime_s)}</div><div>IP WAN</div><div class="mono">${esc(c.wan_ip || '—')}</div>
      <div>IP do informe</div><div class="mono">${esc(c.remote_ip || '—')}</div><div>MAC WAN</div><div class="mono">${esc(c.mac_wan || '—')}</div></div></div>
      <div class="card"><h3 style="margin-top:0">Equipamento</h3><div class="kv">
      <div>Assinante</div><div>${esc(c.subscriber_name || (c.subscriber_id ? c.pppoe_base : 'Sem vínculo'))} ${c.link_source ? '<span class="pill">' + esc(c.link_source === 'manual' ? 'manual' : 'pelo PPPoE') + '</span>' : ''}</div>
      <div>Firmware</div><div>${esc(c.software_version || '—')}</div><div>Hardware</div><div>${esc(c.hardware_version || '—')}</div>
      <div>Modelo de dados</div><div>${esc((c.data_model || '').toUpperCase())}</div>
      <div>Driver</div><div>${esc(c.driver ? c.driver.name : c.driver_slug)} ${c.driver && c.driver.status === 'generic' ? '<span class="pill generic">genérico</span>' : ''}</div>
      <div>Ligada há</div><div>${dur(c.uptime_s)}</div><div>CPU / memória</div><div>${res.cpu_pct ?? '—'}% / ${res.mem_pct ?? '—'}%</div>
      <div>Último informe</div><div>${fmtDate(c.last_inform_at)}</div><div>Intervalo de informe</div><div>${c.inform_interval_s || '—'} s ${c.interval_state === 'refused' ? '(a CPE recusou a gravação)' : ''}</div>
      <div>Connection Request</div><div>${esc({ set: 'credenciais gravadas', refused: 'a CPE recusou', '': 'ainda não gravado' }[c.conn_req_state] || c.conn_req_state)}</div>
      <div>Vista pela 1.ª vez</div><div>${fmtDate(c.first_seen_at)}</div></div></div>
      <div class="card"><h3 style="margin-top:0">Wi-Fi</h3>${wifi}</div>
      ${can('cpes.link') ? `<div class="card"><h3 style="margin-top:0">Vínculo manual</h3><p class="small muted">Para CPE sem PPPoE (bridge, IPoE). Com PPPoE o vínculo é automático pelo login.</p>
        <div class="copy"><input id="lk" placeholder="Login ou código do assinante"><button class="btn" id="lkb">Vincular</button></div>
        ${c.link_source === 'manual' ? '<button class="btn" id="lka" style="margin-top:8px">Voltar ao automático</button>' : ''}<div id="lkm" class="small muted"></div></div>` : ''}</div>`;
    const lkb = T.querySelector('#lkb');
    if (lkb) lkb.onclick = async () => { try { await api(`/cpes/${id}/link`, { method: 'PUT', body: { login: T.querySelector('#lk').value } }); pageCPE(el, id); } catch (e) { T.querySelector('#lkm').textContent = e.message; } };
    const lka = T.querySelector('#lka');
    if (lka) lka.onclick = async () => { await api(`/cpes/${id}/link`, { method: 'PUT', body: { auto: true } }); pageCPE(el, id); };
  } else if (tab === 'historico') {
    T.innerHTML = `<div class="toolbar"><select id="h"><option value="24">24 horas</option><option value="168">7 dias</option><option value="720">30 dias</option></select></div><div class="card" id="ch"></div>`;
    const h = T.querySelector('#h');
    const load = async () => { const pts = await api(`/cpes/${id}/metrics?hours=${h.value}`);
      T.querySelector('#ch').innerHTML = chart(pts, 'rx_power', 'Sinal RX', 'dBm') + chart(pts, 'temperature', 'Temperatura', '°C') +
        chart(pts, 'hosts_total', 'Dispositivos ativos', 'qtd') + chart(pts, 'cpu_pct', 'CPU', '%') + `<div class="small muted">${pts.length} leituras</div>`; };
    h.onchange = load; await load();
  } else if (tab === 'hosts') {
    const hs = await api(`/cpes/${id}/hosts`);
    T.innerHTML = `<div class="card tbl"><table><tr><th>Ativo</th><th>Nome</th><th>MAC</th><th>IP</th><th>Interface</th><th>Visto pela última vez</th></tr>
      ${hs.map(x => `<tr><td>${x.active ? 'sim' : 'não'}</td><td>${esc(x.hostname || '—')}</td><td class="mono">${esc(x.mac)}</td><td class="mono">${esc(x.ip)}</td><td>${esc(x.interface)}</td><td>${ago(x.last_seen_at)}</td></tr>`).join('') || '<tr><td colspan=6 class="muted">Nenhum dispositivo lido.</td></tr>'}</table></div>`;
  } else if (tab === 'acoes') {
    const ts = await api(`/cpes/${id}/tasks`);
    T.innerHTML = `<div class="card tbl"><table><tr><th>Ação</th><th>Situação</th><th>Pedida por</th><th>Quando</th><th>Resultado</th></tr>
      ${ts.map(x => `<tr><td>${esc(TASKS[x.type] || x.type)}${x.params && x.params.host ? ' → ' + esc(x.params.host) : ''}</td><td><span class="pill ${esc(x.status)}">${esc(TSTATUS[x.status] || x.status)}</span></td>
        <td>${esc(x.requested_by)}</td><td>${fmtDate(x.created_at)}</td><td style="white-space:normal" class="small mono">${esc(x.result ? JSON.stringify(x.result) : x.error_code)}</td></tr>`).join('') || '<tr><td colspan=5 class="muted">Nenhuma ação.</td></tr>'}</table></div>`;
  } else {
    const evs = await api(`/cpes/${id}/events`);
    T.innerHTML = `<div class="card tbl"><table><tr><th>Quando</th><th>Evento</th><th>Detalhe</th></tr>
      ${evs.map(x => `<tr><td>${fmtDate(x.ts)}</td><td>${esc(x.type)}</td><td class="small mono" style="white-space:normal">${esc(x.detail ? JSON.stringify(x.detail) : '')}</td></tr>`).join('') || '<tr><td colspan=3 class="muted">Sem eventos.</td></tr>'}</table></div>`;
  }
}

async function pageAdoption(el) {
  const s = await api('/settings/acs');
  const sys = await api('/system');
  const url = s.acs_public_url || `http://${location.hostname}:${s.cwmp_port}/`;
  const copy = (id, v, secretField) => `<div class="copy"><input id="${id}" readonly value="${esc(v)}" ${secretField ? 'type="password"' : ''}><button class="btn" data-copy="${id}">Copiar</button>${secretField ? `<button class="btn" data-show="${id}">Mostrar</button>` : ''}</div>`;
  el.innerHTML = `<h2>Adoção das CPEs</h2>
    <p class="muted">As CPEs começam sem ACS configurado. Em cada uma (pelo técnico em campo ou por acesso remoto), em <b>TR-069 / ACS / Gerenciamento remoto</b>, preencha:</p>
    <div class="grid2"><div class="card"><div class="kv" style="grid-template-columns:120px 1fr;align-items:center">
      <div>URL do ACS</div><div>${copy('u', url)}</div><div>Usuário</div><div>${copy('us', s.acs_username)}</div>
      <div>Senha</div><div>${copy('pw', s.acs_password, true)}</div><div>Informe periódico</div><div>ligado (o ACS ajusta o intervalo sozinho)</div>
      <div>Connection Request</div><div>deixe em branco: o ACS grava usuário e senha próprios em cada CPE</div></div>
      <p class="small muted">A CPE precisa alcançar este servidor na porta ${esc(s.cwmp_port)} e estar numa destas redes: ${esc(sys.cpe_networks.join(', '))}.</p></div>
    <form class="card" id="f"><h3 style="margin-top:0">Configurações</h3>
      <label>URL do ACS mostrada aos técnicos (opcional)</label><input name="acs_public_url" value="${esc(s.acs_public_url)}" placeholder="${esc(url)}">
      <label>Intervalo de informe (segundos; faixa de ${esc(s.tier)} CPEs)</label><input name="inform_interval_s" type="number" min="60" max="86400" value="${esc(s.inform_interval_s)}">
      <label>Sinal crítico abaixo de (dBm)</label><input name="signal_critical_dbm" type="number" step="0.5" value="${esc(s.signal_critical_dbm)}">
      <label>Sinal de atenção abaixo de (dBm)</label><input name="signal_warning_dbm" type="number" step="0.5" value="${esc(s.signal_warning_dbm)}">
      <label><input type="checkbox" name="allow_basic" ${s.allow_basic ? 'checked' : ''} style="width:auto"> Aceitar autenticação Basic (só CPEs antigas sem Digest)</label>
      <label><input type="checkbox" name="conn_req_enabled" ${s.conn_req_enabled ? 'checked' : ''} style="width:auto"> Gravar credenciais de Connection Request nas CPEs</label>
      <div class="actions" style="margin-top:14px"><button class="btn primary">Salvar</button><button type="button" class="btn danger" id="regen">Gerar nova senha do ACS</button></div>
      <div id="m" class="okmsg"></div></form></div>`;
  el.querySelectorAll('[data-copy]').forEach(b => b.onclick = () => { const i = el.querySelector('#' + b.dataset.copy); navigator.clipboard && navigator.clipboard.writeText(i.value); b.textContent = 'Copiado'; });
  el.querySelectorAll('[data-show]').forEach(b => b.onclick = () => { const i = el.querySelector('#' + b.dataset.show); i.type = i.type === 'password' ? 'text' : 'password'; });
  const f = el.querySelector('#f');
  f.onsubmit = async e => { e.preventDefault();
    const body = { acs_public_url: f.acs_public_url.value, inform_interval_s: +f.inform_interval_s.value, signal_critical_dbm: +f.signal_critical_dbm.value,
      signal_warning_dbm: +f.signal_warning_dbm.value, allow_basic: f.allow_basic.checked, conn_req_enabled: f.conn_req_enabled.checked };
    try { await api('/settings/acs', { method: 'PUT', body }); el.querySelector('#m').textContent = 'Salvo.'; } catch (x) { el.querySelector('#m').textContent = x.message; } };
  el.querySelector('#regen').onclick = async () => { if (!confirm('Gerar nova senha? Todas as CPEs já configuradas precisarão da senha nova.')) return;
    await api('/settings/acs', { method: 'PUT', body: { regenerate_password: true } }); pageAdoption(el); };
}

async function pageDrivers(el) {
  const ds = await api('/drivers');
  el.innerHTML = `<h2>Drivers</h2><p class="muted">Cada driver traduz os parâmetros de uma família de CPEs. CPE sem driver próprio usa o genérico (TR-098 ou TR-181).</p>
    ${can('drivers.manage') ? '<div class="toolbar"><input type="file" id="file" accept=".json,application/json" style="max-width:340px"><button class="btn" id="imp">Importar driver ou pacote</button><span id="m" class="small muted"></span></div>' : ''}
    <div class="card tbl"><table><tr><th>Driver</th><th>Situação</th><th>Modelo</th><th>Fabricante</th><th>Classe</th><th>Origem</th><th>CPEs</th><th></th></tr>
    ${ds.map(d => `<tr><td>${esc(d.name)}<div class="small muted mono">${esc(d.slug)}</div></td><td><span class="pill ${d.status === 'generic' ? 'generic' : ''}">${esc({ homologated: 'homologado', community: 'comunidade', generic: 'genérico' }[d.status] || d.status)}</span></td>
      <td>${esc((d.data_model || 'qualquer').toUpperCase())}</td><td class="mono small">${esc(d.manufacturer || '*')}</td><td class="mono small">${esc(d.product_class || '*')}</td>
      <td>${d.source === 'builtin' ? 'embutido' : 'enviado'}</td><td>${d.cpes}</td>
      <td>${can('drivers.manage') ? `<a href="/api/v1/drivers/${esc(d.slug)}/export">Exportar</a>${d.source === 'upload' ? ` · <a href="#" data-del="${esc(d.slug)}">Apagar</a>` : ''}` : ''}</td></tr>`).join('')}</table></div>`;
  const imp = el.querySelector('#imp');
  if (imp) imp.onclick = async () => { const f = el.querySelector('#file').files[0]; if (!f) return;
    try { const r = await api('/drivers', { method: 'POST', body: await f.text() }); el.querySelector('#m').textContent = 'Importados: ' + r.imported.join(', '); setTimeout(() => pageDrivers(el), 800); }
    catch (e) { el.querySelector('#m').textContent = e.message; } };
  el.querySelectorAll('[data-del]').forEach(a => a.onclick = async e => { e.preventDefault(); if (!confirm('Apagar o driver ' + a.dataset.del + '?')) return; await api('/drivers/' + a.dataset.del, { method: 'DELETE' }); pageDrivers(el); });
}

async function pageUsers(el) {
  const [us, roles] = await Promise.all([api('/users'), api('/roles')]);
  const ropt = sel => roles.map(r => `<option value="${r.id}" ${r.id === sel ? 'selected' : ''}>${esc(r.name)}</option>`).join('');
  el.innerHTML = `<h2>Usuários</h2><div class="card tbl"><table><tr><th>Nome</th><th>E-mail</th><th>Perfil</th><th>2FA</th><th>Ativo</th><th>Último login</th><th></th></tr>
    ${us.map(u => `<tr><td>${esc(u.name)}</td><td>${esc(u.email)}</td><td><select data-role="${u.id}" style="width:auto">${ropt(u.role_id)}</select></td>
      <td>${u.totp_enabled ? 'ligado' : '—'}</td><td>${u.active ? 'sim' : 'não'}</td><td>${fmtDate(u.last_login_at)}</td>
      <td><a href="#" data-act="${u.id}" data-v="${!u.active}">${u.active ? 'Desativar' : 'Ativar'}</a> · <a href="#" data-pw="${u.id}">Nova senha</a>${u.totp_enabled ? ` · <a href="#" data-2fa="${u.id}">Zerar 2FA</a>` : ''}</td></tr>`).join('')}</table></div>
    <form class="card" id="f" style="margin-top:14px;max-width:520px"><h3 style="margin-top:0">Novo usuário</h3>
      <label>Nome</label><input name="name" required><label>E-mail</label><input name="email" type="email" required>
      <label>Senha inicial</label><input name="password" type="password" minlength="8" required><label>Perfil</label><select name="role_id">${ropt(0)}</select>
      <button class="btn primary block">Criar</button><div class="err" id="e"></div></form>`;
  const upd = async (id, body) => { try { await api('/users/' + id, { method: 'PUT', body }); pageUsers(el); } catch (e) { alert(e.message); } };
  el.querySelectorAll('[data-role]').forEach(s => s.onchange = () => upd(s.dataset.role, { role_id: +s.value }));
  el.querySelectorAll('[data-act]').forEach(a => a.onclick = e => { e.preventDefault(); upd(a.dataset.act, { active: a.dataset.v === 'true' }); });
  el.querySelectorAll('[data-pw]').forEach(a => a.onclick = e => { e.preventDefault(); const p = prompt('Nova senha (mínimo 8):'); if (p) upd(a.dataset.pw, { password: p }); });
  el.querySelectorAll('[data-2fa]').forEach(a => a.onclick = e => { e.preventDefault(); if (confirm('Desligar o 2FA deste usuário?')) upd(a.dataset['2fa'], { reset_2fa: true }); });
  const f = el.querySelector('#f');
  f.onsubmit = async e => { e.preventDefault(); const d = Object.fromEntries(new FormData(f)); d.role_id = +d.role_id;
    try { await api('/users', { method: 'POST', body: d }); pageUsers(el); } catch (x) { el.querySelector('#e').textContent = x.message; } };
}

async function pageAudit(el) {
  const rows = await api('/audit');
  el.innerHTML = `<h2>Auditoria (30 dias)</h2><div class="card tbl"><table><tr><th>Quando</th><th>Quem</th><th>IP</th><th>Ação</th><th>Situação</th><th>Detalhe</th></tr>
    ${rows.map(a => `<tr><td>${fmtDate(a.created_at)}</td><td>${esc(a.actor_name || a.actor_type)}</td><td class="mono">${esc(a.ip)}</td><td>${esc(a.action)}</td>
      <td>${esc(a.status)}</td><td class="small mono" style="white-space:normal">${esc(a.error_detail || (a.new_value ? JSON.stringify(a.new_value) : ''))}</td></tr>`).join('')}</table></div>`;
}

async function pageSystem(el) {
  const [s, lic] = await Promise.all([api('/system'), api('/license/status')]);
  const m = s.metrics || {};
  el.innerHTML = `<h2>Sistema</h2><div class="grid2"><div class="card"><div class="kv">
    <div>Versão</div><div>${esc(s.version)} ${s.commit ? '<span class="mono muted">' + esc(s.commit.slice(0, 7)) + '</span>' : ''}</div>
    <div>Banco</div><div class="mono">${esc(s.migration)}</div><div>Porta CWMP</div><div>${esc(s.cwmp_addr)} ${s.cwmp_tls ? '+ HTTPS' : '(HTTP + Digest)'}</div>
    <div>Faixa</div><div>${esc(m.tier)} CPEs</div><div>Informes/min</div><div>${esc(m.informs_per_min ?? '—')}</div><div>Fila</div><div>${esc(m.queue_backlog ?? '—')}</div>
    <div>Disco livre</div><div>${esc(m.disk_free_pct ?? '—')}%</div></div></div>
    <div class="card"><h3 style="margin-top:0">Licença (Central NQ)</h3><div class="kv">
    <div>Situação</div><div>${!lic.enabled ? 'desligada (desenvolvimento)' : lic.allowed ? 'liberada' : 'bloqueada'}</div>
    <div>Cliente</div><div>${esc(lic.customer_name || '—')}</div><div>Plano</div><div>${esc(lic.plan_name || '—')}</div>
    <div>Último contato</div><div>${fmtDate(lic.last_ok_at)}</div><div>Válida até</div><div>${fmtDate(lic.valid_until)}</div>
    ${lic.last_error ? `<div>Último erro</div><div class="err">${esc(lic.last_error)}</div>` : ''}</div>
    ${can('settings.manage') && lic.enabled ? '<button class="btn" id="chk" style="margin-top:12px">Verificar agora</button>' : ''}</div></div>`;
  const chk = el.querySelector('#chk'); if (chk) chk.onclick = async () => { chk.disabled = true; await api('/license/refresh', { method: 'POST' }); pageSystem(el); };
}

async function pageAccount(el) {
  el.innerHTML = `<h2>Minha conta</h2><div class="grid2"><form class="card" id="pw"><h3 style="margin-top:0">Trocar senha</h3>
    <label>Senha atual</label><input name="current" type="password" required><label>Nova senha</label><input name="new" type="password" minlength="8" required>
    <button class="btn primary block">Trocar</button><div id="pm" class="small"></div></form>
    <div class="card"><h3 style="margin-top:0">Verificação em duas etapas</h3><div id="tf"></div></div></div>`;
  const pw = el.querySelector('#pw');
  pw.onsubmit = async e => { e.preventDefault(); try { await api('/auth/password', { method: 'POST', body: Object.fromEntries(new FormData(pw)) }); el.querySelector('#pm').textContent = 'Senha trocada.'; } catch (x) { el.querySelector('#pm').textContent = x.message; } };
  const tf = el.querySelector('#tf');
  if (ME.totp_enabled) {
    tf.innerHTML = `<p>Ligada.</p><label>Código atual para desligar</label><input id="c" maxlength="6"><button class="btn block" id="off">Desligar</button><div id="m" class="err"></div>`;
    tf.querySelector('#off').onclick = async () => { try { await api('/auth/2fa/disable', { method: 'POST', body: { code: tf.querySelector('#c').value } }); ME = await api('/auth/me'); pageAccount(el); } catch (x) { tf.querySelector('#m').textContent = x.message; } };
  } else {
    tf.innerHTML = `<p class="muted">Use um aplicativo autenticador (Google Authenticator, Authy, Microsoft Authenticator).</p><button class="btn" id="on">Ligar</button>`;
    tf.querySelector('#on').onclick = async () => { const r = await api('/auth/2fa/setup', { method: 'POST' });
      tf.innerHTML = `<p class="small">No aplicativo, adicione a conta com a chave abaixo (digitando) e confirme com o código gerado.</p>
        <div class="copy"><input readonly value="${esc(r.secret)}" class="mono"></div><p class="small muted mono" style="word-break:break-all">${esc(r.otpauth_url)}</p>
        <label>Código de 6 dígitos</label><input id="c" maxlength="6"><button class="btn primary block" id="ok">Confirmar</button><div id="m" class="err"></div>`;
      tf.querySelector('#ok').onclick = async () => { try { await api('/auth/2fa/enable', { method: 'POST', body: { code: tf.querySelector('#c').value } }); ME = await api('/auth/me'); pageAccount(el); } catch (x) { tf.querySelector('#m').textContent = x.message; } }; };
  }
}

// ---------- Modo Campo (celular do técnico) ----------
function fieldMode() {
  $app.innerHTML = `<div class="field"><div class="toolbar" style="justify-content:space-between"><span class="brand">QuasarACS · Campo</span>
    ${can('cpes.view') ? '<a href="/" data-go>Painel</a>' : '<a href="#" id="lo">Sair</a>'}</div>
    <input id="q" placeholder="Serial da etiqueta, login PPPoE ou MAC" autofocus><div id="r" style="margin-top:12px"></div></div>`;
  const lo = document.getElementById('lo'); if (lo) lo.onclick = async e => { e.preventDefault(); await api('/auth/logout', { method: 'POST' }); ME = null; route(); };
  const q = document.getElementById('q'), R = document.getElementById('r'); let t;
  q.oninput = () => { clearTimeout(t); t = setTimeout(async () => {
    if (q.value.trim().length < 4) { R.innerHTML = ''; return; }
    try { const xs = await api('/field/search?q=' + encodeURIComponent(q.value.trim()));
      R.innerHTML = xs.map(c => `<div class="card" style="margin-bottom:10px"><div class="toolbar" style="justify-content:space-between"><b>${esc(c.manufacturer)} ${esc(c.product_class)}</b>${pill(c.status)}</div>
        <div class="mono small muted">${esc(c.serial_number)}</div><div class="big">${dbm(c.rx_power)}</div><div class="muted small">sinal RX · TX ${dbm(c.tx_power)} · informou ${ago(c.last_inform_at)}</div>
        <div style="margin:8px 0">${esc(c.pppoe_username || 'sem PPPoE')} ${c.subscriber_name ? '· ' + esc(c.subscriber_name) : ''}</div>
        <div class="actions">${can('cpes.sync') ? `<button class="btn" data-s="${esc(c.id)}">Sincronizar agora</button>` : ''}</div><div class="okmsg small" id="m-${esc(c.id)}"></div></div>`).join('') || '<div class="muted">Nenhuma CPE encontrada. Confira se ela já foi configurada para falar com o ACS.</div>';
      R.querySelectorAll('[data-s]').forEach(b => b.onclick = async () => { const m = document.getElementById('m-' + b.dataset.s);
        try { const r = await api(`/cpes/${b.dataset.s}/tasks`, { method: 'POST', body: { type: 'sync' } }); m.textContent = r.message; } catch (e) { m.textContent = e.message; } });
    } catch (e) { R.innerHTML = `<div class="err">${esc(e.message)}</div>`; } }, 350); };
}

boot();

// ---------- Link vindo do NetQuasar: /abrir?pppoe=…|serial=…|mac=… ----------
async function openLink() {
  const qs = new URLSearchParams(location.search);
  const k = ['pppoe', 'serial', 'mac'].find(x => qs.get(x));
  if (!k) return go('/cpes');
  try {
    const r = await api('/cpes/lookup?' + k + '=' + encodeURIComponent(qs.get(k)));
    if (r.items.length === 1) return go('/cpes/' + r.items[0].id);
    history.replaceState(null, '', '/cpes?q=' + encodeURIComponent(qs.get(k))); route();
  } catch (e) { if (e.message !== 'auth') go('/cpes'); }
}

// ---------- Configurações: rede, retenção, backup, NetQuasar ----------
async function pageSettings(el) {
  const tab = new URLSearchParams(location.search).get('tab') || 'rede';
  const tabs = [['rede', 'Rede'], ['retencao', 'Retenção'], ['backup', 'Backup'], ['netquasar', 'NetQuasar']];
  el.innerHTML = `<h2>Configurações</h2><div class="tabs">${tabs.map(t => `<a href="?tab=${t[0]}" data-tab="${t[0]}" class="${tab === t[0] ? 'active' : ''}">${t[1]}</a>`).join('')}</div><div id="st"></div>`;
  el.querySelectorAll('[data-tab]').forEach(a => a.onclick = e => { e.preventDefault(); history.replaceState(null, '', '?tab=' + a.dataset.tab); pageSettings(el); });
  const box = el.querySelector('#st');
  await ({ rede: setNetwork, retencao: setRetention, backup: setBackup, netquasar: setNetQuasar }[tab] || setNetwork)(box);
}
const msg = (el, sel, text, ok) => { const m = el.querySelector(sel); m.className = ok ? 'okmsg' : 'err'; m.textContent = text; };

async function setNetwork(el) {
  const s = await api('/settings/system');
  const h = s.https;
  el.innerHTML = `<div class="grid2"><form class="card" id="f"><h3 style="margin-top:0">Redes das CPEs</h3>
      <p class="small muted">Só CPEs destes endereços falam com a porta CWMP, e o ACS só faz Connection Request para dentro delas. Vazio = o padrão do servidor (${esc(s.cpe_networks_env.join(', '))}).</p>
      <label>Redes (CIDR, separadas por vírgula)</label><textarea name="cpe" rows="3" placeholder="${esc(s.cpe_networks_env.join(', '))}">${esc(s.cpe_networks)}</textarea>
      <p class="small muted">Em vigor: <span class="mono">${esc(s.cpe_networks_active.join(', '))}</span></p>
      <h3>IPs que podem abrir o painel</h3>
      <p class="small muted">Vazio = qualquer endereço (a senha e o 2FA continuam valendo). Seu endereço agora: <b class="mono">${esc(s.your_ip)}</b>. A integração com o NetQuasar tem assinatura própria e não passa por esta lista.</p>
      <textarea name="panel" rows="2" placeholder="ex.: 200.200.0.0/24, 10.10.0.5">${esc(s.panel_allowed_ips)}</textarea>
      <button class="btn primary" style="margin-top:12px">Salvar</button><div id="m"></div></form>
    <div class="card"><h3 style="margin-top:0">HTTPS</h3><div class="kv">
      <div>Painel</div><div>${h.panel ? 'HTTPS (domínio configurado pela Central)' : 'HTTP — configure um domínio na Central NQ para ter HTTPS'}</div>
      <div>Porta CWMP</div><div class="mono">${esc(h.cwmp_addr)} (HTTP + Digest)</div>
      <div>CWMP com TLS</div><div>${h.cwmp_tls ? 'ligado em ' + esc(h.cwmp_tls_addr) : 'desligado'}</div>
      <div>Limite simultâneo</div><div>${esc(s.max_sessions)} pedidos na porta CWMP (faixa ${esc(s.tier)}); acima disso a CPE recebe 503 e volta em 30–300 s</div></div>
      <p class="small muted">Domínio e certificado são definidos na instalação pela Central NQ; aqui é só leitura.</p></div></div>`;
  const f = el.querySelector('#f');
  f.onsubmit = async e => { e.preventDefault();
    try { await api('/settings/system', { method: 'PUT', body: { cpe_networks: f.cpe.value, panel_allowed_ips: f.panel.value } }); msg(el, '#m', 'Salvo. A porta CWMP aplica em até 30 s.', true); }
    catch (x) { msg(el, '#m', x.message); } };
}

async function setRetention(el) {
  const s = await api('/settings/system');
  const [lo, hi] = s.retention_limits;
  const gb = (s.metrics_bytes_per_day / 1e9);
  const row = (k, label, help) => `<label>${label}</label><input name="${k}" type="number" min="${lo}" max="${hi}" value="${s.retention[k]}"><div class="small muted">${help}</div>`;
  el.innerHTML = `<form class="card" id="f" style="max-width:560px"><h3 style="margin-top:0">Quanto tempo guardar (dias, ${lo} a ${hi})</h3>
    ${row('metrics', 'Histórico de métricas (sinal, tráfego, Wi-Fi)', `Estimativa com ${s.cpes} CPEs a cada ${s.inform_interval_s}s: ~${gb < 0.01 ? '<0,01' : gb.toFixed(2).replace('.', ',')} GB por dia de histórico.`)}
    ${row('events', 'Eventos, tarefas e alertas fechados', 'Boots, quedas, mudanças de PPPoE, ações feitas nas CPEs.')}
    ${row('hosts', 'Dispositivos vistos na LAN/Wi-Fi', 'Some da lista quem não aparece há mais que isso.')}
    ${row('audit', 'Auditoria', 'Quem fez o quê no painel.')}
    <p class="small muted">A limpeza roda a cada hora. Aumentar o prazo não traz de volta o que já foi apagado.</p>
    <button class="btn primary">Salvar</button><div id="m"></div></form>`;
  const f = el.querySelector('#f');
  f.onsubmit = async e => { e.preventDefault();
    const retention = Object.fromEntries(['metrics', 'events', 'hosts', 'audit'].map(k => [k, +f[k].value]));
    try { await api('/settings/system', { method: 'PUT', body: { retention } }); msg(el, '#m', 'Salvo.', true); } catch (x) { msg(el, '#m', x.message); } };
}

async function setBackup(el) {
  const b = await api('/backup');
  const c = b.config || {}, s = b.s3, l = b.s3_last;
  el.innerHTML = `<div class="grid2"><div class="card"><h3 style="margin-top:0">Backup de configuração</h3>
      <p class="small muted">Configurações, regras de alerta, drivers enviados, assinantes cadastrados, perfis e usuários (sem histórico das CPEs).
      ${b.central ? 'Vai cifrado para a Central NQ todo dia e quando a Central pede.' : 'Sem licença da Central NQ: use o arquivo.'}</p>
      <div class="kv"><div>Último envio aceito</div><div>${fmtDate(c.last_ok_at)}</div><div>Última tentativa</div><div>${fmtDate(c.last_try_at)}</div>
      ${c.last_error ? `<div>Erro</div><div class="err">${esc(c.last_error)}</div>` : ''}</div>
      <div class="actions" style="margin-top:12px">${b.central ? '<button class="btn" id="send">Enviar agora para a Central</button>' : ''}
        <a class="btn" href="/api/v1/backup/config/export">Baixar arquivo</a></div><div id="cm"></div>
      <h3>Restaurar de um arquivo</h3><p class="small muted">Nada é apagado: o que está no arquivo é criado ou atualizado.</p>
      <input type="file" id="file" accept=".json,application/json">
      <label><input type="checkbox" id="sec" checked style="width:auto"> Restaurar senha do ACS e segredos (S3, NetQuasar)</label>
      <label><input type="checkbox" id="usr" style="width:auto"> Restaurar perfis e usuários (a senha volta a ser a do backup; 2FA precisa ser ligado de novo)</label>
      <button class="btn" id="imp" style="margin-top:8px">Importar</button><div id="im"></div></div>
    <form class="card" id="f"><h3 style="margin-top:0">Banco de dados no S3</h3>
      <p class="small muted">${esc(b.local_db)} Com o envio ligado, cada backup diário também vai para um armazenamento S3 (AWS, Backblaze B2, Cloudflare R2, Wasabi, MinIO) e os mais velhos que o prazo são apagados de lá (os 3 mais novos ficam sempre).</p>
      <label><input type="checkbox" name="enabled" ${s.enabled ? 'checked' : ''} style="width:auto"> Enviar o backup diário para o S3</label>
      <label>Endereço</label><input name="endpoint" value="${esc(s.endpoint)}" placeholder="https://s3.us-east-005.backblazeb2.com">
      <div class="grid2" style="gap:8px"><div><label>Região</label><input name="region" value="${esc(s.region)}" placeholder="us-east-1 (R2: auto)"></div>
        <div><label>Bucket</label><input name="bucket" value="${esc(s.bucket)}"></div></div>
      <div class="grid2" style="gap:8px"><div><label>Pasta (prefixo)</label><input name="prefix" value="${esc(s.prefix)}"></div>
        <div><label>Guardar por (dias)</label><input name="keep_days" type="number" min="1" max="365" value="${esc(s.keep_days)}"></div></div>
      <label>Chave de acesso</label><input name="access_key" value="${esc(s.access_key)}" autocomplete="off">
      <label>Segredo</label><input name="secret" type="password" autocomplete="new-password" placeholder="${s.has_secret ? '•••••• (guardado; preencha só para trocar)' : ''}">
      <label><input type="checkbox" name="skip_metrics" ${s.skip_metrics ? 'checked' : ''} style="width:auto"> Sem o histórico de métricas (backup bem menor; volta só o estado atual)</label>
      <div class="actions" style="margin-top:12px"><button class="btn primary">Salvar</button><button type="button" class="btn" id="test">Testar</button><button type="button" class="btn" id="ls">Ver backups no S3</button></div>
      <div id="m"></div>
      ${l ? `<p class="small ${l.ok ? 'muted' : 'err'}">Último envio: ${fmtDate(l.at)} — ${l.ok ? `ok, ${esc(l.key)} (${fmtBytes(l.size)})${l.pruned ? ', ' + l.pruned + ' antigos apagados' : ''}` : esc(l.error)}</p>` : ''}
      <div id="list"></div></form></div>`;
  const send = el.querySelector('#send');
  if (send) send.onclick = async () => { send.disabled = true; msg(el, '#cm', 'Enviando…', true);
    try { await api('/backup/config/send', { method: 'POST' }); setBackup(el); } catch (x) { msg(el, '#cm', x.message); send.disabled = false; } };
  el.querySelector('#imp').onclick = async () => { const fl = el.querySelector('#file').files[0]; if (!fl) return msg(el, '#im', 'Escolha o arquivo.');
    if (!confirm('Importar o backup ' + fl.name + '? As configurações deste servidor serão substituídas pelas do arquivo.')) return;
    try { const r = await api(`/backup/config/import?secrets=${el.querySelector('#sec').checked ? 1 : 0}&users=${el.querySelector('#usr').checked ? 1 : 0}`, { method: 'POST', body: await fl.text() });
      msg(el, '#im', `Restaurado: ${r.settings} configurações, ${r.secrets} segredos, ${r.alert_rules} regras, ${r.drivers} drivers, ${r.subscribers} assinantes, ${r.roles} perfis, ${r.users} usuários.` + (r.skipped.length ? ' Ignorados: ' + r.skipped.join('; ') : ''), true);
    } catch (x) { msg(el, '#im', x.message); } };
  const f = el.querySelector('#f');
  const body = () => ({ enabled: f.enabled.checked, endpoint: f.endpoint.value, region: f.region.value, bucket: f.bucket.value, prefix: f.prefix.value,
    keep_days: +f.keep_days.value, access_key: f.access_key.value, secret: f.secret.value, skip_metrics: f.skip_metrics.checked });
  f.onsubmit = async e => { e.preventDefault(); try { await api('/backup/s3', { method: 'PUT', body: body() }); msg(el, '#m', 'Salvo.', true); f.secret.value = ''; } catch (x) { msg(el, '#m', x.message); } };
  el.querySelector('#test').onclick = async () => { msg(el, '#m', 'Testando (grava, lista e apaga um arquivo pequeno)…', true);
    try { await api('/backup/s3', { method: 'PUT', body: body() }); await api('/backup/s3/test', { method: 'POST' }); msg(el, '#m', 'Funcionou: gravar, listar e apagar no bucket.', true); } catch (x) { msg(el, '#m', x.message); } };
  el.querySelector('#ls').onclick = async () => { const L = el.querySelector('#list'); L.textContent = 'Carregando…';
    try { const r = await api('/backup/s3/list');
      L.innerHTML = r.items.length ? `<table><tr><th>Arquivo</th><th>Tamanho</th><th>Data</th></tr>${r.items.map(o => `<tr><td class="mono small">${esc(o.key)}</td><td>${fmtBytes(o.size)}</td><td>${fmtDate(o.last_modified)}</td></tr>`).join('')}</table>` : '<p class="small muted">Nenhum backup no bucket.</p>';
    } catch (x) { L.innerHTML = `<div class="err">${esc(x.message)}</div>`; } };
}

async function setNetQuasar(el) {
  const n = await api('/settings/netquasar');
  const s = n.settings;
  const types = Object.keys(ALERTS);
  const base = (n.panel_public_url || location.origin) + n.api_base;
  el.innerHTML = `<div class="grid2"><form class="card" id="f"><h3 style="margin-top:0">Alertas para o NetQuasar</h3>
      <p class="small muted">Cada alerta aberto e fechado vai por webhook (POST JSON assinado com HMAC-SHA256, como o webhook de equipamentos do NetQuasar). A queda em massa leva a lista das CPEs afetadas (PPPoE, serial, IP) para o NetQuasar cruzar com OLT/PON.</p>
      <label>Endereço do webhook no NetQuasar</label><input name="webhook_url" value="${esc(s.webhook_url)}" placeholder="https://netquasar.provedor.com.br/api/…">
      <label>Tipos enviados (nenhum marcado = todos)</label>
      <div>${types.map(t => `<label style="display:inline-block;margin-right:12px"><input type="checkbox" name="ev" value="${t}" ${s.events.includes(t) ? 'checked' : ''} style="width:auto"> ${esc(ALERTS[t])}</label>`).join('')}</div>
      <label>Endereço do NetQuasar (para links)</label><input name="panel_url" value="${esc(s.panel_url)}" placeholder="https://netquasar.provedor.com.br">
      <label>Endereço público deste painel (para os links da CPE nos alertas)</label><input name="panel_public_url" value="${esc(n.panel_public_url)}" placeholder="${esc(location.origin)}">
      <label>Segredo compartilhado</label><div class="small muted">${s.has_secret ? 'Guardado. Gere um novo só se o NetQuasar for reconfigurado.' : 'Ainda não há: será gerado ao salvar com o webhook.'}</div>
      <label><input type="checkbox" name="new_secret" style="width:auto"> Gerar segredo novo (aparece uma vez)</label>
      <div class="actions" style="margin-top:12px"><button class="btn primary">Salvar</button><button type="button" class="btn" id="test">Enviar teste</button></div>
      <div id="m"></div><div id="sec"></div>
      <p class="small muted">Na fila: ${n.pending} · falhando: ${n.failing}${n.last_error ? ' — ' + esc(n.last_error) : ''}</p></form>
    <div class="card"><h3 style="margin-top:0">Consultas do NetQuasar</h3>
      <p class="small muted">Assinadas com o mesmo segredo: cabeçalhos <span class="mono">X-NetQuasar-Timestamp</span> (Unix) e <span class="mono">X-NetQuasar-Signature</span> = <span class="mono">sha256=</span>HMAC-SHA256(segredo, timestamp + "." + MÉTODO + " " + caminho?consulta + "." + corpo).</p>
      <div class="kv" style="grid-template-columns:90px 1fr;word-break:break-all"><div>CPE</div><div class="mono small">GET ${esc(base)}/cpe?pppoe=… | serial=… | mac=…</div>
        <div>Assinantes</div><div class="mono small">PUT ${esc(base)}/subscribers<br>{"items":[{"pppoe","name","code"}]} (até 5000)</div>
        <div>Abrir CPE</div><div class="mono small">${esc(n.panel_public_url || location.origin)}/abrir?pppoe=…</div></div></div></div>`;
  const f = el.querySelector('#f');
  f.onsubmit = async e => { e.preventDefault();
    const body = { webhook_url: f.webhook_url.value, panel_url: f.panel_url.value, panel_public_url: f.panel_public_url.value,
      events: [...f.querySelectorAll('[name=ev]:checked')].map(x => x.value), new_secret: f.new_secret.checked };
    try { const r = await api('/settings/netquasar', { method: 'PUT', body }); msg(el, '#m', 'Salvo.', true);
      if (r.secret) el.querySelector('#sec').innerHTML = `<p class="small">Segredo (copie agora para o NetQuasar; não aparece de novo):</p><div class="copy"><input readonly class="mono" value="${esc(r.secret)}"></div>`;
    } catch (x) { msg(el, '#m', x.message); } };
  el.querySelector('#test').onclick = async () => { try { const d = await api('/settings/netquasar/test', { method: 'POST' });
    msg(el, '#m', d.error ? 'Falhou: ' + d.error : `Entregue (HTTP ${d.status}, ${d.ms} ms).`, !d.error); } catch (x) { msg(el, '#m', x.message); } };
}
