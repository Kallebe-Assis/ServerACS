'use strict';
// QuasarACS — interface do painel (sem framework; tudo escapado com esc()).
const $app = document.getElementById('app');
let ME = null;

// Um pedido ao servidor. Qualquer falha vira um texto que a pessoa entende; e.code e e.status ficam para quem trata.
async function request(path, o, ms) {
  const change = o.method !== 'GET', get = !change;
  const lost = e => { checkNotice(); return new Error(e && e.name === 'TimeoutError' ? 'O servidor demorou demais para responder. ' + (get ? 'Tente de novo.' : 'Confira se a alteração foi feita antes de repetir.') : 'O servidor não respondeu. Confira a rede e tente de novo.'); };
  if (NOTICE.locked && change && path !== '/auth/logout') throw new Error('O servidor está sendo atualizado. Tente de novo em instantes.');
  let r; try { r = await fetch('/api/v1' + path, { credentials: 'same-origin', ...o, headers: { 'X-QACS': '1', ...o.headers }, signal: AbortSignal.timeout(ms) }); } catch (e) { throw lost(e); }
  if (r.ok) return r;
  let data = null; try { data = await r.json(); } catch (_) { /* proxy no caminho: a resposta não é do painel */ }
  const code = data && data.error;
  if (r.status === 403 && code === 'license_blocked') { blocked(data.message); throw new Error('license'); }
  if (r.status === 401 && code === 'unauthenticated') { expired = !!ME; ME = null; route(); throw new Error('auth'); }
  if (r.status === 403 && code === '2fa_required' && ME) { ME.require_2fa = true; ME.totp_enabled = false; route(); throw new Error('auth'); }
  const e = new Error((data && data.message) || (r.status === 413 ? 'O arquivo é grande demais.' : r.status >= 502 ? 'O painel está fora do ar ou reiniciando. Tente de novo em instantes.' : 'O painel não concluiu o pedido. Tente de novo em instantes.'));
  e.code = code; e.status = r.status; throw e;
}
async function api(path, opts = {}) {
  const o = { method: opts.method || 'GET' };
  if (opts.body !== undefined) { o.headers = { 'Content-Type': 'application/json' }; o.body = typeof opts.body === 'string' ? opts.body : JSON.stringify(opts.body); }
  const r = await request(path, o, 90000);
  try { return await r.json(); } catch (_) { throw new Error('A resposta do servidor chegou incompleta. Tente de novo.'); }
}
// Baixa um arquivo pelo próprio painel: se der erro, a mensagem aparece aqui em vez de abrir uma página em branco.
async function download(path) {
  const r = await request(path, { method: 'GET' }, 300000);
  let b; try { b = await r.blob(); } catch (_) { throw new Error('O arquivo não chegou inteiro. Tente baixar de novo.'); }
  const a = document.createElement('a'), m = (r.headers.get('Content-Disposition') || '').match(/filename="?([^";]+)/);
  a.href = URL.createObjectURL(b); a.download = m ? m[1] : 'quasaracs'; document.body.append(a); a.click(); a.remove(); setTimeout(() => URL.revokeObjectURL(a.href), 60000);
}
const downloadBtn = (b, path) => busy(b, () => download(path()), 'Baixado').then(e => { if (e) toast(e.message, true); });
const can = p => ME && ME.permissions.includes(p);
const fmtDate = s => s ? new Date(s).toLocaleString('pt-BR') : '—';
const ago = s => { if (!s) return 'nunca'; const d = (Date.now() - new Date(s)) / 1000; if (d < 60) return 'agora'; if (d < 3600) return Math.floor(d/60) + ' min'; if (d < 86400) return Math.floor(d/3600) + ' h'; return Math.floor(d/86400) + ' d'; };
const dur = s => { if (s == null) return '—'; s = +s; const d = Math.floor(s/86400), h = Math.floor(s%86400/3600), m = Math.floor(s%3600/60); return (d? d+'d ' : '') + h + 'h ' + m + 'm'; };
const fmtBytes = n => n == null ? '—' : n < 1e6 ? Math.max(1, Math.round(n / 1e3)) + ' KB' : n < 1e9 ? (n / 1e6).toFixed(1).replace('.', ',') + ' MB' : (n / 1e9).toFixed(2).replace('.', ',') + ' GB';
const dbm = v => v == null ? '—' : (+v).toFixed(2).replace('.', ',') + ' dBm';
const STATUS = { online: 'Online', offline: 'Offline', critical_signal: 'Sinal crítico' };
const pill = s => `<span class="pill ${esc(s)}">${esc(STATUS[s] || s)}</span>`;
const okPill = (v, a, b) => `<span class="pill ${v ? 'online' : ''}">${v ? a : b}</span>`;
const TASKS = { sync: 'Sincronizar agora', ping: 'Ping', traceroute: 'Traceroute', reboot: 'Reiniciar', wifi: 'Wi-Fi', pppoe: 'Login PPPoE', firmware: 'Firmware', factory_reset: 'Padrão de fábrica' };
const TSTATUS = { queued: 'Na fila', running: 'Rodando', done: 'Concluída', failed: 'Falhou', expired: 'Venceu' };

let expired = false; // a sessão venceu com o painel aberto: a tela de entrada explica e volta para onde a pessoa estava
// fundo das telas de entrada: órbitas lentas em volta do cartão, como na logo (só enfeite)
const ORBITS = '<div class="orbits" aria-hidden="true"><i></i><i></i><i></i></div>';
const AUTH_HEAD = '<div class="auth-logo"><img src="/logo-256.png" width="112" height="112" alt=""><span class="word">Quasar<b>ACS</b></span></div>';

function blocked(msg) {
  $app.innerHTML = `<div class="center">${ORBITS}<div class="card auth">${AUTH_HEAD}<h1>Acesso suspenso</h1>
    <p class="muted">${esc(msg || 'A licença deste servidor não está liberada na Central NQ.')}</p>
    <p class="small muted">As CPEs continuam sendo atendidas normalmente; só o painel fica bloqueado. Fale com o fornecedor do sistema.</p>
    <button class="btn block" id="retry">Verificar novamente</button></div></div>`;
  document.getElementById('retry').onclick = () => location.reload();
}

async function boot() {
  try {
    const lic = await api('/license/status');
    if (lic.enabled && !lic.allowed) return blocked(lic.reason);
    const st = await api('/setup/status'); VERSION = st.version || '';
    if (st.needs_setup) return setupScreen();
    ME = await api('/auth/me'); enter();
  } catch (e) {
    if (e.message === 'license' || e.message === 'auth') return; // a tela certa já está aberta
    $app.innerHTML = `<div class="center">${ORBITS}<div class="card auth">${AUTH_HEAD}<h1>O painel não abriu</h1><p class="muted">${esc(friendly(e))}</p><p class="small muted">Nova tentativa sozinha em alguns segundos.</p><button class="btn block" id="retry">Tentar agora</button></div></div>`;
    const b = document.getElementById('retry'), t = setTimeout(() => b.isConnected && boot(), 10000); b.onclick = () => { clearTimeout(t); boot(); };
  }
}
let VERSION = '';
// Depois de entrar: a aparência guardada na conta vale em qualquer computador.
// Quem trocou o tema na tela de entrada fica com a escolha nova.
let picked = false;
function enter() { expired = false; if (picked) chooseTheme(themePref()); else if (ME.theme !== themePref()) setTheme(ME.theme); picked = false; route(); }

const pwField = (id, label, name, auto, extra = '') => `<label for="${id}">${label}</label><div class="copy"><input id="${id}" name="${name}" type="password" required autocomplete="${auto}" ${extra}><button type="button" class="btn" data-peek="${id}" data-free aria-label="Mostrar a senha">Mostrar</button></div>`;
document.addEventListener('click', e => { const b = e.target.closest('[data-peek]'); if (!b) return; const i = document.getElementById(b.dataset.peek), on = i.type === 'password'; i.type = on ? 'text' : 'password'; b.textContent = on ? 'Ocultar' : 'Mostrar'; b.setAttribute('aria-label', on ? 'Ocultar a senha' : 'Mostrar a senha'); });

function setupScreen() {
  $app.innerHTML = `<div class="center">${ORBITS}<form class="card auth" id="f">${AUTH_HEAD}<h1>Configuração inicial</h1>
    <p class="muted small">Crie o primeiro administrador. Depois disso esta tela não aparece mais.</p>
    <label for="s-n">Nome</label><input id="s-n" name="name" required autocomplete="name">
    <label for="s-e">E-mail</label><input id="s-e" name="email" type="email" required autocomplete="username">
    ${pwField('s-p', 'Senha (mínimo 8)', 'password', 'new-password', 'minlength="8"')}${pwField('s-q', 'Repita a senha', 'password2', 'new-password')}
    <button class="btn primary block">Criar administrador</button><div class="err" id="e" role="alert"></div></form></div>`;
  const f = document.getElementById('f');
  f.onsubmit = async ev => { ev.preventDefault(); const d = Object.fromEntries(new FormData(f)), E = document.getElementById('e'); E.textContent = '';
    if (d.password !== d.password2) return E.textContent = 'As senhas não conferem.';
    const err = await busy(f.querySelector('.btn.primary'), async () => { await api('/setup', { method: 'POST', body: d }); ME = await api('/auth/me'); });
    if (err) { if (err.message !== 'auth') E.textContent = err.message; return; }
    history.replaceState(null, '', '/adocao'); enter(); };
}

function loginScreen() {
  document.title = 'Entrar · QuasarACS';
  $app.innerHTML = `<div class="center">${ORBITS}<form class="card auth" id="f">${AUTH_HEAD}
    ${expired ? '<div class="banner" role="status">Sua sessão terminou. Entre de novo para continuar de onde parou.</div>' : ''}
    <label for="lg-e">E-mail</label><input id="lg-e" name="email" type="email" required autocomplete="username">
    ${pwField('lg-p', 'Senha', 'password', 'current-password')}<div class="small muted" id="caps" hidden>A tecla Caps Lock está ligada.</div>
    <div id="t" hidden><label for="lg-t">Código do autenticador (2FA)</label><input id="lg-t" name="totp" inputmode="numeric" maxlength="6" autocomplete="one-time-code"></div>
    <button class="btn primary block">Entrar</button><div class="err" id="e" role="alert"></div></form>
    <div class="auth-foot small muted">${VERSION ? 'Versão ' + esc(VERSION) : ''}<button type="button" class="link" data-theme-next></button></div></div>`;
  const f = document.getElementById('f'), b = f.querySelector('.btn.primary'), E = document.getElementById('e');
  themeLabels(); f.email.focus();
  f.password.onkeydown = f.password.onkeyup = e => { document.getElementById('caps').hidden = !(e.getModifierState && e.getModifierState('CapsLock')); };
  f.onsubmit = async ev => { ev.preventDefault(); if (b.dataset.busy) return;
    E.textContent = ''; b.dataset.busy = '1'; b.classList.add('going'); // sem a pausa do busy(): entrar deve ser imediato
    try { await api('/auth/login', { method: 'POST', body: Object.fromEntries(new FormData(f)) }); ME = await api('/auth/me'); enter(); }
    catch (e) { delete b.dataset.busy; b.classList.remove('going'); if (e.message === 'auth' || e.message === 'license') return;
      if (e.code === 'totp_required') { document.getElementById('t').hidden = false; f.totp.focus(); } else if (e.code === 'totp_invalid') f.totp.select(); else if (e.code === 'invalid_credentials') f.password.select();
      E.textContent = friendly(e); } };
}

// ---------- aparência ----------
const isDark = () => document.documentElement.dataset.theme === 'dark';
const themeLabels = () => document.querySelectorAll('[data-theme-next]').forEach(b => { b.textContent = isDark() ? 'Tema claro' : 'Tema escuro'; });
async function chooseTheme(t) {
  setTheme(t); themeLabels(); if (!ME) { picked = true; return; }
  ME.theme = t; try { await api('/auth/me', { method: 'PUT', body: { theme: t } }); } catch (e) { if (e.message !== 'auth') toast('A aparência mudou só neste navegador: ' + friendly(e), true); }
}
document.addEventListener('click', e => { if (e.target.closest('[data-theme-next]')) chooseTheme(isDark() ? 'light' : 'dark'); });
DARK.addEventListener('change', themeLabels);

// ---------- navegação ----------
const PAGES = [
  ['/', 'Painel', 'cpes.view', pageDashboard],
  ['/cpes', 'CPEs', 'cpes.view', pageCPEs],
  ['/alertas', 'Alertas', 'cpes.view', pageAlerts],
  ['/sem-vinculo', 'Sem vínculo', 'cpes.view', pageUnlinked],
  ['/recuperacao', 'Recuperação', 'recovery.manage', pageRecovery],
  ['/campo', 'Modo Campo', 'field.use', null],
  ['/adocao', 'Adoção', 'settings.manage', pageAdoption],
  ['/automatica', 'Configuração automática', 'ztp.manage', pageProvisions],
  ['/firmware', 'Firmware', 'firmware.manage', pageFirmware],
  ['/drivers', 'Drivers', 'cpes.view', pageDrivers],
  ['/usuarios', 'Usuários', 'users.manage', pageUsers],
  ['/configuracoes', 'Configurações', 'settings.manage', pageSettings],
  ['/auditoria', 'Auditoria', 'audit.view', pageAudit],
  ['/sistema', 'Sistema', null, pageSystem],
  ['/conta', 'Minha conta', null, pageAccount],
];
const GROUPS = [['', ['/', '/cpes', '/alertas', '/sem-vinculo', '/recuperacao', '/campo']], ['Configuração', ['/adocao', '/automatica', '/firmware', '/drivers', '/usuarios', '/configuracoes']], ['Registro', ['/auditoria', '/sistema']]];
const allowed = () => PAGES.filter(x => !x[2] || can(x[2]));
function go(path) { history.pushState(null, '', path); route(); scrollTo(0, 0); }
window.addEventListener('popstate', route);
document.addEventListener('click', e => { const a = e.target.closest('a[data-go]'); if (a && !e.ctrlKey && !e.metaKey && !e.shiftKey) { e.preventDefault(); go(a.getAttribute('href')); } });
async function logout() { try { await api('/auth/logout', { method: 'POST' }); ME = null; go('/'); } catch (x) { if (x.message !== 'auth') toast(friendly(x), true); } }

// O menu é montado uma vez e fica: trocar de tela só troca o miolo.
function shell() {
  const key = JSON.stringify([ME.id, ME.name, ME.role_name, ME.permissions]), old = $app.querySelector('.layout');
  if (old && old.dataset.key === key) return;
  const nav = allowed(), link = x => `<a href="${x[0]}" data-go data-nav="${x[0]}" class="nav">${x[1]}</a>`;
  $app.innerHTML = `<div class="layout"><nav class="side" aria-label="Seções"><a class="brand" href="/" data-go>${LOGO}</a>
    <button type="button" class="btn small burger" data-free aria-expanded="false"></button>
    <div class="links">${can('cpes.view') ? '<button type="button" class="find" data-find><span>Buscar</span><kbd>Ctrl K</kbd></button>' : ''}
    ${GROUPS.map(([t, ps]) => { const xs = nav.filter(x => ps.includes(x[0])); return xs.length ? (t ? `<div class="nav-t">${t}</div>` : '') + xs.map(link).join('') : ''; }).join('')}
    <div class="who"><a href="/conta" data-go data-nav="/conta" class="nav me"><span><b>${esc(ME.name)}</b><br>${esc(ME.role_name)}</span></a>
      <div class="who-a"><button type="button" class="link" data-theme-next></button><button type="button" class="link" id="logout">Sair</button></div></div></div></nav>
    <main class="main"><div id="topban"></div><div id="stale"></div><div id="main"></div></main></div>`;
  const l = $app.querySelector('.layout'), side = l.querySelector('.side'), burger = side.querySelector('.burger'); l.dataset.key = key;
  burger.onclick = () => burger.setAttribute('aria-expanded', side.classList.toggle('open'));
  document.getElementById('logout').onclick = logout; themeLabels();
  if (can('cpes.view') && !needs2FA()) { refreshSummary(); every(side, 60000, refreshSummary); }
}
const needs2FA = () => ME.require_2fa && !ME.totp_enabled;

function route() {
  closeMenu(); document.querySelectorAll('dialog[open]').forEach(d => d.close());
  if (!ME) return loginScreen();
  let p = location.pathname;
  if (needs2FA() && (p !== '/conta' || !/tab=seguranca/.test(location.search))) { history.replaceState(null, '', '/conta?tab=seguranca'); p = '/conta'; }
  if (p.startsWith('/campo') && can('field.use')) return fieldMode();
  if (p === '/abrir') return openLink();
  if (!can('cpes.view') && can('field.use') && p !== '/conta') return go('/campo');
  if (p === '/' && !can('cpes.view')) { p = allowed()[0][0]; history.replaceState(null, '', p); }
  const cpe = p.match(/^\/cpes\/([0-9a-f-]{36})$/), here = cpe ? '/cpes' : p, page = PAGES.find(x => x[0] === here), ok = page && (!page[2] || can(page[2]));
  const title = cpe ? 'CPE' : page ? page[1] : 'Página não encontrada';
  document.title = title + ' · QuasarACS';
  shell();
  const side = $app.querySelector('.side'), burger = side.querySelector('.burger');
  side.classList.remove('open'); burger.setAttribute('aria-expanded', 'false'); burger.textContent = page ? page[1] : 'Menu';
  side.querySelectorAll('[data-nav]').forEach(a => { const on = a.dataset.nav === here; a.classList.toggle('active', on); on ? a.setAttribute('aria-current', 'page') : a.removeAttribute('aria-current'); });
  document.getElementById('stale').textContent = '';
  const main = document.createElement('div'); main.id = 'main'; document.getElementById('main').replaceWith(main); // miolo novo: o que a tela anterior ainda esperava é descartado
  if (!ok) { main.innerHTML = `<div class="card">${page ? empty('Seu perfil não abre esta tela', 'Peça a quem administra os usuários a permissão para ' + (PERMS[page[2]] || page[2]) + '.', '<a class="btn" href="/" data-go>Voltar ao início</a>')
    : empty('Página não encontrada', 'O endereço está incompleto ou é de uma versão antiga do painel.', '<a class="btn" href="/" data-go>Voltar ao início</a>')}</div>`; return reveal(main); }
  main.innerHTML = skeleton(title);
  (cpe ? pageCPE(main, cpe[1]) : page[3](main)).then(() => reveal(main)).catch(e => pageError(main, e));
}
function pageError(el, e, retry = route) {
  if (e.message === 'auth' || e.message === 'license') return;
  const gone = e.status === 404;
  el.innerHTML = `<div class="card"><div class="ver-state"><span class="mark bad">${I.bad}</span><div class="ver-text"><b>${gone ? 'Não encontrado' : 'Não deu para carregar'}</b><div class="muted">${esc(friendly(e))}</div></div>${gone ? '<a class="btn" href="/" data-go>Voltar ao início</a>' : ''}<button class="btn" data-free data-retry>Tentar de novo</button></div></div>`;
  el.querySelector('[data-retry]').onclick = retry; reveal(el);
}
// Rede de segurança: falha que nenhuma tela tratou não fica calada.
window.addEventListener('unhandledrejection', e => { const x = e.reason || {}; if (['auth', 'license', 'ocupado'].includes(x.message)) return e.preventDefault(); toast(friendly(x), true); });
window.addEventListener('error', e => { if (e.error) toast(friendly(e.error), true); });

// ---------- busca rápida (Ctrl K): telas e CPEs ----------
const plain = s => s.normalize('NFD').replace(/[\u0300-\u036f]/g, '').toLowerCase();
function quickFind() {
  if (!ME || needs2FA() || document.querySelector('dialog[open]')) return;
  closeMenu();
  const d = document.createElement('dialog'); d.className = 'find-d'; d.setAttribute('aria-label', 'Busca rápida');
  d.innerHTML = `<form><input type="search" role="combobox" aria-expanded="true" aria-controls="fd-l" aria-label="Buscar CPE ou tela" placeholder="Serial, login, assinante, MAC, IP ou nome da tela" autocomplete="off" spellcheck="false"><div id="fd-l" role="listbox"></div><div class="find-f small muted">Setas para escolher, Enter para abrir, Esc para fechar</div></form>`;
  document.body.append(d); d.addEventListener('close', () => d.remove()); d.onclick = e => { if (e.target === d) d.close(); };
  const q = d.querySelector('input'), L = d.querySelector('#fd-l'); let xs = [], at = 0, t, turn = 0;
  const mark = i => { at = i; L.querySelectorAll('[role=option]').forEach((o, n) => { o.setAttribute('aria-selected', n === at); if (n === at) { q.setAttribute('aria-activedescendant', o.id); o.scrollIntoView({ block: 'nearest' }); } }); };
  const draw = note => { L.innerHTML = xs.map((x, i) => `<a role="option" id="fd-${i}" href="${esc(x.to)}" data-go tabindex="-1"><span>${esc(x.t)}</span><span class="small muted">${esc(x.s)}</span></a>`).join('') + (note ? `<div class="find-n muted">${esc(note)}</div>` : ''); mark(0);
    L.querySelectorAll('[role=option]').forEach((o, i) => o.onpointermove = () => at !== i && mark(i)); };
  const pages = w => allowed().filter(x => !w || plain(x[1]).includes(w)).map(x => ({ t: x[1], s: 'Tela', to: x[0] }));
  const find = () => { clearTimeout(t); const v = q.value.trim(), mine = ++turn; xs = pages(plain(v));
    if (v.length < 2 || !can('cpes.view')) return draw(xs.length ? '' : 'Nada encontrado.');
    draw('Procurando CPEs…');
    t = setTimeout(async () => { try { const r = await api('/cpes?q=' + encodeURIComponent(v)); if (mine !== turn) return;
      xs = xs.concat(r.items.slice(0, 8).map(c => ({ t: c.serial_number, s: [cpeName(c), c.subscriber_name || c.pppoe_username, STATUS[c.status]].filter(Boolean).join(' · '), to: '/cpes/' + c.id })));
      if (r.total > 8) xs.push({ t: `Ver as ${r.total.toLocaleString('pt-BR')} CPEs encontradas`, s: '', to: '/cpes?q=' + encodeURIComponent(v) });
      draw(xs.length ? '' : 'Nada encontrado.'); } catch (e) { if (mine === turn && e.message !== 'auth') draw(friendly(e)); } }, 250); };
  q.oninput = find;
  d.querySelector('form').onsubmit = e => { e.preventDefault(); if (xs[at]) go(xs[at].to); };
  q.onkeydown = e => { const m = { ArrowDown: 1, ArrowUp: -1 }[e.key]; if (m && xs.length) { e.preventDefault(); mark((at + m + xs.length) % xs.length); } };
  d.showModal(); q.focus(); find();
}
document.addEventListener('keydown', e => { if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'k') { e.preventDefault(); quickFind(); } });
document.addEventListener('click', e => { if (e.target.closest('[data-find]')) quickFind(); });
document.addEventListener('click', async e => { const b = e.target.closest('[data-heart]'); if (!b) return; e.stopPropagation();
  const on = !b.classList.contains('on'); const set = v => { b.classList.toggle('on', v); b.setAttribute('aria-pressed', v); };
  set(on); if (on) { b.classList.add('pop'); setTimeout(() => b.classList.remove('pop'), 700); }
  try { await api('/cpes/' + b.dataset.heart + '/favorite', { method: on ? 'PUT' : 'DELETE' }); } catch (x) { set(!on); toast(x.message, true); } }, true);
document.addEventListener('click', async e => { const b = e.target.closest('[data-copy]'); if (!b) return; const i = document.getElementById(b.dataset.copy); await busy(b, () => copyText(i.value), 'Copiado'); });

// Alertas abertos no menu e aviso da guarda de disco no topo de toda tela.
async function refreshSummary() {
  if (can('recovery.manage')) api('/recovery/pending').then(r => { const n = document.querySelector('a[data-nav="/recuperacao"]'); if (n) n.innerHTML = '<span>Recuperação</span>' + (r.pending ? `<span class="badge warn" title="Esperando liberação">${r.pending}</span>` : ''); }).catch(() => {});
  try {
    const s = await api('/alerts/summary');
    const a = document.querySelector('a[data-nav="/alertas"]');
    if (a) a.innerHTML = '<span>Alertas</span>' + (s.open ? `<span class="badge ${s.critical ? '' : 'warn'}">${s.open}</span>` : '');
    const b = document.getElementById('topban');
    if (can('settings.manage')) api('/update').then(u => { const n = document.querySelector('a[data-nav="/configuracoes"]'); if (n && u.new.length) n.innerHTML = '<span>Configurações</span><span class="badge new" title="Versão nova disponível">1</span>'; }).catch(() => {});
    if (b) b.innerHTML = s.disk_guard ? '<div class="banner bad">Histórico pausado por falta de espaço em disco (acima de 85%). O estado atual das CPEs continua sendo atualizado; o histórico volta sozinho abaixo de 80%.</div>' : '';
  } catch (_) {}
}

// ---------- textos: o que vem do servidor em código aparece em português ----------
const ALERTS = { signal_critical: 'Sinal crítico', signal_degradation: 'Degradação de sinal', reboot_loop: 'CPE reiniciando',
  mass_offline: 'Queda em massa', high_temperature: 'Temperatura alta', disk_guard: 'Guarda de disco' };
const alertText = a => esc(a.title.replace(/(\d)\.(\d+ (?:dBm?|°C)|\d+%)/g, '$1,$2'));
const EVENTS = { first_seen: 'Primeiro informe', bootstrap: 'Resetada ou reconfigurada', boot: 'Ligou', reboot_done: 'Voltou do reinício pedido', online: 'Voltou a informar', offline: 'Parou de informar',
  signal_critical: 'Sinal ficou crítico', signal_normal: 'Sinal normalizou', pppoe_changed: 'Login PPPoE mudou', acs_write: 'O ACS gravou na CPE' };
const ACTIONS = { 'auth.login': 'Entrou no painel', 'setup.first_admin': 'Criou o primeiro administrador', 'alert.ack': 'Reconheceu um alerta', 'alert.rule': 'Mudou regra de alerta', 'backup.config_export': 'Baixou o backup de configuração', 'backup.config_import': 'Restaurou configuração',
  'backup.config_send': 'Enviou backup à Central', 'backup.s3_upload': 'Backup enviado ao S3', 'cpe.acs_write': 'Gravou na CPE', 'cpe.delete': 'Apagou CPE', 'cpe.export': 'Baixou a planilha de CPEs', 'cpe.notes': 'Anotou na CPE', 'user.profile': 'Mudou os próprios dados', 'user.sessions_ended': 'Encerrou sessões', 'cpe.link_auto': 'Voltou ao vínculo automático', 'cpe.link_manual': 'Vinculou assinante',
  'cpe.task.sync': 'Pediu sincronização', 'cpe.task.ping': 'Pediu ping', 'cpe.task.traceroute': 'Pediu traceroute', 'cpe.task.reboot': 'Reiniciou CPE', 'cpe.task.sync_bulk': 'Sincronizou uma lista', 'cpe.task.wifi': 'Mudou o Wi-Fi', 'cpe.task.pppoe': 'Trocou o login PPPoE', 'cpe.task.firmware': 'Atualizou o firmware', 'cpe.task.factory_reset': 'Voltou CPE ao padrão de fábrica',
  'firmware.upload': 'Enviou firmware', 'firmware.delete': 'Apagou firmware', 'ztp.save': 'Salvou configuração automática', 'ztp.delete': 'Apagou configuração automática', 'ztp.apply': 'Aplicou configuração automática', 'drivers.delete': 'Apagou driver', 'drivers.import': 'Importou driver',
  'recovery.release': 'Liberou roteador na recuperação', 'recovery.cancel': 'Cancelou uma liberação', 'recovery.block': 'Bloqueou roteador', 'recovery.unblock': 'Desbloqueou roteador', 'recovery.network': 'Mudou a rede de recuperação',
  'role.update': 'Mudou um perfil', 'settings.acs': 'Mudou ajustes da Adoção', 'settings.backup_s3': 'Mudou o backup no S3', 'settings.netquasar': 'Mudou a integração NetQuasar', 'settings.system': 'Mudou rede ou retenção', 'settings.update_token': 'Mudou o token de atualização',
  'system.disk_guard': 'Guarda de disco', 'system.update': 'Atualizou o servidor', 'user.2fa_disabled': 'Desligou o 2FA', 'user.2fa_enabled': 'Ligou o 2FA', 'user.create': 'Criou usuário', 'user.password_changed': 'Trocou a própria senha', 'user.update': 'Mudou usuário' };
const LABELS = { manufacturer: 'fabricante', product_class: 'modelo', ip: 'IP', from: 'de', to: 'para', inform_interval: 'intervalo de informe', state: '', value: '', connection_request_credentials: 'credenciais de chamada', fault: 'erro da CPE', host: 'destino', email: 'e-mail',
  rx_power: 'sinal RX', limit: 'limite', serial_number: 'serial', permissions: 'permissões', require_2fa: 'exige 2FA', role_id: 'perfil nº', id: 'nº', active: 'ativo', reset_2fa: '2FA zerado', on: 'ligada', used_pct: 'disco usado (%)', enabled: 'ligado', threshold: 'limite', window_min: 'janela (min)',
  type: 'tipo', matched: 'CPEs', q: 'busca', status: 'situação', interval: 'intervalo (s)', regenerated_password: 'senha do ACS trocada', login: 'login', removed: 'removido', name: 'nome', sessions: 'sessões', notes: 'anotação', tag: 'versão', message: '', networks: 'redes', index: 'rede nº', ssid: 'nome', band: 'banda (GHz)', password: 'senha nova', channel: 'canal', username: 'login', vlan: 'VLAN', firmware_id: 'arquivo nº', version: 'versão', sha256: 'SHA-256', provision: 'cadastro nº', reason: 'motivo', network: 'rede' };
const WORDS = { set: 'gravado', refused: 'recusado pela CPE', true: 'sim', false: 'não' };
function human(v) {
  if (v == null || v === '') return '';
  if (Array.isArray(v)) return v.map(human).filter(Boolean).join(', ');
  if (typeof v === 'object') return Object.entries(v).map(([k, x]) => { const t = human(x), l = LABELS[k] ?? k.replace(/_/g, ' '); return !t ? '' : l ? l + ': ' + t : t; }).filter(Boolean).join(' · ');
  return WORDS[v] || PERMS[v] || STATUS[v] || ALERTS[v] || String(v);
}
const TERR = { blocked: 'Cancelada: o roteador foi bloqueado.', cancelled: 'A liberação foi cancelada.', replaced: 'Trocada pela configuração da recuperação.', unsupported: 'O driver desta CPE não faz este diagnóstico.', cpe_did_not_connect: 'A CPE não se conectou a tempo (30 minutos).', no_result: 'A CPE recebeu o pedido, mas não mandou o resultado.', not_applied: '', firmware_gone: '' };
const LATE = { pppoe: 'A CPE recebeu o login novo e não voltou em 30 minutos. Confira o login, a senha e a VLAN; se ela continuar offline, a correção é no local.', firmware: 'A CPE recebeu o pedido, mas não confirmou a gravação em 60 minutos. Confira a versão dela.' };
// Códigos de recusa do TR-069. O texto original da CPE vai junto, para o suporte do fabricante.
const CWMP = { 9000: 'a CPE não tem este comando', 9001: 'a CPE não permite', 9002: 'erro interno da CPE', 9003: 'a CPE não aceitou os valores', 9004: 'a CPE está sem recursos para isto agora', 9005: 'este recurso não existe no firmware dela', 9007: 'valor não aceito', 9008: 'a CPE não deixa gravar este parâmetro', 9010: 'a CPE não conseguiu baixar o arquivo', 9016: 'a CPE não alcançou o servidor do arquivo', 9018: 'o arquivo está corrompido ou não serve neste modelo', 9019: 'a CPE recusou o arquivo: sem a assinatura do fabricante' };
const DIAG = { Error_CannotResolveHostName: 'a CPE não resolveu o nome do destino', Error_MaxHopCountExceeded: 'passou do limite de saltos', Error_Internal: 'erro interno da CPE', Error_Other: 'erro da CPE', Error_NoRouteToHost: 'a CPE não tem rota até o destino' };
function taskResult(t) {
  const r = t.result || {};
  if (t.status === 'failed' || t.status === 'expired') { const m = r.message || '';
    if (t.error_code === 'no_result' && LATE[t.type]) return LATE[t.type];
    if (CWMP[t.error_code]) return `Não deu certo: ${CWMP[t.error_code]}. (Resposta da CPE: ${t.error_code} ${m})`;
    return TERR[t.error_code] || (m ? (t.error_code === 'not_applied' || t.error_code === 'firmware_gone' ? m[0].toUpperCase() + m.slice(1) + (m.endsWith('.') ? '' : '.') : 'A CPE recusou: ' + m) : 'Não foi concluída.'); }
  if (t.status !== 'done') return '';
  const st = r.DiagnosticsState; if (st && /^Error/.test(st)) return 'Não deu certo: ' + (DIAG[st] || st) + '.';
  if (t.type === 'ping' && r.SuccessCount != null) { const ok = +r.SuccessCount, n = ok + (+r.FailureCount || 0);
    return `${ok} de ${n} respostas` + (ok ? ` · média ${r.AverageResponseTime ?? '—'} ms (de ${r.MinimumResponseTime ?? '—'} a ${r.MaximumResponseTime ?? '—'})` : ''); }
  if (t.type === 'traceroute') { const hops = [];
    for (const [k, v] of Object.entries(r)) { const m = k.match(/RouteHops\.(\d+)\.(?:Hop)?(HostAddress|Host|RTTimes)$/); if (m) (hops[+m[1]] ||= {})[m[2]] = v; }
    const xs = hops.map((h, i) => h && `${i}. ${h.HostAddress || h.Host || '*'}${h.RTTimes ? ' · ' + h.RTTimes.split(',')[0] + ' ms' : ''}`).filter(Boolean); if (xs.length) return xs.join('\n'); }
  if (t.type === 'sync') return 'Dados lidos.';
  return human(r) || 'Concluída.';
}

// ---------- ações numa CPE (lista, detalhe e Sem vínculo usam as mesmas) ----------
const cpeName = c => [c.manufacturer, c.product_class].filter(Boolean).join(' ') || 'CPE';
const cpeLabel = a => a.cpe_id ? `<a href="/cpes/${esc(a.cpe_id)}" data-go class="mono">${esc(a.serial_number || a.cpe_id.slice(0, 8))}</a>` : '<span class="muted">—</span>';
const sendTask = (id, type, host) => api(`/cpes/${id}/tasks`, { method: 'POST', body: { type, host } });
const told = (t, r) => toast(TASKS[t] + ': ' + (r.message || 'pedido registrado.'));
function askTask(c, t, done = r => told(t, r)) {
  const send = async host => done(await sendTask(c.id, t, host));
  if (t === 'reboot') return confirmBox('Reiniciar esta CPE?', [`${cpeName(c)}, serial ${c.serial_number}.`, 'O cliente fica sem internet por 1 a 3 minutos.'], 'Reiniciar', () => send(), true);
  if (t === 'sync') return send().catch(e => toast(e.message, true));
  dialogBox({ title: TASKS[t] + ' a partir da CPE', small: true, ok: 'Iniciar', body: '<label for="dg-h">Destino (IP ou nome)</label><input id="dg-h" name="host" required value="8.8.8.8">', onOk: f => send(f.host.value) });
}
const linkDialog = (c, done) => dialogBox({ title: 'Vincular a um assinante', small: true, ok: 'Vincular', body: `<p style="margin:0">Para CPE sem PPPoE (bridge, IPoE). Com PPPoE o vínculo é automático pelo login.</p><label for="lk-l">Login ou código do assinante</label><input id="lk-l" name="login" required>`,
  onOk: async f => { await api(`/cpes/${c.id}/link`, { method: 'PUT', body: { login: f.login.value } }); done(); } });
const deleteDialog = (c, done) => confirmBox('Apagar esta CPE do painel?', [`${cpeName(c)}, serial ${c.serial_number}.`, 'O histórico, os eventos e as ações dela são apagados e não voltam.', 'Se ela ainda estiver configurada para este ACS, aparece de novo no próximo informe, como CPE nova.'], 'Apagar',
  async () => { await api('/cpes/' + c.id, { method: 'DELETE' }); done(); }, true);
const cpeMenu = (c, { task, reload, gone, extra = [], manage = [] }) => [...extra, ...manage,
  can('cpes.diagnostics') && ['Ping', () => askTask(c, 'ping', task)], can('cpes.diagnostics') && ['Traceroute', () => askTask(c, 'traceroute', task)],
  ['Copiar serial', () => copyText(c.serial_number).then(() => toast('Serial copiado.'))],
  can('cpes.link') && ['Vincular a um assinante', () => linkDialog(c, reload)],
  can('cpes.link') && c.link_source === 'manual' && ['Voltar ao vínculo automático', () => api(`/cpes/${c.id}/link`, { method: 'PUT', body: { auto: true } }).then(reload, e => toast(e.message, true))],
  can('cpes.reboot') && ['Reiniciar', () => askTask(c, 'reboot', task), 'danger'],
  manage.length > 0 && can('cpes.factory_reset') && ['Voltar ao padrão de fábrica', () => factoryDialog(c, task), 'danger'],
  can('recovery.manage') && !c.blocked && ['Bloquear no ACS', () => blockDialog(c.serial_number, reload), 'danger'],
  can('recovery.manage') && c.blocked && ['Desbloquear', () => unblock(c.serial_number, reload)],
  can('cpes.delete') && ['Apagar do painel', () => deleteDialog(c, gone), 'danger']];

// ---------- páginas ----------
async function pageDashboard(el) {
  const k = (v, l, to, cls) => `<${to ? `a href="${to}" data-go` : 'div'} class="kpi ${v > 0 && cls ? cls : ''}"><div class="v" data-n="${esc(v ?? 0)}">${esc((v ?? 0).toLocaleString('pt-BR'))}</div><div class="l">${l}</div></${to ? 'a' : 'div'}>`;
  const draw = async () => {
    const d = await api('/dashboard'), mk = d.by_manufacturer || [], al = d.alerts || [], sg = d.signal, top = Math.max(1, ...mk.map(x => x.count));
    if (!d.cpes_total) { el.innerHTML = `<div class="head"><h2>Painel</h2></div><div class="card">${empty('Nenhuma CPE informou ainda', 'Configure o endereço e as credenciais do ACS na primeira CPE. Ela aparece aqui sozinha, em até um intervalo de informe.', can('settings.manage') ? '<a class="btn primary" href="/adocao" data-go>Ver o que configurar</a>' : '')}</div>`; return; }
    const levels = sg ? [['Bom', sg.good, 'ok', 'a partir de ' + dbm(sg.warning_dbm)], ['Atenção', sg.warning, 'warn', `de ${dbm(sg.critical_dbm)} a ${dbm(sg.warning_dbm)}`], ['Crítico', sg.critical, 'bad', 'abaixo de ' + dbm(sg.critical_dbm)], ['Sem leitura', sg.none, '', 'a CPE não informa o sinal']] : [], most = Math.max(1, ...levels.map(x => x[1]));
    el.innerHTML = `<div class="head"><h2>Painel</h2><span class="small muted push">atualizado às ${new Date().toLocaleTimeString('pt-BR', { hour: '2-digit', minute: '2-digit' })}</span></div><div class="kpis">${k(d.cpes_total, 'CPEs', '/cpes')}${k(d.cpes_online, 'Online', '/cpes?status=online')}${k(d.cpes_offline, 'Offline', '/cpes?status=offline')}${k(d.cpes_critical, 'Sinal crítico', '/cpes?status=critical_signal&sort=rx', 'bad')}
      ${k(d.alerts_open, 'Alertas abertos', '/alertas', 'warn')}${k(d.cpes_unlinked, 'Sem vínculo', '/sem-vinculo')}${k(d.informs_per_min, 'Informes por minuto')}${k(d.queue_backlog, 'Na fila')}</div>
      <div class="split"><div class="card flush"><div class="card-h"><h3>Alertas abertos</h3>${al.length ? '<a class="small" href="/alertas" data-go>Ver todos</a>' : ''}</div>
        ${al.length ? `<div class="tbl"><table class="fit"><tr class="hd"><th>Tipo</th><th>Alerta</th><th>CPE</th><th>Desde</th></tr>
        ${al.map(a => `<tr><td><span class="pill ${esc(a.severity)}">${esc(ALERTS[a.type] || a.type)}</span></td><td class="wrap">${alertText(a)}</td><td>${cpeLabel(a)}</td><td>${ago(a.opened_at)}</td></tr>`).join('')}</table></div>` : empty('Nenhum alerta aberto', 'As regras são verificadas a cada minuto.')}</div>
      <div class="stack">${sg ? `<div class="card"><h3>Sinal das CPEs online</h3><div class="bars">${levels.map(([n, v, c, t]) => `<${c === 'bad' && v ? 'a href="/cpes?status=critical_signal&sort=rx" data-go' : 'div'} class="bar ${c}"><span>${n} <span class="small muted">${t}</span></span><span class="n">${v.toLocaleString('pt-BR')}</span><i ${v ? `style="width:${(v / most * 100).toFixed(1)}%"` : 'class="none"'}></i></${c === 'bad' && v ? 'a' : 'div'}>`).join('')}</div></div>` : ''}<div class="card"><h3>Por fabricante</h3><div class="bars">${mk.map(x => `<a class="bar" href="/cpes?q=${encodeURIComponent(x.manufacturer)}" data-go><span>${esc(x.manufacturer || '(sem nome)')}</span><span class="n">${x.count.toLocaleString('pt-BR')}</span><i style="width:${(x.count / top * 100).toFixed(1)}%"></i></a>`).join('')}</div></div></div></div>`;
  };
  await draw(); countUp(el); every(el, 30000, draw);
}

let cpesURL = '/cpes'; // última busca, para o "voltar" da tela da CPE
const COLS = [['status', 'Situação'], ['serial', 'Serial'], ['model', 'Modelo'], ['pppoe', 'Login PPPoE'], ['subscriber', 'Assinante'], ['rx', 'Sinal RX'], ['ip', 'IP'], ['inform', 'Último informe']];
async function pageCPEs(el) {
  const u = new URLSearchParams(location.search);
  const S = { q: u.get('q') || '', status: u.get('status') || '', sort: u.get('sort') || '', dir: u.get('dir') || '', page: Math.max(1, +u.get('page') || 1) };
  const query = () => new URLSearchParams(Object.entries(S).filter(([k, v]) => v && !(k === 'page' && v === 1))).toString();
  el.innerHTML = `<div class="head"><h2>CPEs</h2></div><div class="toolbar">${searchBox(S.q, 'Serial, login, MAC, IP, fabricante, modelo, assinante')}
    <select id="st" aria-label="Filtro"><option value="">Todas</option><option value="favorite">Favoritas</option><option value="online">Online</option><option value="critical_signal">Sinal crítico</option>
    <option value="offline">Offline</option><option value="unlinked">Sem vínculo</option><option value="generic">Driver genérico</option></select>
    ${can('cpes.sync') ? '<button class="btn" id="bulk">Sincronizar a lista</button>' : ''}<button class="btn" id="csv" data-free>Baixar planilha</button></div><div id="list">${bones(8)}</div>`;
  const q = el.querySelector('#q'), st = el.querySelector('#st'), L = el.querySelector('#list'); st.value = S.status;
  let t, turn = 0, total = 0;
  const load = async quiet => {
    const mine = ++turn, qs = query(); cpesURL = '/cpes' + (qs ? '?' + qs : '');
    if (location.pathname === '/cpes') history.replaceState(null, '', cpesURL);
    if (!quiet) L.classList.add('wait');
    let r; try { r = await api('/cpes?' + qs); } catch (e) { if (mine === turn && !quiet) { L.classList.remove('wait'); pageError(L, e, () => load()); } return; }
    if (mine !== turn) return; // já foi feita outra busca
    L.classList.remove('wait'); total = r.total;
    const pages = Math.max(1, Math.ceil(r.total / r.per_page)); if (S.page > pages) { S.page = pages; return load(quiet); }
    if (!r.total) { L.innerHTML = `<div class="card">${S.q || S.status ? empty('Nenhuma CPE encontrada', 'Nada bate com a busca e o filtro atuais.', '<button class="btn" data-free id="clr">Limpar busca e filtro</button>') : empty('Nenhuma CPE ainda', 'Veja em Adoção o que configurar na primeira CPE.')}</div>`;
      const c = L.querySelector('#clr'); if (c) c.onclick = () => { S.q = q.value = S.status = st.value = ''; S.page = 1; q.parentElement.classList.remove('open'); load(); }; return; }
    L.innerHTML = `<div class="card flush tbl"><table class="fit"><tr class="hd"><th></th>${COLS.map(([k, n]) => `<th aria-sort="${S.sort === k ? (S.dir === 'desc' ? 'descending' : 'ascending') : 'none'}"><button type="button" class="sort" data-free data-sort="${k}">${n}</button></th>`).join('')}<th></th></tr>
      ${r.items.map((c, i) => `<tr class="click" data-i="${i}"><td class="heart-td">${heart(c.id, c.favorite)}</td><td>${pill(c.status)}</td><td class="mono"><a href="/cpes/${esc(c.id)}" data-go>${esc(c.serial_number)}</a></td>
        <td>${esc(cpeName(c))} ${c.driver_slug.startsWith('generic-') ? '<span class="tag">genérico</span>' : ''}</td>
        <td data-l="PPPoE">${esc(c.pppoe_username || '—')}</td><td data-l="Assinante">${esc(c.subscriber_name || (c.pppoe_username ? '—' : 'Sem vínculo'))}</td>
        <td data-l="Sinal RX" class="num ${c.status === 'critical_signal' ? 'bad' : ''}">${dbm(c.rx_power)}</td><td data-l="IP" class="mono">${esc(c.remote_ip || '—')}</td><td data-l="Informou" title="${esc(fmtDate(c.last_inform_at))}">${ago(c.last_inform_at)}</td><td class="act">${dotsBtn(`data-m="${i}"`)}</td></tr>`).join('')}</table></div>
      <div class="toolbar pager"><span class="muted">${r.total.toLocaleString('pt-BR')} CPEs${pages > 1 ? ` · página ${S.page} de ${pages}` : ''}</span>${pages > 1 ? `
      <button class="btn small" data-free id="prev" ${S.page <= 1 ? 'disabled' : ''}>Anterior</button><button class="btn small" data-free id="next" ${S.page >= pages ? 'disabled' : ''}>Próxima</button>` : ''}</div>`;
    L.querySelectorAll('tr[data-i]').forEach(tr => tr.onclick = e => { if (!e.target.closest('a,button') && !String(getSelection())) go('/cpes/' + r.items[tr.dataset.i].id); });
    L.querySelectorAll('[data-m]').forEach(b => b.onclick = e => { const c = r.items[b.dataset.m]; openMenu(e, cpeMenu(c, { reload: () => load(true), gone: () => load(true), extra: [['Abrir', () => go('/cpes/' + c.id)], can('cpes.sync') && ['Sincronizar agora', () => askTask(c, 'sync')]] })); });
    L.querySelectorAll('[data-sort]').forEach(b => b.onclick = () => { const k = b.dataset.sort; // 1.º clique cresce, 2.º decresce, 3.º volta ao padrão
      if (S.sort !== k) { S.sort = k; S.dir = ''; } else if (!S.dir) S.dir = 'desc'; else S.sort = S.dir = ''; S.page = 1; load(); });
    const move = d => { S.page += d; load().then(() => scrollTo({ top: 0 })); };
    if (pages > 1) { L.querySelector('#prev').onclick = () => move(-1); L.querySelector('#next').onclick = () => move(1); }
  };
  q.oninput = () => { clearTimeout(t); t = setTimeout(() => { S.q = q.value.trim(); S.page = 1; load(); }, 300); };
  st.onchange = () => { S.status = st.value; S.page = 1; load(); };
  el.querySelector('#csv').onclick = e => total ? downloadBtn(e.currentTarget, () => '/cpes/export?' + query()) : toast('Não há CPEs nesta lista.', true);
  const bulk = el.querySelector('#bulk');
  if (bulk) bulk.onclick = () => total ? confirmBox('Sincronizar a lista?', [`${total} ${total === 1 ? 'CPE' : 'CPEs'} desta busca serão sincronizadas (até 500 por vez).`, 'Quem não puder ser chamada agora sincroniza no próximo informe.'], 'Sincronizar', async () => {
    const r = await api('/cpes/bulk-sync', { method: 'POST', body: { q: S.q, status: S.status } }); toast(r.message); }) : toast('Não há CPEs nesta lista.', true);
  await load();
  every(el, 30000, () => L.contains(document.activeElement) ? null : load(true));
}

async function pageAlerts(el) {
  const qs = new URLSearchParams(location.search), type = qs.get('type') || '', tab = ['closed', 'regras'].includes(qs.get('status')) ? qs.get('status') : 'open';
  const set = (k, v) => { const u = new URLSearchParams(location.search); v ? u.set(k, v) : u.delete(k); history.replaceState(null, '', '/alertas' + (String(u) ? '?' + u : '')); pageAlerts(el).catch(e => pageError(el, e)); };
  el.innerHTML = `<div class="head"><h2>Alertas</h2>${tip('Um alerta fecha sozinho quando a condição some. Reconhecer só registra que alguém já está cuidando.')}</div>
    <div class="tabs">${[['open', 'Abertos'], ['closed', 'Fechados (30 dias)'], ['regras', 'Regras']].map(t => `<a href="?status=${t[0]}" data-s="${t[0]}" class="${tab === t[0] ? 'active' : ''}">${t[1]}</a>`).join('')}</div><div id="box">${bones(5)}</div>`;
  el.querySelectorAll('[data-s]').forEach(a => a.onclick = e => { e.preventDefault(); set('status', a.dataset.s === 'open' ? '' : a.dataset.s); });
  const box = el.querySelector('#box');
  if (tab === 'regras') { every(el, 0); await alertRules(box); return reveal(box); }
  const open = tab === 'open';
  box.innerHTML = `<div class="toolbar">${searchBox('', 'Serial, modelo, assinante ou texto')}<select id="ty" aria-label="Tipo"><option value="">Todos os tipos</option>${Object.entries(ALERTS).map(([k, v]) => `<option value="${k}" ${k === type ? 'selected' : ''}>${v}</option>`).join('')}</select></div><div id="list">${bones(5)}</div>`;
  const q = box.querySelector('#q'), L = box.querySelector('#list'); let list = [], page = 1, more = false;
  const read = p => api(`/alerts?status=${tab}&type=${encodeURIComponent(type)}&page=${p}`);
  const draw = () => {
    const w = q.value.trim().toLowerCase(), xs = list.filter(a => !w || [a.title, a.serial_number, a.manufacturer, a.product_class, a.subscriber_name, a.pppoe_username, ALERTS[a.type]].join(' ').toLowerCase().includes(w));
    if (!xs.length) { L.innerHTML = `<div class="card">${list.length ? empty('Nada encontrado', 'Nenhum alerta carregado bate com a busca.') : open ? empty('Nenhum alerta aberto', 'As regras são verificadas a cada minuto.') : empty('Nenhum alerta fechado', '')}</div>`; return; }
    L.innerHTML = `<div class="card flush tbl"><table class="fit"><tr class="hd"><th>Tipo</th><th>Alerta</th><th>CPE</th><th>Assinante</th><th>Aberto</th><th>${open ? 'Última verificação' : 'Fechado'}</th><th>Reconhecido</th></tr>
      ${xs.map(a => `<tr><td><span class="pill ${esc(a.severity)}">${esc(ALERTS[a.type] || a.type)}</span></td><td class="wrap">${alertText(a)}</td>
      <td>${cpeLabel(a)}<div class="small muted">${esc([a.manufacturer, a.product_class].filter(Boolean).join(' '))}</div></td>
      <td data-l="Assinante">${esc(a.subscriber_name || a.pppoe_username || '—')}</td><td data-l="Aberto" title="${esc(fmtDate(a.opened_at))}">${ago(a.opened_at)}</td>
      <td data-l="${open ? 'Verificado' : 'Fechado'}">${open ? ago(a.last_seen_at) : fmtDate(a.closed_at)}</td>
      <td>${a.ack_by ? esc(a.ack_by) + ' <span class="small muted">' + ago(a.ack_at) + '</span>' : open && can('alerts.manage') ? `<button class="btn small" data-ack="${a.id}">Reconhecer</button>` : '—'}</td></tr>`).join('')}</table></div>
      ${more ? '<div class="toolbar pager"><button class="btn small" data-free id="more">Carregar mais</button></div>' : ''}`;
    L.querySelectorAll('[data-ack]').forEach(b => b.onclick = async () => { const err = await busy(b, () => api(`/alerts/${b.dataset.ack}/ack`, { method: 'POST' }), 'Reconhecido'); if (err) toast(err.message, true); else await load(); });
    const m = L.querySelector('#more'); if (m) m.onclick = async () => { let xs2; const err = await busy(m, async () => { xs2 = await read(page + 1); }); if (err) return toast(err.message, true); page++; list = list.concat(xs2); more = xs2.length === 100; draw(); };
  };
  const load = async () => { list = await read(1); page = 1; more = list.length === 100; draw(); };
  q.oninput = draw; box.querySelector('#ty').onchange = e => set('type', e.target.value);
  await load(); every(el, 30000, () => page === 1 && !L.contains(document.activeElement) ? load() : null);
}
async function alertRules(el) {
  const rr = await api('/alert-rules'), edit = can('alerts.manage');
  const desc = {
    signal_critical: ['Sinal crítico', `RX abaixo de ${rr.signal_critical_dbm} dBm (ajuste em Adoção) ou acima do limite (saturação)`, 'acima de (dBm)', null],
    signal_degradation: ['Degradação de sinal', 'RX da última hora caiu, comparado com a mesma hora da janela', 'queda (dB)', 'janela (min)'],
    reboot_loop: ['CPE reiniciando', 'Número de reinícios dentro da janela', 'reinícios', 'janela (min)'],
    mass_offline: ['Queda em massa', 'CPEs que pararam de informar na mesma janela: um alerta só, não um por CPE', 'CPEs', 'janela (min)'],
    high_temperature: ['Temperatura alta', 'Temperatura do transceptor', 'acima de (°C)', null],
  };
  el.innerHTML = `<form class="card" id="rules">${rr.rules.map(x => { const d = desc[x.type] || [x.type, '', 'limite', 'janela'];
    return `<div class="rule" data-rule="${esc(x.type)}"><div><b>${d[0]}</b><div class="small muted">${d[1]}</div></div>
      <label><span>${d[2]}</span><input type="number" step="0.5" name="threshold" required value="${esc(x.threshold)}" ${edit ? '' : 'disabled'}></label>
      <div>${d[3] ? `<label><span>${d[3]}</span><input type="number" min="1" name="window_min" required value="${esc(x.window_min)}" ${edit ? '' : 'disabled'}></label>` : ''}</div>
      <label class="check"><input type="checkbox" name="enabled" ${x.enabled ? 'checked' : ''} ${edit ? '' : 'disabled'}> Ligada</label></div>`; }).join('')}
    ${edit ? '<div class="actions gap"><button class="btn primary">Salvar regras</button><span id="rm" class="small muted">Desligar uma regra fecha os alertas dela.</span></div>' : ''}</form>`;
  const R = el.querySelector('#rules'), sv = R.querySelector('.primary');
  R.onsubmit = async e => { e.preventDefault(); if (!sv) return;
    const err = await busy(sv, async () => { for (const row of R.querySelectorAll('[data-rule]')) {
        const body = { enabled: row.querySelector('[name=enabled]').checked, threshold: +row.querySelector('[name=threshold]').value };
        const wi = row.querySelector('[name=window_min]'); if (wi) body.window_min = +wi.value;
        await api('/alert-rules/' + row.dataset.rule, { method: 'PUT', body }); }
    }, 'Salvo');
    msg(R, '#rm', err ? err.message : 'Vale na próxima verificação (até 1 minuto).', !err); };
}

async function pageUnlinked(el) {
  el.innerHTML = `<div class="head"><h2>Sem vínculo</h2>${tip('CPEs sem login PPPoE lido (bridge, IPoE, IP fixo) e sem vínculo manual. Informe o login ou o código do assinante para vincular.')}</div>
    <div class="toolbar">${searchBox('', 'Serial, MAC, IP, modelo')}</div><div id="list">${bones(6)}</div>`;
  const q = el.querySelector('#q'), L = el.querySelector('#list'); let t, turn = 0;
  const load = async () => {
    const mine = ++turn, r = await api('/cpes?status=unlinked&sort=inform&dir=desc&q=' + encodeURIComponent(q.value.trim())); if (mine !== turn) return;
    L.innerHTML = !r.total ? `<div class="card">${q.value ? empty('Nada encontrado', 'Nenhuma CPE sem vínculo bate com a busca.') : empty('Todas as CPEs estão vinculadas', '')}</div>` : `<div class="card flush tbl"><table class="fit"><tr class="hd"><th>Serial</th><th>Modelo</th><th>IP</th><th>Situação</th><th>Vista pela 1.ª vez</th><th>Último informe</th><th></th></tr>
      ${r.items.map((c, i) => `<tr><td class="mono"><a href="/cpes/${esc(c.id)}" data-go>${esc(c.serial_number)}</a></td><td>${esc(cpeName(c))}</td><td data-l="IP" class="mono">${esc(c.remote_ip || '—')}</td><td>${pill(c.status)}</td>
        <td data-l="Vista" title="${esc(fmtDate(c.first_seen_at))}">${ago(c.first_seen_at)}</td><td data-l="Informou">${ago(c.last_inform_at)}</td><td class="act">${can('cpes.link') ? `<button class="btn small" data-lk="${i}">Vincular</button>` : ''}</td></tr>`).join('')}</table></div>
      ${r.total > r.items.length ? `<p class="small muted">Mostrando ${r.items.length} de ${r.total}. Use a busca para achar as outras ou veja <a href="/cpes?status=unlinked" data-go>a lista completa</a>.</p>` : ''}`;
    L.querySelectorAll('[data-lk]').forEach(b => b.onclick = () => linkDialog(r.items[b.dataset.lk], () => { toast('CPE vinculada.'); load(); }));
  };
  q.oninput = () => { clearTimeout(t); t = setTimeout(() => load().catch(e => pageError(L, e, load)), 300); };
  await load();
}

// ---------- gráfico de uma medida: linha, grade discreta e leitura do ponto sob o cursor ----------
function chart(points, key, label, unit, dec = 1) {
  const pts = points.filter(p => p[key] != null).map(p => [+new Date(p.ts), +p[key]]);
  const box = document.createElement('div'); box.className = 'card plot';
  const f = v => v.toFixed(dec).replace('.', ',') + ' ' + unit;
  if (pts.length < 2) { box.innerHTML = `<div class="plot-h"><h3>${label}</h3></div>${empty('Sem histórico suficiente', 'O gráfico aparece depois de algumas leituras.')}`; return box; }
  const vs = pts.map(p => p[1]), t0 = pts[0][0], t1 = pts[pts.length - 1][0], lo = Math.min(...vs), hi = Math.max(...vs);
  const pad = Math.max((hi - lo) * .12, dec ? .5 : 1), mn = key === 'rx_power' ? lo - pad : Math.max(0, lo - pad), mx = hi + pad;
  const X = t => (t - t0) / Math.max(1, t1 - t0) * 1000, Y = v => 100 - (v - mn) / (mx - mn) * 100;
  const gaps = pts.slice(1).map((p, i) => p[0] - pts[i][0]).sort((a, b) => a - b), gap = Math.max(gaps[gaps.length >> 1] * 4, 60000); // buraco sem leitura não vira linha
  const d = pts.map((p, i) => (i && p[0] - pts[i - 1][0] <= gap ? 'L' : 'M') + X(p[0]).toFixed(1) + ' ' + Y(p[1]).toFixed(2)).join('');
  const day = t1 - t0 > 36 * 36e5, when = t => new Date(t).toLocaleString('pt-BR', day ? { day: '2-digit', month: '2-digit' } : { hour: '2-digit', minute: '2-digit' });
  const now = `<b>${f(vs[vs.length - 1])}</b> <span class="muted">agora · de ${f(lo)} a ${f(hi)}</span>`;
  box.innerHTML = `<div class="plot-h"><h3>${label}</h3><span class="small" data-now>${now}</span></div>
    <div class="plot-b"><div class="yy">${[mx, (mx + mn) / 2, mn].map(v => `<span>${v.toFixed(mx - mn < 4 && dec ? 1 : 0).replace('.', ',')}</span>`).join('')}</div>
    <div class="area" tabindex="0" role="img" aria-label="${esc(label)}: agora ${esc(f(vs[vs.length - 1]))}, de ${esc(f(lo))} a ${esc(f(hi))}"><svg viewBox="0 0 1000 100" preserveAspectRatio="none" aria-hidden="true"><path class="grid" d="M0 0H1000M0 50H1000M0 100H1000"/><path class="line" d="${d}"/></svg><i class="cur" hidden></i><i class="dot" hidden></i></div></div>
    <div class="xx">${[0, .25, .5, .75, 1].map(k => `<span>${when(t0 + (t1 - t0) * k)}</span>`).join('')}</div>`;
  const A = box.querySelector('.area'), cur = box.querySelector('.cur'), dot = box.querySelector('.dot'), N = box.querySelector('[data-now]'); let at = pts.length - 1;
  const show = i => { at = Math.max(0, Math.min(pts.length - 1, i)); const p = pts[at]; cur.hidden = dot.hidden = false; cur.style.left = dot.style.left = X(p[0]) / 10 + '%'; dot.style.top = Y(p[1]) + '%';
    N.innerHTML = `<b>${f(p[1])}</b> <span class="muted">em ${new Date(p[0]).toLocaleString('pt-BR', { day: '2-digit', month: '2-digit', hour: '2-digit', minute: '2-digit' })}</span>`; };
  const hide = () => { cur.hidden = dot.hidden = true; N.innerHTML = now; };
  A.onpointermove = A.onpointerdown = e => { const r = A.getBoundingClientRect(), t = t0 + (e.clientX - r.left) / r.width * (t1 - t0); let a = 0, b = pts.length - 1;
    while (b - a > 1) { const m = (a + b) >> 1; pts[m][0] < t ? a = m : b = m; } show(t - pts[a][0] < pts[b][0] - t ? a : b); };
  A.onpointerleave = A.onblur = hide;
  A.onkeydown = e => { if (e.key === 'ArrowLeft' || e.key === 'ArrowRight') { e.preventDefault(); show(at + (e.key === 'ArrowLeft' ? -1 : 1)); } };
  return box;
}

async function pageCPE(el, id) {
  let c = await api('/cpes/' + id), tab = '', watching = null, looping = false;
  const TABS = [['geral', 'Geral'], ['historico', 'Histórico'], ['hosts', 'Dispositivos'], ['acoes', 'Ações'], ['eventos', 'Eventos']];
  el.innerHTML = `<div class="toolbar"><a href="${esc(cpesURL)}" data-go>← CPEs</a></div><div class="head" id="hd"></div><div id="run"></div><div id="al"></div><div class="kpis" id="kp"></div>
    <div class="tabs">${TABS.map(t => `<a href="?tab=${t[0]}" data-tab="${t[0]}">${t[1]}</a>`).join('')}</div><div id="tab"></div>`;
  const T = el.querySelector('#tab'), RUN = el.querySelector('#run');
  document.title = cpeName(c) + ' ' + c.serial_number + ' · QuasarACS';

  const head = () => {
    el.querySelector('#hd').innerHTML = `${heart(id, c.favorite)}<h2>${esc(cpeName(c))}</h2><span class="mono muted">${esc(c.serial_number)}</span> ${pill(c.status)}
      <div class="actions">${can('cpes.sync') ? '<button class="btn" id="sync">Sincronizar agora</button>' : ''}${dotsBtn('id="more"')}</div>`;
    const wc = (c.wifi || []).reduce((n, w) => n + (w.clients || 0), 0), k = (v, l, cls) => `<div class="kpi ${cls || ''}"><div class="v">${v}</div><div class="l">${l}</div></div>`;
    el.querySelector('#kp').innerHTML = k(dbm(c.rx_power), 'Sinal RX', c.status === 'critical_signal' ? 'bad' : '') + k(c.temperature == null ? '—' : esc((+c.temperature).toFixed(1).replace('.', ',')) + ' °C', 'Temperatura') + k(dur(c.pppoe_uptime_s), 'PPPoE conectado há') + k(dur(c.uptime_s), 'Ligada há') + k(c.wifi ? wc : '—', 'Clientes no Wi-Fi') + k(ago(c.last_inform_at), 'Último informe');
    const s = el.querySelector('#sync'); if (s) s.onclick = async () => { let r; const err = await busy(s, async () => { r = await sendTask(id, 'sync'); }, 'Pedido'); if (err) toast(err.message, true); else watch(r); };
    el.querySelector('#more').onclick = e => openMenu(e, cpeMenu(c, { task: watch, manage: manageMenu(c, watch), reload: refresh, gone: () => go(cpesURL) }));
  };
  const alerts = async () => { const xs = await api('/alerts?cpe=' + id).catch(() => []);
    el.querySelector('#al').innerHTML = (c.blocked ? '<div class="banner bad">Este roteador está bloqueado: o ACS derruba a conexão dele e não manda nada.</div>' : '') + xs.map(a => `<div class="banner ${a.severity === 'critical' ? 'bad' : ''}">${alertText(a)} <span class="small muted">desde ${esc(fmtDate(a.opened_at))}</span></div>`).join(''); };
  const refresh = async () => { c = await api('/cpes/' + id); head(); alerts(); if (tab === 'geral') general(); };

  // Acompanha a ação até a CPE responder e mostra o resultado no topo.
  const watch = r => { watching = { id: r.id, note: r.connection_request === 'ok' ? '' : r.message }; follow(); };
  const follow = async () => {
    if (looping) return; looping = true; let miss = 0;
    try { for (let n = 0; el.isConnected && T.isConnected; n++) {
      let ts; try { ts = await api(`/cpes/${id}/tasks`); miss = 0; } catch (e) { if (e.message === 'auth' || ++miss > 10) return; await wait(4000); continue; }
      if (tab === 'acoes') tasksTable(ts);
      const x = watching ? ts.find(y => y.id === watching.id) : ts.find(y => y.status === 'queued' || y.status === 'running');
      if (!x) return; if (!watching) watching = { id: x.id, note: '' };
      const active = x.status === 'queued' || x.status === 'running', res = taskResult(x), host = x.params && x.params.host ? ' em ' + x.params.host : '';
      const html = `<div class="card run"><span class="${active ? 'spinner small' : 'mark small ' + (x.status === 'done' ? 'good' : 'bad')}">${active ? '' : x.status === 'done' ? I.ok : I.bad}</span><div class="ver-text"><b>${esc(TASKS[x.type] || x.type)}${esc(host)}</b>
        <div class="small muted pre">${esc(active ? (x.status === 'running' ? (x.result && x.result.message) || 'A CPE recebeu o pedido. Esperando o resultado.' : watching.note || 'Esperando a CPE se conectar.') : res)}</div></div>${active ? '' : `<button type="button" class="icon-btn" data-free data-close aria-label="Fechar">${I.close}</button>`}</div>`;
      if (RUN.dataset.h !== html) { RUN.innerHTML = RUN.dataset.h = html; const b = RUN.querySelector('[data-close]'); if (b) b.onclick = () => { RUN.innerHTML = RUN.dataset.h = ''; }; }
      if (!active) { watching = null; await wait(1500); await refresh().catch(() => {}); return; }
      await wait(n < 60 ? 2000 : 8000);
    } } finally { looping = false; if (watching && el.isConnected && !miss) follow(); }
  };

  const general = () => {
    const res = c.resources || {}, kv = xs => `<div class="kv">${xs.filter(Boolean).map(([a, b]) => `<div>${a}</div><div>${b}</div>`).join('')}</div>`, mono = v => `<span class="mono">${esc(v || '—')}</span>`;
    T.innerHTML = `<div class="grid2"><div class="card"><h3>Conexão</h3>${kv([
      ['Assinante', `${esc(c.subscriber_name || (c.subscriber_id ? c.pppoe_base : 'Sem vínculo'))} ${c.link_source ? '<span class="tag">' + (c.link_source === 'manual' ? 'vínculo manual' : 'pelo PPPoE') + '</span>' : ''}`],
      ['Login PPPoE', esc(c.pppoe_username || '—')], ['Estado do PPPoE', esc({ Connected: 'conectado', Disconnected: 'desconectado', Connecting: 'conectando' }[c.pppoe_status] || c.pppoe_status || '—')],
      ['IP WAN', mono(c.wan_ip)], c.ipv6_prefix && ['Prefixo IPv6', mono(c.ipv6_prefix)], ['IP do informe', mono(c.remote_ip)], ['MAC WAN', mono(c.mac_wan)], ['Sinal TX', dbm(c.tx_power)]])}</div>
      <div class="card"><h3>Equipamento</h3>${kv([['Firmware', esc(c.software_version || '—')], ['Hardware', esc(c.hardware_version || '—')], ['Modelo de dados', esc((c.data_model || '—').toUpperCase())],
      ['Driver', `${esc(c.driver ? c.driver.name : c.driver_slug)} ${c.driver && c.driver.status === 'generic' ? '<span class="tag">genérico</span>' : ''}`], ['CPU e memória', `${res.cpu_pct ?? '—'}% e ${res.mem_pct ?? '—'}%`]])}</div>
      <div class="card"><div class="card-t" style="margin-bottom:10px"><h3>Wi-Fi</h3>${can('cpes.wifi.write') && (c.wifi || []).length ? '<button class="btn small" id="wf">Mudar</button>' : ''}</div>${(c.wifi || []).length ? `<table><tr><th>Rede</th><th>Banda</th><th>Canal</th><th>Clientes</th></tr>${c.wifi.map(w => `<tr><td class="wrap">${esc(w.ssid || 'rede ' + w.index)}${w.enabled ? '' : ' <span class="tag">desligada</span>'}</td><td>${esc(w.band || '?')} GHz</td><td>${esc(w.channel || '—')}${w.auto_channel ? ' <span class="small muted">auto</span>' : ''}</td><td>${esc(w.clients)}</td></tr>`).join('')}</table>` : '<span class="muted">Nenhuma rede lida.</span>'}</div>
      <div class="card"><h3>Conversa com o ACS</h3>${kv([['Último informe', fmtDate(c.last_inform_at)], ['Intervalo de informe', `${c.inform_interval_s ? c.inform_interval_s + ' s' : '—'} ${c.interval_state === 'refused' ? '(a CPE recusou a gravação)' : ''}`],
      ['Chamar na hora', esc({ set: 'credenciais gravadas', refused: 'a CPE recusou as credenciais', '': 'credenciais ainda não gravadas' }[c.conn_req_state] || c.conn_req_state)], ['Primeiro informe', fmtDate(c.first_seen_at)]])}</div>
      <div class="card"><div class="card-t"><h3>Anotações</h3>${can('cpes.link') ? `<button class="btn small" id="nt">${c.notes ? 'Editar' : 'Escrever'}</button>` : ''}</div><div class="pre ${c.notes ? '' : 'muted'}">${esc(c.notes || 'Nada anotado. Use para o local da instalação, contato ou avisos ao próximo técnico.')}</div></div></div>`;
    const wf = T.querySelector('#wf'); if (wf) wf.onclick = () => wifiDialog(c, watch);
    const nt = T.querySelector('#nt'); if (nt) nt.onclick = () => dialogBox({ title: 'Anotações da CPE', small: true, body: `<p style="margin:0">Todos que veem a CPE leem este texto. Não guarde senhas aqui.</p><textarea name="notes" class="plain" rows="7" maxlength="2000" aria-label="Anotações">${esc(c.notes)}</textarea>`,
      onOk: async f => { await api(`/cpes/${id}/notes`, { method: 'PUT', body: { notes: f.notes.value } }); await refresh(); } });
  };
  const tasksTable = ts => { T.innerHTML = `<div class="card flush tbl">${ts.length ? `<table class="fit"><tr class="hd"><th>Ação</th><th>Situação</th><th>Resultado</th><th>Pedida por</th><th>Quando</th></tr>
      ${ts.map(x => `<tr><td>${esc(TASKS[x.type] || x.type)}${x.params && x.params.host ? ' em ' + esc(x.params.host) : ''}</td><td><span class="pill ${esc(x.status)}">${esc(TSTATUS[x.status] || x.status)}</span></td>
        <td class="pre">${esc(taskResult(x) || '—')}</td><td data-l="Pedida por">${esc(x.requested_by)}</td><td data-l="Quando">${fmtDate(x.created_at)}</td></tr>`).join('')}</table>` : empty('Nenhuma ação ainda', 'Tudo o que for pedido a esta CPE aparece aqui com o resultado.')}</div>`; };
  const LOAD = {
    geral: async () => general(),
    historico: async () => {
      T.innerHTML = `<div class="toolbar"><select id="h" aria-label="Período"><option value="24">24 horas</option><option value="168">7 dias</option><option value="720">30 dias</option></select></div><div class="grid2 plots" id="ch"></div>`;
      const h = T.querySelector('#h'), C = T.querySelector('#ch');
      const load = async () => { C.classList.add('wait'); const v = h.value;
        try { const p = await api(`/cpes/${id}/metrics?hours=${v}`); if (v !== h.value) return;
          C.replaceChildren(chart(p, 'rx_power', 'Sinal RX', 'dBm'), chart(p, 'temperature', 'Temperatura', '°C'), chart(p, 'hosts_total', 'Dispositivos ativos', '', 0), chart(p, 'cpu_pct', 'CPU', '%', 0)); }
        finally { C.classList.remove('wait'); } };
      h.onchange = () => load().catch(e => pageError(C, e, load)); await load(); },
    hosts: async () => { const hs = await api(`/cpes/${id}/hosts`);
      T.innerHTML = `<div class="card flush tbl">${hs.length ? `<table class="fit"><tr class="hd"><th>Situação</th><th>Nome</th><th>MAC</th><th>IP</th><th>Interface</th><th>Visto</th></tr>
        ${hs.map(x => `<tr><td>${okPill(x.active, 'Ativo', 'Inativo')}</td><td>${esc(x.hostname || '(sem nome)')}</td><td data-l="MAC" class="mono">${esc(x.mac)}</td><td data-l="IP" class="mono">${esc(x.ip)}</td><td data-l="Interface">${esc(x.interface || '—')}</td><td data-l="Visto">${ago(x.last_seen_at)}</td></tr>`).join('')}</table>` : empty('Nenhum dispositivo lido', 'A lista vem na próxima sincronização.')}</div>`; },
    acoes: async () => tasksTable(await api(`/cpes/${id}/tasks`)),
    eventos: async () => { const evs = await api(`/cpes/${id}/events`);
      T.innerHTML = `<div class="card flush tbl">${evs.length ? `<table class="fit"><tr class="hd"><th>Quando</th><th>Evento</th><th>Detalhe</th></tr>
        ${evs.map(x => `<tr><td>${fmtDate(x.ts)}</td><td>${esc(EVENTS[x.type] || x.type)}</td><td class="wrap muted">${esc(human(x.detail))}</td></tr>`).join('')}</table>` : empty('Sem eventos', '')}</div>`; },
  };
  const open = async name => { tab = LOAD[name] ? name : 'geral'; const mine = tab;
    el.querySelectorAll('[data-tab]').forEach(a => a.classList.toggle('active', a.dataset.tab === tab));
    if (tab !== 'geral') T.innerHTML = bones(4);
    try { await LOAD[tab](); if (mine === tab) reveal(T); } catch (e) { if (mine === tab) pageError(T, e, () => open(mine)); } };
  el.querySelectorAll('[data-tab]').forEach(a => a.onclick = e => { e.preventDefault(); history.replaceState(null, '', '?tab=' + a.dataset.tab); open(a.dataset.tab); });
  head(); alerts(); await open(new URLSearchParams(location.search).get('tab') || 'geral');
  follow(); every(el, 30000, refresh);
}

async function pageAdoption(el) {
  const tab = new URLSearchParams(location.search).get('tab') === 'ajustes' ? 'ajustes' : 'dados';
  const [s, sys] = await Promise.all([api('/settings/acs'), api('/system')]);
  const url = s.acs_public_url || `http://${location.hostname}:${s.cwmp_port}/`;
  el.innerHTML = `<div class="head"><h2>Adoção das CPEs</h2></div><div class="tabs">${[['dados', 'Configurar uma CPE'], ['ajustes', 'Ajustes']].map(t => `<a href="?tab=${t[0]}" data-tab="${t[0]}" class="${tab === t[0] ? 'active' : ''}">${t[1]}</a>`).join('')}</div><div id="box"></div>`;
  el.querySelectorAll('[data-tab]').forEach(a => a.onclick = e => { e.preventDefault(); history.replaceState(null, '', '?tab=' + a.dataset.tab); pageAdoption(el).catch(x => pageError(el, x)); });
  const box = el.querySelector('#box');
  if (tab === 'ajustes') { every(el, 0); adoptionSettings(box, s, url); return reveal(box); }
  const copy = (id, v, secret) => `<div class="copy"><input id="${id}" readonly value="${esc(v)}" ${secret ? 'type="password"' : ''}>${secret ? `<button class="btn" data-show="${id}">Mostrar</button>` : ''}<button class="btn" data-copy="${id}">Copiar</button></div>`;
  box.innerHTML = `<div class="split even"><div class="card"><h3>O que preencher na CPE</h3><p class="muted" style="margin-top:0">No equipamento, em <b>TR-069</b> (também chamado de ACS ou Gerenciamento remoto):</p>
      <div class="kv mid"><div>URL do ACS</div><div>${copy('u', url)}</div><div>Usuário</div><div>${copy('us', s.acs_username)}</div><div>Senha</div><div>${copy('pw', s.acs_password, true)}</div>
      <div>Informe periódico</div><div>ligado, 300 s (o ACS ajusta sozinho depois)</div><div>Connection Request</div><div>em branco (o ACS grava usuário e senha próprios em cada CPE)</div></div>
      <p class="small muted">A CPE precisa alcançar este servidor na porta ${esc(s.cwmp_port)} e ter endereço numa destas redes: <span class="mono">${esc(sys.cpe_networks.join(', '))}</span>. ${can('settings.manage') ? '<a href="/configuracoes?tab=rede" data-go>Mudar as redes</a>' : ''}</p></div>
    <div><div class="card flush"><div class="card-h"><h3>Últimas CPEs a chegar</h3><span class="live small muted">atualiza sozinho</span></div><div id="rec"></div></div>
      <div class="card flush gap"><div class="card-h"><h3>Chamadas recusadas ${tip('Quem chamou a porta das CPEs nas últimas 24 horas e não foi aceito. Some daqui assim que o mesmo endereço conseguir informar.', true)}</h3></div><div id="ref"></div></div></div></div>`;
  box.querySelectorAll('[data-show]').forEach(b => b.onclick = () => { const i = box.querySelector('#' + b.dataset.show); i.type = i.type === 'password' ? 'text' : 'password'; b.textContent = i.type === 'password' ? 'Mostrar' : 'Ocultar'; });
  const live = async () => { const a = await api('/adoption');
    box.querySelector('#rec').innerHTML = a.recent.length ? `<div class="tbl"><table class="fit"><tr class="hd"><th>Serial</th><th>Modelo</th><th>IP</th><th>Chegou</th></tr>${a.recent.map(x => `<tr><td class="mono"><a href="/cpes/${esc(x.id)}" data-go>${esc(x.serial_number)}</a></td><td>${esc(cpeName(x))}</td><td data-l="IP" class="mono">${esc(x.remote_ip || '—')}</td><td data-l="Chegou" title="${esc(fmtDate(x.first_seen_at))}">${ago(x.first_seen_at)}</td></tr>`).join('')}</table></div>` : empty('Esperando a primeira CPE', 'Assim que ela informar, aparece aqui.');
    box.querySelector('#ref').innerHTML = a.refused.length ? `<div class="tbl"><table class="fit"><tr class="hd"><th>IP</th><th>Motivo</th><th>Quando</th></tr>${a.refused.map(x => `<tr><td class="mono">${esc(x.ip)}</td><td class="wrap">${esc(x.why[0].toUpperCase() + x.why.slice(1))}</td><td>${ago(x.at)}</td></tr>`).join('')}</table></div>` : empty('Nenhuma recusa', 'Se a CPE não aparece em nenhuma das duas listas, a chamada dela não está chegando ao servidor: confira a rota e a porta.'); };
  await live(); every(el, 5000, live);
}
function adoptionSettings(el, s, url) {
  el.innerHTML = `<form class="card" id="f"><div class="cols"><div><h3>Conversa com as CPEs</h3>
      <label>URL do ACS mostrada aos técnicos (opcional)</label><input name="acs_public_url" value="${esc(s.acs_public_url)}" placeholder="${esc(url)}">
      <label>Intervalo de informe (segundos; faixa de ${esc(s.tier)} CPEs)</label><input name="inform_interval_s" type="number" min="60" max="86400" required value="${esc(s.inform_interval_s)}">
      <label class="check"><input type="checkbox" name="conn_req_enabled" ${s.conn_req_enabled ? 'checked' : ''}> Gravar credenciais de Connection Request nas CPEs</label>
      <label class="check"><input type="checkbox" name="allow_basic" ${s.allow_basic ? 'checked' : ''}> Aceitar autenticação Basic (só CPEs antigas sem Digest)</label></div>
    <div><h3>Limites de sinal</h3><label>Crítico abaixo de (dBm)</label><input name="signal_critical_dbm" type="number" step="0.5" required value="${esc(s.signal_critical_dbm)}">
      <label>Atenção abaixo de (dBm)</label><input name="signal_warning_dbm" type="number" step="0.5" required value="${esc(s.signal_warning_dbm)}"></div>
    <div><h3>Senha do ACS</h3><p class="muted" style="margin-top:0">É a senha que todas as CPEs usam para entrar. Trocar exige reconfigurar todas.</p><button type="button" class="btn danger" id="regen">Gerar nova senha</button></div></div>
    <div class="actions gap"><button class="btn primary">Salvar</button><span id="m"></span></div></form>`;
  const f = el.querySelector('#f');
  f.onsubmit = async e => { e.preventDefault();
    const body = { acs_public_url: f.acs_public_url.value, inform_interval_s: +f.inform_interval_s.value, signal_critical_dbm: +f.signal_critical_dbm.value,
      signal_warning_dbm: +f.signal_warning_dbm.value, allow_basic: f.allow_basic.checked, conn_req_enabled: f.conn_req_enabled.checked };
    const err = await busy(f.querySelector('.primary'), () => api('/settings/acs', { method: 'PUT', body }), 'Salvo'); msg(el, '#m', err ? err.message : '', !err); };
  el.querySelector('#regen').onclick = () => confirmBox('Gerar nova senha do ACS?', ['Todas as CPEs já configuradas param de ser aceitas até receberem a senha nova.', 'A senha atual deixa de valer na hora.'], 'Gerar nova senha', async () => {
    await api('/settings/acs', { method: 'PUT', body: { regenerate_password: true } }); go('/adocao'); }, true);
}

async function pageDrivers(el) {
  const ds = await api('/drivers'), manage = can('drivers.manage'), again = () => pageDrivers(el);
  el.innerHTML = `<div class="head"><h2>Drivers</h2>${tip('Cada driver traduz os parâmetros de uma família de CPEs. CPE sem driver próprio usa o genérico (TR-098 ou TR-181).')}${manage ? '<div class="actions"><button class="btn" id="imp">Importar</button></div>' : ''}</div>
    <div class="toolbar">${searchBox('', 'Nome, fabricante ou classe')}</div><div class="card flush tbl" id="list"></div>`;
  const q = el.querySelector('#q'), L = el.querySelector('#list');
  const draw = () => { const w = q.value.trim().toLowerCase(), xs = ds.filter(d => !w || [d.name, d.slug, d.manufacturer, d.product_class].join(' ').toLowerCase().includes(w));
    L.innerHTML = xs.length ? `<table class="fit"><tr class="hd"><th>Driver</th><th>Situação</th><th>Modelo de dados</th><th>Fabricante</th><th>Classe</th><th>Origem</th><th>CPEs</th><th></th></tr>
    ${xs.map(d => `<tr><td>${esc(d.name)}<div class="small muted mono">${esc(d.slug)}</div></td><td><span class="tag">${esc({ homologated: 'homologado', community: 'comunidade', generic: 'genérico' }[d.status] || d.status)}</span></td>
      <td data-l="Dados">${esc((d.data_model || 'qualquer').toUpperCase())}</td><td data-l="Fabricante" class="mono small wrap">${esc(d.manufacturer || '*')}</td><td data-l="Classe" class="mono small wrap">${esc(d.product_class || '*')}</td>
      <td data-l="Origem">${d.source === 'builtin' ? 'embutido' : 'enviado'}</td><td data-l="CPEs">${d.cpes}</td><td class="act">${manage ? dotsBtn(`data-m="${esc(d.slug)}" data-src="${esc(d.source)}"`) : ''}</td></tr>`).join('')}</table>` : empty('Nenhum driver encontrado', '');
    L.querySelectorAll('[data-m]').forEach(b => b.onclick = e => { const slug = b.dataset.m; openMenu(e, [['Exportar', () => download(`/drivers/${encodeURIComponent(slug)}/export`).catch(x => toast(x.message, true))],
      b.dataset.src === 'upload' && ['Apagar', () => confirmBox('Apagar o driver ' + slug + '?', ['As CPEs que o usam voltam para o driver genérico.'], 'Apagar', async () => { await api('/drivers/' + slug, { method: 'DELETE' }); again(); }, true), 'danger']]); }); };
  q.oninput = draw; draw();
  const imp = el.querySelector('#imp');
  if (imp) imp.onclick = () => dialogBox({ title: 'Importar driver ou pacote', small: true, ok: 'Importar', body: '<label>Arquivo .json</label><input name="file" type="file" accept=".json,application/json" required>',
    onOk: async f => { await api('/drivers', { method: 'POST', body: await f.file.files[0].text() }); again(); } });
}

async function pageUsers(el) {
  const tab = new URLSearchParams(location.search).get('tab') === 'perfis' ? 'perfis' : 'usuarios', again = () => pageUsers(el).catch(e => pageError(el, e));
  const [us, roles] = await Promise.all([api('/users'), api('/roles')]);
  const ropt = sel => roles.map(r => `<option value="${r.id}" ${r.id === sel ? 'selected' : ''}>${esc(r.name)}</option>`).join('');
  el.innerHTML = `<div class="head"><h2>Usuários</h2>${tab === 'usuarios' ? '<div class="actions"><button class="btn primary" id="new">Novo usuário</button></div>' : ''}</div>
    <div class="tabs">${[['usuarios', 'Usuários'], ['perfis', 'Perfis']].map(t => `<a href="?tab=${t[0]}" data-tab="${t[0]}" class="${tab === t[0] ? 'active' : ''}">${t[1]}</a>`).join('')}</div><div id="box"></div>`;
  el.querySelectorAll('[data-tab]').forEach(a => a.onclick = e => { e.preventDefault(); history.replaceState(null, '', '?tab=' + a.dataset.tab); again(); });
  const box = el.querySelector('#box');
  if (tab === 'perfis') {
    box.innerHTML = `<div class="grid2">${roles.map(r => `<div class="card"><div class="card-t"><h3>${esc(r.name)}</h3><button class="btn small" data-r="${r.id}">Editar</button></div>
      <div class="small muted">${us.filter(u => u.role_id === r.id && u.active).length} ${us.filter(u => u.role_id === r.id && u.active).length === 1 ? 'usuário ativo' : 'usuários ativos'}${r.require_2fa ? ' · exige 2FA' : ''}</div><p style="margin:10px 0 0">${r.builtin === 'admin' ? 'Pode tudo.' : esc(r.permissions.map(x => PERMS[x] || x).join(', ') || 'Nenhuma permissão.')}</p></div>`).join('')}</div>`;
    box.querySelectorAll('[data-r]').forEach(b => b.onclick = () => { const r = roles.find(x => x.id === +b.dataset.r), adm = r.builtin === 'admin';
      dialogBox({ title: 'Perfil ' + r.name, body: `<div class="cols"><div><h3>O que pode fazer</h3>${adm ? '<p class="muted">O Administrador sempre pode tudo, para ninguém ficar trancado para fora.</p>' : `<div class="checks">${Object.entries(PERMS).map(([k, v]) => `<label class="check"><input type="checkbox" name="p" value="${k}" ${r.permissions.includes(k) ? 'checked' : ''}> ${esc(v[0].toUpperCase() + v.slice(1))}</label>`).join('')}</div>`}</div>
        <div><h3>Segurança</h3><label class="check"><input type="checkbox" name="require_2fa" ${r.require_2fa ? 'checked' : ''}> Exigir verificação em duas etapas (2FA)</label></div></div>`,
        onOk: async f => { const body = { require_2fa: f.require_2fa.checked }; if (!adm) body.permissions = [...f.querySelectorAll('[name=p]:checked')].map(x => x.value); await api('/roles/' + r.id, { method: 'PUT', body }); again(); } }); });
    return;
  }
  box.innerHTML = `<div class="card flush tbl"><table class="fit"><tr class="hd"><th>Nome</th><th>E-mail</th><th>Perfil</th><th>2FA</th><th>Situação</th><th>Último acesso</th><th></th></tr>
    ${us.map(u => `<tr><td>${esc(u.name)}</td><td>${esc(u.email)}</td><td data-l="Perfil">${esc((roles.find(r => r.id === u.role_id) || {}).name)}</td>
      <td data-l="2FA">${u.totp_enabled ? 'ligado' : 'desligado'}</td><td>${okPill(u.active, 'Ativo', 'Desativado')}</td><td data-l="Último acesso">${u.last_login_at ? fmtDate(u.last_login_at) : 'nunca'}</td><td class="act">${dotsBtn(`data-u="${u.id}"`)}</td></tr>`).join('')}</table></div>`;
  const upd = async (id, body) => { await api('/users/' + id, { method: 'PUT', body }); again(); };
  box.querySelectorAll('[data-u]').forEach(b => b.onclick = e => { const u = us.find(x => x.id === +b.dataset.u); openMenu(e, [
    ['Trocar perfil', () => dialogBox({ title: 'Perfil de ' + u.name, small: true, body: `<label>Perfil</label><select name="role_id">${ropt(u.role_id)}</select>`, onOk: f => upd(u.id, { role_id: +f.role_id.value }) })],
    ['Nova senha', () => dialogBox({ title: 'Nova senha de ' + u.name, small: true, body: '<label>Senha (mínimo 8)</label><input name="p" type="password" minlength="8" required autocomplete="new-password">', onOk: f => upd(u.id, { password: f.p.value }) })],
    u.totp_enabled && ['Zerar 2FA', () => confirmBox('Desligar o 2FA de ' + u.name + '?', ['A pessoa passa a entrar só com a senha até ligar de novo.'], 'Desligar', () => upd(u.id, { reset_2fa: true }), true)],
    u.active ? ['Desativar', () => confirmBox('Desativar ' + u.name + '?', ['A pessoa sai do painel e não consegue mais entrar.', 'Dá para ativar de novo quando quiser.'], 'Desativar', () => upd(u.id, { active: false }), true), 'danger']
      : ['Ativar', () => confirmBox('Ativar ' + u.name + '?', ['A pessoa volta a entrar com a mesma senha.'], 'Ativar', () => upd(u.id, { active: true }))]]); });
  el.querySelector('#new').onclick = () => dialogBox({ title: 'Novo usuário', ok: 'Criar', body: `<div class="cols"><div><h3>Quem é</h3><label>Nome</label><input name="name" required><label>E-mail</label><input name="email" type="email" required autocomplete="off"></div>
      <div><h3>Acesso</h3><label>Senha inicial (mínimo 8)</label><input name="password" type="password" minlength="8" required autocomplete="new-password"><label>Perfil</label><select name="role_id">${ropt(0)}</select></div>
      <div><h3>O que cada perfil pode</h3>${roles.map(r => `<p style="margin:0 0 8px"><b>${esc(r.name)}</b><br><span class="small muted">${r.permissions.map(x => esc(PERMS[x] || x)).join(', ')}</span></p>`).join('')}</div></div>`,
    onOk: async f => { const d = Object.fromEntries(new FormData(f)); d.role_id = +d.role_id; await api('/users', { method: 'POST', body: d }); again(); } });
}
const PERMS = { 'cpes.view': 'ver CPEs', 'cpes.secrets.view': 'ver senhas', 'cpes.sync': 'sincronizar', 'cpes.reboot': 'reiniciar', 'cpes.diagnostics': 'fazer ping e traceroute', 'cpes.tree': 'ver parâmetros (API)', 'cpes.link': 'vincular assinante',
  'cpes.wifi.write': 'mudar o Wi-Fi', 'cpes.pppoe.write': 'trocar o login PPPoE', 'cpes.factory_reset': 'voltar ao padrão de fábrica', 'firmware.manage': 'enviar e atualizar firmware', 'ztp.manage': 'cadastrar configuração automática', 'recovery.manage': 'liberar e bloquear roteadores', 'cpes.delete': 'apagar CPE', 'drivers.manage': 'gerenciar drivers', 'alerts.manage': 'reconhecer alertas e mudar regras', 'field.use': 'usar o Modo Campo', 'users.manage': 'gerenciar usuários', 'settings.manage': 'mudar configurações e atualizar', 'backups.manage': 'gerenciar backups', 'audit.view': 'ver auditoria' };

async function pageAudit(el) {
  el.innerHTML = `<div class="head"><h2>Auditoria</h2></div><div class="toolbar">${searchBox('', 'Pessoa, IP, serial ou ação')}<select id="who" aria-label="Quem"><option value="user">Feito por pessoas</option><option value="system">Feito pelo sistema</option><option value="">Tudo</option></select></div><div id="list">${bones(8)}</div>`;
  const q = el.querySelector('#q'), who = el.querySelector('#who'), L = el.querySelector('#list'); let rows = [], page = 1, t, turn = 0;
  const read = p => api(`/audit?page=${p}&who=${who.value}&q=${encodeURIComponent(q.value.trim())}&acts=${acts()}`);
  const acts = () => { const w = q.value.trim().toLowerCase(); return w ? Object.keys(ACTIONS).filter(k => ACTIONS[k].toLowerCase().includes(w)).join() : ''; };
  const draw = more => { L.innerHTML = rows.length ? `<div class="card flush tbl"><table class="fit"><tr class="hd"><th>Quando</th><th>Quem</th><th>O que fez</th><th>CPE</th><th>Detalhe</th><th>IP</th></tr>
      ${rows.map(a => `<tr><td>${fmtDate(a.created_at)}</td><td class="wrap">${esc((a.actor_name || a.actor_type).replace(/ <.*>$/, ''))}</td><td>${esc(ACTIONS[a.action] || a.action)}${a.status === 'success' ? '' : ' <span class="pill failed">falhou</span>'}</td><td>${a.cpe_id ? cpeLabel(a) : ''}</td>
        <td class="wrap muted">${esc([human(a.new_value), a.error_detail].filter(Boolean).join(' · '))}</td><td class="mono muted">${esc(a.ip)}</td></tr>`).join('')}</table></div>${more ? '<div class="toolbar pager"><button class="btn small" data-free id="more">Carregar mais</button></div>' : ''}` : `<div class="card">${empty('Nenhum registro', q.value ? 'Nada bate com a busca.' : '')}</div>`;
    const m = L.querySelector('#more'); if (m) m.onclick = async () => { let xs; const err = await busy(m, async () => { xs = await read(page + 1); }); if (err) return toast(err.message, true); page++; rows = rows.concat(xs); draw(xs.length === 100); }; };
  const load = async () => { const mine = ++turn; L.classList.add('wait'); try { const xs = await read(1); if (mine !== turn) return; rows = xs; page = 1; draw(xs.length === 100); } finally { L.classList.remove('wait'); } };
  const again = () => load().catch(e => pageError(L, e, again));
  q.oninput = () => { clearTimeout(t); t = setTimeout(again, 300); }; who.onchange = again;
  await load();
}

async function pageSystem(el) {
  const draw = async () => {
    const [s, lic, h] = await Promise.all([api('/system'), api('/license/status'), fetch('/api/v1/health', { signal: AbortSignal.timeout(8000) }).then(r => r.json()).catch(() => ({}))]), m = s.metrics || {}, used = m.disk_free_pct == null ? null : 100 - m.disk_free_pct;
    el.innerHTML = `<div class="head"><h2>Sistema</h2></div><div class="grid2"><div class="card"><h3>Servidor</h3><div class="kv">
      <div>Versão</div><div>${esc(s.version)} ${s.commit ? '<span class="mono muted">' + esc(s.commit.slice(0, 7)) + '</span>' : ''}</div>
      <div>Banco de dados</div><div>${okPill(h.db === 'ok', 'Funcionando', 'Sem resposta')}</div><div>Fila (Redis)</div><div>${okPill(h.redis === 'ok', 'Funcionando', 'Sem resposta')}</div>
      <div>Estrutura do banco</div><div class="mono">${esc(s.migration)}</div><div>Porta das CPEs</div><div>${esc(s.cwmp_addr)} ${s.cwmp_tls ? '+ HTTPS' : '(HTTP com Digest)'}</div><div>Faixa</div><div>${esc(m.tier)} CPEs</div></div></div>
      <div class="card"><h3>Agora</h3><div class="kv"><div>Informes por minuto</div><div>${esc(m.informs_per_min ?? '—')}</div><div>Na fila</div><div>${esc(m.queue_backlog ?? '—')}</div>
      <div>Disco usado</div><div>${used == null ? '—' : `${used}%<div class="meter ${used > 85 ? 'bad' : ''}"><i style="width:${used}%"></i></div>`}</div></div></div>
      <div class="card"><h3>Licença (Central NQ)</h3><div class="kv">
      <div>Situação</div><div>${!lic.enabled ? 'desligada (desenvolvimento)' : lic.allowed ? 'liberada' : 'bloqueada'}</div>
      <div>Cliente</div><div>${esc(lic.customer_name || '—')}</div><div>Plano</div><div>${esc(lic.plan_name || '—')}</div>
      <div>Último contato</div><div>${fmtDate(lic.last_ok_at)}</div><div>Válida até</div><div>${fmtDate(lic.valid_until)}</div>
      ${lic.last_error ? `<div>Último erro</div><div class="bad">${esc(lic.last_error)}</div>` : ''}</div>
      ${can('settings.manage') && lic.enabled ? '<button class="btn gap" id="chk">Verificar agora</button>' : ''}</div></div>`;
    const chk = el.querySelector('#chk'); if (chk) chk.onclick = async () => { const err = await busy(chk, () => api('/license/refresh', { method: 'POST' }), 'Verificado'); if (err) toast(err.message, true); else draw(); };
  };
  await draw(); every(el, 15000, () => el.querySelector('[data-busy]') ? null : draw());
}

const device = ua => { const b = [[/Edg\//, 'Edge'], [/OPR\//, 'Opera'], [/Firefox\//, 'Firefox'], [/Chrome\//, 'Chrome'], [/Safari\//, 'Safari']].find(x => x[0].test(ua)), s = [[/Windows/, 'Windows'], [/Android/, 'Android'], [/iPhone|iPad/, 'iPhone ou iPad'], [/Mac OS/, 'Mac'], [/Linux/, 'Linux']].find(x => x[0].test(ua));
  return (b ? b[1] : 'Outro programa') + (s ? ' no ' + s[1] : ''); };
async function pageAccount(el) {
  const TABS = [['dados', 'Meus dados'], ['seguranca', 'Segurança'], ['sessoes', 'Sessões'], ['atividade', 'Atividade']], want = new URLSearchParams(location.search).get('tab'), tab = TABS.some(t => t[0] === want) ? want : 'dados';
  const again = () => pageAccount(el).catch(e => pageError(el, e, again));
  const p = await api('/auth/profile');
  el.innerHTML = `<div class="head"><h2>Minha conta</h2></div>${needs2FA() ? '<div class="banner">Seu perfil exige a verificação em duas etapas. Ligue-a aqui para liberar o resto do painel.</div>' : ''}
    <div class="tabs">${TABS.map(t => `<a href="?tab=${t[0]}" data-tab="${t[0]}" class="${tab === t[0] ? 'active' : ''}">${t[1]}</a>`).join('')}</div><div id="box"></div>`;
  el.querySelectorAll('[data-tab]').forEach(a => a.onclick = e => { e.preventDefault(); if (needs2FA()) return; history.replaceState(null, '', '?tab=' + a.dataset.tab); again(); });
  const box = el.querySelector('#box');
  ({ dados: accountData, seguranca: accountSecurity, sessoes: accountSessions, atividade: accountActivity })[tab](box, p, again); reveal(box);
}
function accountData(el, p) {
  const pref = themePref();
  el.innerHTML = `<div class="grid2"><form class="card" id="f"><h3>Meus dados</h3><label for="a-n">Nome</label><input id="a-n" name="name" required maxlength="80" autocomplete="name" value="${esc(ME.name)}">
      <label for="a-e">E-mail (usado para entrar)</label><input id="a-e" value="${esc(ME.email)}" disabled><div class="kv gap"><div>Conta criada em</div><div>${fmtDate(p.created_at)}</div></div>
      <button class="btn primary gap">Salvar</button><div id="m"></div></form>
    <div class="card"><h3>Aparência</h3><p class="muted" style="margin-top:0">Fica guardada na sua conta e vale em qualquer computador.</p>
      <div class="themes" role="radiogroup" aria-label="Aparência">${[['', 'Automática', 'auto'], ['light', 'Clara', 'light'], ['dark', 'Escura', 'dark']].map(([v, n, c]) => `<label class="theme"><input type="radio" name="theme" value="${v}" ${v === pref ? 'checked' : ''}><i class="swatch ${c}"><b></b><b></b><b></b></i><span>${n}</span></label>`).join('')}</div>
      <p class="small muted">Automática acompanha o tema do computador ou do celular.</p></div>
    <div class="card"><h3>Perfil: ${esc(ME.role_name)}</h3><p class="muted" style="margin-top:0">O que você pode fazer. Quem muda isso é quem administra os usuários.</p>
      <ul class="points">${ME.permissions.map(x => PERMS[x] || x).map(x => `<li>${esc(x[0].toUpperCase() + x.slice(1))}</li>`).join('')}</ul></div></div>`;
  el.querySelectorAll('[name=theme]').forEach(r => r.onchange = () => chooseTheme(r.value));
  const f = el.querySelector('#f');
  f.onsubmit = async e => { e.preventDefault(); const name = f.name.value.trim(), err = await busy(f.querySelector('.btn'), () => api('/auth/me', { method: 'PUT', body: { name } }), 'Salvo');
    if (err) return msg(el, '#m', err.message); ME.name = name; const me = document.querySelector('.side .me b'), l = document.querySelector('.layout'); if (me) me.textContent = name; if (l) l.dataset.key = JSON.stringify([ME.id, ME.name, ME.role_name, ME.permissions]); };
}
function accountSecurity(el, p, again) {
  el.innerHTML = `<div class="grid2"><form class="card" id="pw"><h3>Trocar senha</h3>${pwField('a-c', 'Senha atual', 'current', 'current-password')}${pwField('a-p', 'Nova senha (mínimo 8)', 'new', 'new-password', 'minlength="8" maxlength="72"')}${pwField('a-r', 'Repita a nova senha', 'again', 'new-password')}
    <p class="small muted">Ao trocar, as suas outras sessões são encerradas.</p><button class="btn primary">Trocar senha</button><div id="pm"></div></form><form class="card" id="tf"></form></div>`;
  const pw = el.querySelector('#pw'), tf = el.querySelector('#tf');
  pw.onsubmit = async e => { e.preventDefault(); const d = Object.fromEntries(new FormData(pw)); if (d.new !== d.again) return msg(el, '#pm', 'As senhas novas não conferem.'); if (d.new === d.current) return msg(el, '#pm', 'A senha nova é igual à atual.'); delete d.again;
    const err = await busy(pw.querySelector('.btn.primary'), () => api('/auth/password', { method: 'POST', body: d }), 'Senha trocada'); msg(el, '#pm', err ? err.message : 'As outras sessões foram encerradas.', !err); if (!err) pw.reset(); };
  const code = '<input id="c" name="code" inputmode="numeric" pattern="[0-9]{6}" maxlength="6" required autocomplete="one-time-code" title="6 números">';
  const send = async (path, text) => { const err = await busy(tf.querySelector('[data-ok]'), async () => { await api(path, { method: 'POST', body: { code: tf.code.value } }); ME = await api('/auth/me'); }, text); if (err) msg(tf, '#m', err.message); else route(); };
  if (ME.totp_enabled) {
    tf.innerHTML = `<h3>Verificação em duas etapas</h3><div class="ver-state"><span class="mark good">${I.ok}</span><div class="ver-text"><b>Ligada</b><div class="small muted">O painel pede a senha e um código do seu celular.</div></div></div>
      ${ME.require_2fa ? '<p class="small muted">Seu perfil exige esta verificação, por isso ela não pode ser desligada.</p>' : `<label for="c">Código atual do aplicativo, para desligar</label>${code}<button class="btn danger gap" data-ok>Desligar</button>`}<div id="m"></div>`;
    tf.onsubmit = e => { e.preventDefault(); if (!ME.require_2fa) send('/auth/2fa/disable', 'Desligada'); };
    return;
  }
  tf.innerHTML = `<h3>Verificação em duas etapas</h3><p class="muted" style="margin-top:0">Além da senha, o painel pede um código de um aplicativo autenticador (Google Authenticator, Authy, Microsoft Authenticator).</p><button type="button" class="btn ${needs2FA() ? 'primary' : ''}" id="on">Ligar</button><div id="m"></div>`;
  tf.querySelector('#on').onclick = async e => { let r; const err = await busy(e.currentTarget, async () => { r = await api('/auth/2fa/setup', { method: 'POST' }); }); if (err) return msg(tf, '#m', err.message);
    tf.innerHTML = `<h3>Verificação em duas etapas</h3><ol class="points"><li>No aplicativo autenticador, adicione uma conta e aponte a câmera para o código abaixo. Se estiver no celular, <a href="${esc(r.otpauth_url)}">abra direto no aplicativo</a>.</li><li>Digite aqui os 6 números que ele mostrar.</li></ol>
      ${r.qr ? `<img class="qr" src="${esc(r.qr)}" alt="QR code para o aplicativo autenticador">` : ''}<label for="sk">Ou digite a chave no aplicativo</label><div class="copy"><input id="sk" readonly value="${esc(r.secret)}" class="mono"><button type="button" class="btn" data-copy="sk">Copiar</button></div>
      <label for="c">Código de 6 números</label>${code}<button class="btn primary gap" data-ok>Confirmar</button><div id="m"></div>`;
    tf.onsubmit = ev => { ev.preventDefault(); send('/auth/2fa/enable', 'Ligada'); }; reveal(tf); tf.code.focus({ preventScroll: true }); };
}
function accountSessions(el, p, again) {
  const others = p.sessions.filter(s => !s.current).length;
  el.innerHTML = `<div class="card flush"><div class="card-h"><h3>Onde você está conectado</h3>${others ? '<button class="btn small" id="all">Encerrar as outras</button>' : ''}</div><div class="tbl"><table class="fit"><tr class="hd"><th>Aparelho</th><th>IP</th><th>Entrou em</th><th>Último uso</th><th></th></tr>
    ${p.sessions.map(s => `<tr><td title="${esc(s.user_agent)}">${esc(device(s.user_agent))}</td><td data-l="IP" class="mono">${esc(s.ip)}</td><td data-l="Entrou em">${fmtDate(s.created_at)}</td><td data-l="Último uso">${s.current ? 'agora' : ago(s.last_seen)}</td><td class="act">${s.current ? '<span class="tag">esta sessão</span>' : `<button class="btn small" data-end="${esc(s.id)}">Encerrar</button>`}</td></tr>`).join('')}</table></div></div>
    <p class="small muted">Uma sessão sem uso termina sozinha em 12 horas. Se não reconhecer alguma, encerre e troque a senha.</p>`;
  const end = async (b, id) => { const err = await busy(b, () => api('/auth/sessions/' + id, { method: 'DELETE' }), 'Encerrada'); if (err && err.message !== 'auth') toast(err.message, true); again(); };
  el.querySelectorAll('[data-end]').forEach(b => b.onclick = () => end(b, b.dataset.end));
  const all = el.querySelector('#all'); if (all) all.onclick = () => end(all, 'others');
}
function accountActivity(el, p) {
  el.innerHTML = `<div class="card flush tbl">${p.activity.length ? `<table class="fit"><tr class="hd"><th>Quando</th><th>O que fez</th><th>CPE</th><th>Detalhe</th><th>IP</th></tr>
    ${p.activity.map(a => `<tr><td>${fmtDate(a.created_at)}</td><td>${esc(ACTIONS[a.action] || a.action)}${a.status === 'success' ? '' : ' <span class="pill failed">falhou</span>'}</td><td>${a.cpe_id ? cpeLabel(a) : ''}</td><td class="wrap muted">${esc([human(a.new_value), a.error_detail].filter(Boolean).join(' · '))}</td><td class="mono muted">${esc(a.ip)}</td></tr>`).join('')}</table>` : empty('Nenhuma atividade ainda', '')}</div>
    <p class="small muted">Suas 30 ações mais recentes.</p>`;
}

// ---------- Modo Campo (celular do técnico) ----------
function fieldMode() {
  document.title = 'Campo · QuasarACS';
  $app.innerHTML = `<div class="field"><div class="toolbar" style="justify-content:space-between"><span class="brand">${LOGO}</span>
    <span class="who-a"><button type="button" class="link" data-theme-next></button>${can('cpes.view') ? '<a href="/" data-go>Painel</a>' : '<a href="/conta" data-go>Minha conta</a><a href="#" id="lo">Sair</a>'}</span></div>
    <input id="q" type="search" aria-label="Buscar CPE" placeholder="Serial da etiqueta, login PPPoE ou MAC" autocapitalize="off" autocorrect="off"><div id="r" class="gap"></div></div>`;
  themeLabels(); const lo = document.getElementById('lo'); if (lo) lo.onclick = e => { e.preventDefault(); logout(); };
  const q = document.getElementById('q'), R = document.getElementById('r'); let t, turn = 0; q.focus();
  const hint = '<p class="muted small">Digite pelo menos 4 caracteres.</p>'; R.innerHTML = hint;
  const find = async () => { const mine = ++turn, v = q.value.trim(); if (v.length < 4) { R.innerHTML = hint; return; }
    try { const xs = await api('/field/search?q=' + encodeURIComponent(v)); if (mine !== turn) return;
      R.innerHTML = xs.map(c => `<div class="card found"><div class="toolbar" style="justify-content:space-between"><b>${esc(cpeName(c))}</b>${pill(c.status)}</div>
        <div class="mono small muted">${esc(c.serial_number)}</div><div class="big ${c.status === 'critical_signal' ? 'bad' : ''}">${dbm(c.rx_power)}</div><div class="muted small">sinal RX · TX ${dbm(c.tx_power)} · informou ${ago(c.last_inform_at)}</div>
        <div style="margin:8px 0">${esc(c.pppoe_username || 'sem PPPoE')} ${c.subscriber_name ? '· ' + esc(c.subscriber_name) : ''}</div>
        ${can('cpes.sync') ? `<button class="btn block" data-s="${esc(c.id)}" data-at="${esc(c.last_inform_at)}">Sincronizar agora</button>` : ''}<div class="small muted gap" data-m></div></div>`).join('') || empty('Nenhuma CPE encontrada', 'Confira o que digitou e se ela já foi configurada para falar com o ACS.');
      R.querySelectorAll('[data-s]').forEach(b => b.onclick = async () => { const m = b.parentElement.querySelector('[data-m]'); let r;
        const err = await busy(b, async () => { r = await sendTask(b.dataset.s, 'sync'); }, 'Pedido'); m.className = 'small gap ' + (err ? 'err' : 'muted'); m.textContent = err ? err.message : r.message; if (err) return;
        for (let i = 0; i < 100 && m.isConnected; i++) { await wait(3000); // a leitura nova aparece sozinha
          const now = await api('/field/search?q=' + encodeURIComponent(v)).catch(() => null), c = now && now.find(x => x.id === b.dataset.s); if (c && c.last_inform_at !== b.dataset.at && m.isConnected) { await wait(2500); if (m.isConnected) await find(); return; } } });
    } catch (e) { if (mine === turn && e.message !== 'auth') R.innerHTML = `<div class="err">${esc(e.message)}</div>`; } };
  q.oninput = () => { clearTimeout(t); t = setTimeout(find, 350); };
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
  const tabs = [['rede', 'Rede'], ['retencao', 'Retenção'], ['backup', 'Backup'], ['netquasar', 'NetQuasar'], ['atualizacao', 'Atualização']];
  el.innerHTML = `<div class="head" style="margin:0"><h2>Configurações</h2></div><div class="tabs">${tabs.map(t => `<a href="?tab=${t[0]}" data-tab="${t[0]}" class="${tab === t[0] ? 'active' : ''}">${t[1]}</a>`).join('')}</div><div id="st">${bones(5)}</div>`;
  el.querySelectorAll('[data-tab]').forEach(a => a.onclick = e => { e.preventDefault(); history.replaceState(null, '', '?tab=' + a.dataset.tab); pageSettings(el).catch(x => pageError(el, x)); });
  const box = el.querySelector('#st');
  try { await ({ rede: setNetwork, retencao: setRetention, backup: setBackup, netquasar: setNetQuasar, atualizacao: setUpdate }[tab] || setNetwork)(box); if (box.isConnected) reveal(box); } catch (e) { if (box.isConnected) pageError(box, e, () => pageSettings(el)); }
}
const msg = (el, sel, text, ok) => { const m = el.querySelector(sel); m.className = ok ? 'okmsg' : 'err'; m.textContent = text; };

async function setNetwork(el) {
  const s = await api('/settings/system');
  const h = s.https;
  el.innerHTML = `<div class="grid2"><form class="card" id="f"><h3>Redes das CPEs</h3>
      <p class="small muted">Só CPEs destes endereços falam com a porta CWMP, e o ACS só faz Connection Request para dentro delas. Vazio = o padrão do servidor (${esc(s.cpe_networks_env.join(', '))}).</p>
      <label>Redes (CIDR, separadas por vírgula)</label><textarea name="cpe" rows="3" placeholder="${esc(s.cpe_networks_env.join(', '))}">${esc(s.cpe_networks)}</textarea>
      <p class="small muted">Em vigor: <span class="mono">${esc(s.cpe_networks_active.join(', '))}</span></p>
      <h3>IPs que podem abrir o painel</h3>
      <p class="small muted">Vazio = qualquer endereço (a senha e o 2FA continuam valendo). Seu endereço agora: <b class="mono">${esc(s.your_ip)}</b>. A integração com o NetQuasar tem assinatura própria e não passa por esta lista.</p>
      <textarea name="panel" rows="2" placeholder="ex.: 200.200.0.0/24, 10.10.0.5">${esc(s.panel_allowed_ips)}</textarea>
      <button class="btn primary" style="margin-top:12px">Salvar</button><div id="m"></div></form>
    <div class="card"><h3>HTTPS</h3><div class="kv">
      <div>Painel</div><div>${h.panel ? 'HTTPS (domínio configurado pela Central)' : 'HTTP — configure um domínio na Central NQ para ter HTTPS'}</div>
      <div>Porta CWMP</div><div class="mono">${esc(h.cwmp_addr)} (HTTP + Digest)</div>
      <div>CWMP com TLS</div><div>${h.cwmp_tls ? 'ligado em ' + esc(h.cwmp_tls_addr) : 'desligado'}</div>
      <div>Limite simultâneo</div><div>${esc(s.max_sessions)} pedidos na porta CWMP (faixa ${esc(s.tier)}); acima disso a CPE recebe 503 e volta em 30–300 s</div></div>
      <p class="small muted">Domínio e certificado são definidos na instalação pela Central NQ; aqui é só leitura.</p></div></div>`;
  const f = el.querySelector('#f');
  f.onsubmit = async e => { e.preventDefault();
    const err = await busy(f.querySelector('.btn'), () => api('/settings/system', { method: 'PUT', body: { cpe_networks: f.cpe.value, panel_allowed_ips: f.panel.value } }), 'Salvo');
    msg(el, '#m', err ? err.message : 'A porta CWMP aplica em até 30 s.', !err); };
}

async function setRetention(el) {
  const s = await api('/settings/system');
  const [lo, hi] = s.retention_limits;
  const gb = (s.metrics_bytes_per_day / 1e9);
  const row = (k, label, help) => `<label>${label}</label><input name="${k}" type="number" min="${lo}" max="${hi}" value="${s.retention[k]}"><div class="small muted">${help}</div>`;
  el.innerHTML = `<form class="card" id="f" style="max-width:560px"><h3>Quanto tempo guardar (dias, ${lo} a ${hi})</h3>
    ${row('metrics', 'Histórico de métricas (sinal, tráfego, Wi-Fi)', `Estimativa com ${s.cpes} CPEs a cada ${s.inform_interval_s}s: ~${gb < 0.01 ? '<0,01' : gb.toFixed(2).replace('.', ',')} GB por dia de histórico.`)}
    ${row('events', 'Eventos, tarefas e alertas fechados', 'Boots, quedas, mudanças de PPPoE, ações feitas nas CPEs.')}
    ${row('hosts', 'Dispositivos vistos na LAN/Wi-Fi', 'Some da lista quem não aparece há mais que isso.')}
    ${row('audit', 'Auditoria', 'Quem fez o quê no painel.')}
    <p class="small muted">A limpeza roda a cada hora. Aumentar o prazo não traz de volta o que já foi apagado.</p>
    <button class="btn primary">Salvar</button><div id="m"></div></form>`;
  const f = el.querySelector('#f');
  f.onsubmit = async e => { e.preventDefault();
    const retention = Object.fromEntries(['metrics', 'events', 'hosts', 'audit'].map(k => [k, +f[k].value]));
    const err = await busy(f.querySelector('.btn'), () => api('/settings/system', { method: 'PUT', body: { retention } }), 'Salvo'); msg(el, '#m', err ? err.message : '', !err); };
}

async function setBackup(el) {
  const b = await api('/backup');
  const c = b.config || {}, s = b.s3, l = b.s3_last;
  el.innerHTML = `<div class="grid2"><div class="card"><h3>Backup de configuração</h3>
      <p class="small muted">Configurações, regras de alerta, drivers enviados, assinantes cadastrados, perfis e usuários (sem histórico das CPEs).
      ${b.central ? 'Vai cifrado para a Central NQ todo dia e quando a Central pede.' : 'Sem licença da Central NQ: use o arquivo.'}</p>
      <div class="kv"><div>Último envio aceito</div><div>${fmtDate(c.last_ok_at)}</div><div>Última tentativa</div><div>${fmtDate(c.last_try_at)}</div>
      ${c.last_error ? `<div>Erro</div><div class="err">${esc(c.last_error)}</div>` : ''}</div>
      <div class="actions" style="margin-top:12px">${b.central ? '<button class="btn" id="send">Enviar agora para a Central</button>' : ''}
        <button type="button" class="btn" id="dl" data-free>Baixar arquivo</button></div><div id="cm"></div>
      <h3 style="margin-top:22px">Restaurar de um arquivo</h3><p class="small muted">Nada é apagado: o que está no arquivo é criado ou atualizado.</p>
      <input type="file" id="file" accept=".json,application/json">
      <label class="check"><input type="checkbox" id="sec" checked> Restaurar senha do ACS e segredos (S3, NetQuasar)</label>
      <label class="check"><input type="checkbox" id="usr"> Restaurar perfis e usuários (a senha volta a ser a do backup; 2FA precisa ser ligado de novo)</label>
      <button class="btn" id="imp" style="margin-top:8px">Importar</button><div id="im"></div></div>
    <form class="card" id="f"><h3>Banco de dados no S3</h3>
      <p class="small muted">${esc(b.local_db)} Com o envio ligado, cada backup diário também vai para um armazenamento S3 (AWS, Backblaze B2, Cloudflare R2, Wasabi, MinIO) e os mais velhos que o prazo são apagados de lá (os 3 mais novos ficam sempre).</p>
      <label class="check"><input type="checkbox" name="enabled" ${s.enabled ? 'checked' : ''}> Enviar o backup diário para o S3</label>
      <label>Endereço</label><input name="endpoint" value="${esc(s.endpoint)}" placeholder="https://s3.us-east-005.backblazeb2.com">
      <div class="pair"><div><label>Região</label><input name="region" value="${esc(s.region)}" placeholder="us-east-1 (R2: auto)"></div>
        <div><label>Bucket</label><input name="bucket" value="${esc(s.bucket)}"></div></div>
      <div class="pair"><div><label>Pasta (prefixo)</label><input name="prefix" value="${esc(s.prefix)}"></div>
        <div><label>Guardar por (dias)</label><input name="keep_days" type="number" min="1" max="365" value="${esc(s.keep_days)}"></div></div>
      <label>Chave de acesso</label><input name="access_key" value="${esc(s.access_key)}" autocomplete="off">
      <label>Segredo</label><input name="secret" type="password" autocomplete="new-password" placeholder="${s.has_secret ? '•••••• (guardado; preencha só para trocar)' : ''}">
      <label class="check"><input type="checkbox" name="skip_metrics" ${s.skip_metrics ? 'checked' : ''}> Sem o histórico de métricas (backup bem menor; volta só o estado atual)</label>
      <div class="actions" style="margin-top:12px"><button class="btn primary">Salvar</button><button type="button" class="btn" id="test">Testar</button><button type="button" class="btn" id="ls" data-free>Ver backups no S3</button></div>
      <div id="m"></div>
      ${l ? `<p class="small ${l.ok ? 'muted' : 'err'}">Último envio: ${fmtDate(l.at)} — ${l.ok ? `ok, ${esc(l.key)} (${fmtBytes(l.size)})${l.pruned ? ', ' + l.pruned + ' antigos apagados' : ''}` : esc(l.error)}</p>` : ''}
      <div id="list"></div></form></div>`;
  el.querySelector('#dl').onclick = e => downloadBtn(e.currentTarget, () => '/backup/config/export');
  const send = el.querySelector('#send');
  if (send) send.onclick = async () => { const err = await busy(send, () => api('/backup/config/send', { method: 'POST' }), 'Enviado'); if (err) msg(el, '#cm', err.message); else setBackup(el); };
  el.querySelector('#imp').onclick = () => { const fl = el.querySelector('#file').files[0]; if (!fl) return msg(el, '#im', 'Escolha o arquivo.');
    confirmBox('Restaurar deste arquivo?', [fl.name, 'As configurações deste servidor são trocadas pelas do arquivo.', 'As CPEs e o histórico não mudam.'], 'Restaurar', async () => { const r = await api(`/backup/config/import?secrets=${el.querySelector('#sec').checked ? 1 : 0}&users=${el.querySelector('#usr').checked ? 1 : 0}`, { method: 'POST', body: await fl.text() });
      msg(el, '#im', `Restaurado: ${r.settings} configurações, ${r.secrets} segredos, ${r.alert_rules} regras, ${r.drivers} drivers, ${r.subscribers} assinantes, ${r.roles} perfis, ${r.users} usuários.` + (r.skipped.length ? ' Ignorados: ' + r.skipped.join('; ') : ''), true);
    }, true); };
  const f = el.querySelector('#f');
  const body = () => ({ enabled: f.enabled.checked, endpoint: f.endpoint.value, region: f.region.value, bucket: f.bucket.value, prefix: f.prefix.value,
    keep_days: +f.keep_days.value, access_key: f.access_key.value, secret: f.secret.value, skip_metrics: f.skip_metrics.checked });
  f.onsubmit = async e => { e.preventDefault(); const err = await busy(f.querySelector('.primary'), () => api('/backup/s3', { method: 'PUT', body: body() }), 'Salvo'); msg(el, '#m', err ? err.message : '', !err); if (!err) f.secret.value = ''; };
  el.querySelector('#test').onclick = async e => { const err = await busy(e.currentTarget, async () => { await api('/backup/s3', { method: 'PUT', body: body() }); await api('/backup/s3/test', { method: 'POST' }); }, 'Funcionou');
    msg(el, '#m', err ? err.message : 'Gravou, listou e apagou um arquivo de teste no bucket.', !err); };
  el.querySelector('#ls').onclick = async e => { const L = el.querySelector('#list'); let r; const err = await busy(e.currentTarget, async () => { r = await api('/backup/s3/list'); });
    if (err) { L.innerHTML = `<div class="err">${esc(err.message)}</div>`; return; }
      L.innerHTML = r.items.length ? `<table><tr><th>Arquivo</th><th>Tamanho</th><th>Data</th></tr>${r.items.map(o => `<tr><td class="mono small">${esc(o.key)}</td><td>${fmtBytes(o.size)}</td><td>${fmtDate(o.last_modified)}</td></tr>`).join('')}</table>` : '<p class="small muted">Nenhum backup no bucket.</p>'; };
}

async function setNetQuasar(el) {
  const n = await api('/settings/netquasar');
  const s = n.settings;
  const types = Object.keys(ALERTS);
  const base = (n.panel_public_url || location.origin) + n.api_base;
  el.innerHTML = `<div class="grid2"><form class="card" id="f"><h3>Alertas para o NetQuasar</h3>
      <p class="small muted">Cada alerta aberto e fechado vai por webhook (POST JSON assinado com HMAC-SHA256, como o webhook de equipamentos do NetQuasar). A queda em massa leva a lista das CPEs afetadas (PPPoE, serial, IP) para o NetQuasar cruzar com OLT/PON.</p>
      <label>Endereço do webhook no NetQuasar</label><input name="webhook_url" value="${esc(s.webhook_url)}" placeholder="https://netquasar.provedor.com.br/api/…">
      <label>Tipos enviados (nenhum marcado = todos)</label>
      <div>${types.map(t => `<label class="check" style="display:inline-flex;margin:4px 14px 4px 0"><input type="checkbox" name="ev" value="${t}" ${s.events.includes(t) ? 'checked' : ''}> ${esc(ALERTS[t])}</label>`).join('')}</div>
      <label>Endereço do NetQuasar (para links)</label><input name="panel_url" value="${esc(s.panel_url)}" placeholder="https://netquasar.provedor.com.br">
      <label>Endereço público deste painel (para os links da CPE nos alertas)</label><input name="panel_public_url" value="${esc(n.panel_public_url)}" placeholder="${esc(location.origin)}">
      <label>Segredo compartilhado</label><div class="small muted">${s.has_secret ? 'Guardado. Gere um novo só se o NetQuasar for reconfigurado.' : 'Ainda não há: será gerado ao salvar com o webhook.'}</div>
      <label class="check"><input type="checkbox" name="new_secret"> Gerar segredo novo (aparece uma vez)</label>
      <div class="actions" style="margin-top:12px"><button class="btn primary">Salvar</button><button type="button" class="btn" id="test">Enviar teste</button></div>
      <div id="m"></div><div id="sec"></div>
      <p class="small muted">Na fila: ${n.pending} · falhando: ${n.failing}${n.last_error ? ' — ' + esc(n.last_error) : ''}</p></form>
    <div class="card"><h3>Consultas do NetQuasar</h3>
      <p class="small muted">Assinadas com o mesmo segredo: cabeçalhos <span class="mono">X-NetQuasar-Timestamp</span> (Unix) e <span class="mono">X-NetQuasar-Signature</span> = <span class="mono">sha256=</span>HMAC-SHA256(segredo, timestamp + "." + MÉTODO + " " + caminho?consulta + "." + corpo).</p>
      <div class="kv" style="grid-template-columns:90px 1fr;word-break:break-all"><div>CPE</div><div class="mono small">GET ${esc(base)}/cpe?pppoe=… | serial=… | mac=…</div>
        <div>Assinantes</div><div class="mono small">PUT ${esc(base)}/subscribers<br>{"items":[{"pppoe","name","code"}]} (até 5000)</div>
        <div>Abrir CPE</div><div class="mono small">${esc(n.panel_public_url || location.origin)}/abrir?pppoe=…</div></div></div></div>`;
  const f = el.querySelector('#f');
  f.onsubmit = async e => { e.preventDefault();
    const body = { webhook_url: f.webhook_url.value, panel_url: f.panel_url.value, panel_public_url: f.panel_public_url.value,
      events: [...f.querySelectorAll('[name=ev]:checked')].map(x => x.value), new_secret: f.new_secret.checked };
    let r; const err = await busy(f.querySelector('.primary'), async () => { r = await api('/settings/netquasar', { method: 'PUT', body }); }, 'Salvo'); msg(el, '#m', err ? err.message : '', !err); if (err) return;
      if (r.secret) el.querySelector('#sec').innerHTML = `<p class="small">Segredo (copie agora para o NetQuasar; não aparece de novo):</p><div class="copy"><input id="nqs" readonly class="mono" value="${esc(r.secret)}"><button type="button" class="btn" data-copy="nqs">Copiar</button></div>`; };
  el.querySelector('#test').onclick = async e => { let d; const err = await busy(e.currentTarget, async () => { d = await api('/settings/netquasar/test', { method: 'POST' }); if (d.error) throw new Error('O NetQuasar não recebeu: ' + d.error); }, 'Entregue');
    msg(el, '#m', err ? err.message : `Entregue em ${d.ms} ms.`, !err); };
}

// ---------- Configurações → Atualização: versões no GitHub e atualização pelo painel ----------
async function setUpdate(el) {
  const u = await api('/update');
  if (u.run && u.run.running) return updateProgress(el, u);
  const n = u.new[0], bad = !!u.error;
  const state = bad ? ['bad', I.bad, 'Não foi possível verificar', u.error[0].toUpperCase() + u.error.slice(1) + '.'] : n ? ['', I.up, `Versão ${n.version} disponível`, 'Publicada em ' + fmtDate(n.published_at)] : ['good', I.ok, 'O QuasarACS está atualizado', 'Verificado ' + (u.checked_at ? 'em ' + fmtDate(u.checked_at) : 'agora')];
  el.innerHTML = `<div class="grid2"><div><div class="card"><div class="muted small">Versão instalada</div><div class="ver-num">${esc(u.version)}</div><div class="small muted mono">${esc((u.commit || '').slice(0, 7))}</div>
      <div class="ver-state gap"><span class="mark ${state[0]}">${state[1]}</span><div class="ver-text"><b>${esc(state[2])}</b><div class="small muted wrap">${esc(state[3])}</div></div></div>
      <div class="actions gap"><button class="btn" id="chk" data-free>Verificar agora</button>${n && u.can_update ? '<button class="btn primary" id="upd">Atualizar agora</button>' : ''}</div>
      ${n && !u.can_update ? '<p class="small muted">Esta instalação não atualiza pelo painel. Use Atualizar na Central NQ.</p>' : ''}<div id="um"></div></div>
      ${n ? `<div class="card gap"><h3>O que muda</h3><ul class="news">${u.new.map(x => `<li><span class="tag">${esc(x.version)}</span><span class="wrap">${esc(x.title)}</span></li>`).join('')}</ul></div>` : ''}</div>
    <div><form class="card" id="tk"><h3>Repositório ${tip('Cada commit na main do GitHub vira uma versão. O pacote fica pronto alguns minutos depois do push.')}</h3>
      <div class="kv"><div>GitHub</div><div class="mono">${esc(u.repo)}</div><div>Token de acesso</div><div>${u.has_token ? 'gravado (cifrado)' : 'nenhum: consulta pública'}</div></div>
      <label>Token (só se o repositório for privado) ${tip('No GitHub: Settings → Developer settings → Fine-grained tokens, só este repositório, com Contents: read. Ele fica cifrado neste servidor e não aparece de novo.', true)}</label>
      <input name="token" type="password" autocomplete="off" placeholder="${u.has_token ? 'preencha só para trocar' : 'github_pat_…'}">
      <div class="actions gap"><button class="btn" id="tks">Testar e gravar</button>${u.has_token ? '<button type="button" class="btn danger" id="tkr">Remover token</button>' : ''}</div><div id="tm"></div></form>
      ${u.run ? `<div class="card gap"><h3>Última atualização</h3><div class="ver-state"><span class="mark ${u.run.ok ? 'good' : 'bad'}">${u.run.ok ? I.ok : I.bad}</span><div class="ver-text"><b>${u.run.ok ? 'Atualizado para a versão ' + esc(u.run.target) : 'A atualização não foi concluída'}</b>
        <div class="small muted wrap">${esc(u.run.ok ? '' : u.run.error)} ${fmtDate(u.run.started_at)}</div></div></div><details class="gap" ${u.run.ok ? '' : 'open'}><summary>Registro</summary>${updateSteps(u.run)}</details></div>` : ''}</div></div>`;
  const chk = el.querySelector('#chk'), upd = el.querySelector('#upd'), f = el.querySelector('#tk'), tkr = el.querySelector('#tkr');
  chk.onclick = async () => { const err = await busy(chk, async () => { const r = await api('/update/check', { method: 'POST' }); if (r.error) throw new Error(r.error); }, 'Verificado'); if (err) await wait(900); setUpdate(el); };
  if (upd) upd.onclick = () => dialogBox({ title: 'Atualizar o QuasarACS?', small: true, ok: 'Atualizar agora',
    body: `<div class="jump"><div>Instalada<b>${esc(u.version)}</b></div>${I.arrow}<div class="to">Nova<b>${esc(n.version)}</b></div></div>${points(['O banco é copiado antes de trocar a versão.', 'O painel fica alguns segundos fora do ar; as CPEs que chamarem nesse momento tentam de novo sozinhas.', 'As alterações ficam pausadas para todos até terminar.', 'Se a versão nova não subir, a atual volta sozinha.'])}`,
    onOk: async () => { await api('/update/start', { method: 'POST', body: { tag: n.tag } }); checkNotice(); setTimeout(() => setUpdate(el).catch(() => {}), 300); } });
  const token = async (b, v, text) => { const err = await busy(b, () => api('/update/token', { method: 'PUT', body: { token: v } }), text); if (err) msg(el, '#tm', err.message); else setUpdate(el); };
  f.onsubmit = e => { e.preventDefault(); if (!f.token.value.trim()) return msg(el, '#tm', 'Cole o token do GitHub.'); token(el.querySelector('#tks'), f.token.value, 'Gravado'); };
  if (tkr) tkr.onclick = () => confirmBox('Remover o token do GitHub?', ['Se o repositório for privado, este servidor deixa de ver versões novas.', 'Para voltar é preciso colar um token de novo.'], 'Remover', async () => { await api('/update/token', { method: 'PUT', body: { token: '' } }); setUpdate(el); }, true);
}
const updateSteps = run => `<ol class="steps">${run.steps.map(s => `<li class="${esc(s.state)}">${esc(s.title)}${s.lines.length ? `<pre class="mono">${s.lines.slice(-12).map(l => esc(l.text)).join('\n')}</pre>` : ''}</li>`).join('')}</ol>`;
async function updateProgress(el, u) {
  let seen = '';
  while (el.isConnected) {
    if (u) {
      if (!u.run || !u.run.running) { await checkNotice(); if (el.isConnected) { await setUpdate(el); reveal(el); } return; }
      const html = `<div class="card"><div class="ver-state"><span class="spinner"></span><div class="ver-text"><b>Atualizando${u.run.target ? ' para a versão ' + esc(u.run.target) : ''}</b><div class="small muted">Pode deixar esta tela aberta: ela mostra quando terminar.</div></div></div>${updateSteps(u.run)}</div>`;
      if (html !== seen) el.innerHTML = seen = html;
    }
    await wait(1500);
    try { u = await api('/update'); } catch (e) { if (e.message === 'auth') return; u = null; } // reiniciando: tenta de novo
  }
}
