'use strict';
// Peças de interface usadas por todas as telas (padrão visual dos produtos Origem). Sem framework, compatível com a CSP.
const esc = s => String(s ?? '').replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
const wait = ms => new Promise(r => setTimeout(r, ms));
const icon = (d, n = 17) => `<svg viewBox="0 0 24 24" width="${n}" height="${n}" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${d}</svg>`;
const I = {
  info: icon('<circle cx="12" cy="12" r="9"/><path d="M12 11v5M12 8h.01"/>', 15), search: icon('<circle cx="11" cy="11" r="7"/><path d="M20 20l-4-4"/>'),
  dots: icon('<path d="M12 5h.01M12 12h.01M12 19h.01" stroke-width="3"/>'), close: icon('<path d="M6 6l12 12M18 6L6 18"/>'),
  ok: icon('<path d="M5 12.5l4.5 4.5L19 7.5"/>', 21), bad: icon('<path d="M12 6v7.5M12 18h.01"/>', 21), up: icon('<path d="M12 19V6M6 11.5l6-6 6 6"/>', 21), arrow: icon('<path d="M5 12h14M13 6l6 6-6 6"/>', 20),
};
const LOGO = '<img src="/logo-64.png" width="32" height="32" alt=""><span class="word">Quasar<b>ACS</b></span>';
// Defeito no próprio painel (não é resposta do servidor): a pessoa vê uma frase útil e o detalhe fica no console.
function friendly(e) {
  if (e instanceof TypeError || e instanceof ReferenceError || e instanceof RangeError || e instanceof SyntaxError || !e || !e.message) { console.error(e); return 'O painel encontrou um erro inesperado nesta tela. Recarregue a página; se continuar, avise quem cuida do sistema.'; }
  return e.message;
}
const tip = (text, left) => `<span class="tip ${left ? 'left' : ''}" tabindex="0" aria-label="${esc(text)}">${I.info}<span role="tooltip">${esc(text)}</span></span>`;

// ---------- Botão vira progresso: mostra o andamento e termina em sucesso ou erro. Devolve o erro (ou null) ----------
async function busy(btn, fn, okText = 'Pronto') {
  if (btn.dataset.busy) return new Error('ocupado');
  const html = btn.innerHTML, w = btn.offsetWidth;
  btn.dataset.busy = '1'; btn.style.minWidth = w + 'px'; btn.classList.add('going');
  let err = null;
  try { await fn(); } catch (e) { err = e; if (friendly(e) !== e.message) err = new Error(friendly(e)); }
  btn.classList.remove('going'); btn.classList.add(err ? 'failed' : 'done'); btn.textContent = err ? 'Não deu certo' : okText;
  setTimeout(() => { btn.innerHTML = html; btn.classList.remove('failed', 'done'); btn.style.minWidth = ''; delete btn.dataset.busy; }, 1500);
  if (!err) await wait(650); // dá tempo de ver o resultado antes de a tela se redesenhar
  return err;
}

// ---------- Segurar para confirmar: só age quando a barra enche; soltar antes cancela ----------
let holding = null;
const release = () => { if (holding) { clearTimeout(holding.t); holding.b.classList.remove('holding'); holding = null; } };
function hold(b) {
  if (holding || b.disabled || b.dataset.busy) return;
  b.classList.add('holding');
  holding = { b, t: setTimeout(() => { release(); b.dispatchEvent(new Event('held')); }, 1200) };
}
const holdBtn = e => e.target.closest && e.target.closest('.btn.hold');
document.addEventListener('pointerdown', e => { const b = holdBtn(e); if (b && e.button === 0) hold(b); });
['pointerup', 'pointercancel', 'blur'].forEach(n => window.addEventListener(n, release));
document.addEventListener('pointerout', e => { if (holding && !holding.b.contains(e.relatedTarget)) release(); });
document.addEventListener('contextmenu', e => { if (holdBtn(e)) e.preventDefault(); });
document.addEventListener('keydown', e => { const b = holdBtn(e); if (b && (e.key === ' ' || e.key === 'Enter')) { e.preventDefault(); if (!e.repeat) hold(b); } });
document.addEventListener('keyup', e => { if (holdBtn(e)) release(); });

// ---------- Janelas. dialogBox devolve o elemento; onOk recebe os campos e, se der erro, a janela continua aberta ----------
function dialogBox({ title, body, ok = 'Salvar', small = false, danger = false, onOk, cancel = 'Cancelar' }) {
  const d = document.createElement('dialog');
  if (small) d.className = 'small-d';
  d.innerHTML = `<form><div class="d-head"><h3 style="margin:0;font-size:1.05rem">${esc(title)}</h3><button type="button" class="icon-btn" data-x aria-label="Fechar">${I.close}</button></div>
    <div class="d-body">${body}</div><div class="d-foot"><div class="err" data-e role="alert"></div><button type="button" class="btn" data-x data-free>${esc(cancel)}</button>
    ${ok ? `<button type="${danger ? 'button' : 'submit'}" class="btn ${danger ? 'hold' : 'primary'}" data-ok>${esc(ok)}</button>` : ''}</div></form>`;
  document.body.append(d);
  const f = d.querySelector('form'), b = d.querySelector('[data-ok]');
  const go = async () => { if (!f.reportValidity()) return; d.querySelector('[data-e]').textContent = '';
    const err = await busy(b, () => onOk(f, d)); if (err) { if (err.message !== 'ocupado') d.querySelector('[data-e]').textContent = err.message; } else d.close(); };
  f.onsubmit = e => { e.preventDefault(); if (b && !danger) go(); };
  if (b && danger) { b.addEventListener('held', go); b.title = 'Segure o botão até a barra encher'; }
  d.querySelectorAll('[data-x]').forEach(x => x.onclick = () => d.close());
  d.addEventListener('close', () => d.remove());
  d.showModal();
  const first = d.querySelector('.d-body input:not([type=checkbox]), .d-body select'); if (first) first.focus();
  return d;
}
const points = xs => `<ul class="points">${xs.map(x => `<li>${esc(x)}</li>`).join('')}</ul>`;
const confirmBox = (title, lines, ok, onOk, danger = false) => dialogBox({ title, body: points(lines) + (danger ? '<p class="small muted" style="margin:12px 0 0">Segure o botão até a barra encher.</p>' : ''), ok, small: true, danger, onOk });

// ---------- Menu que nasce do botão ----------
function openMenu(e, items) {
  e.preventDefault(); e.stopPropagation(); closeMenu();
  const m = document.createElement('div'); m.className = 'menu'; m.setAttribute('role', 'menu');
  items.filter(Boolean).forEach(([label, fn, cls]) => { const b = document.createElement('button'); b.type = 'button'; b.textContent = label; if (cls) b.className = cls; b.setAttribute('role', 'menuitem'); b.onclick = () => { closeMenu(); fn(); }; m.append(b); });
  document.body.append(m);
  const r = e.currentTarget.getBoundingClientRect(), x = e.clientX || r.left + r.width / 2, y = e.clientY || r.bottom;
  const left = x + m.offsetWidth > innerWidth - 8 ? x - m.offsetWidth : x, top = y + m.offsetHeight > innerHeight - 8 ? y - m.offsetHeight : y;
  m.style.left = Math.max(8, left) + 'px'; m.style.top = Math.max(8, top) + 'px'; m.style.transformOrigin = `${x - left}px ${y - top}px`;
  m.firstChild.focus({ focusVisible: false });
}
function closeMenu() { document.querySelectorAll('.menu').forEach(m => m.remove()); }
document.addEventListener('click', closeMenu); window.addEventListener('scroll', closeMenu, true);
document.addEventListener('keydown', e => { if (e.key === 'Escape') closeMenu(); });
const dotsBtn = attrs => `<button type="button" class="icon-btn" data-free aria-label="Ações" ${attrs}>${I.dots}</button>`;

// ---------- Busca que abre pelo ícone ----------
const searchBox = (value, hint) => `<div class="search ${value ? 'open' : ''}"><button type="button" class="btn icon" data-sopen data-free aria-label="Buscar" title="Buscar">${I.search}</button><input id="q" type="search" placeholder="${esc(hint)}" value="${esc(value)}"></div>`;
document.addEventListener('click', e => { const b = e.target.closest('[data-sopen]'); if (!b) return; const s = b.parentElement, i = s.querySelector('input'); if (s.classList.toggle('open', !s.classList.contains('open') || !!i.value)) i.focus(); });
document.addEventListener('focusout', e => { const s = e.target.closest && e.target.closest('.search'); if (s && !e.target.value && !s.contains(e.relatedTarget)) s.classList.remove('open'); });

// ---------- Coração líquido ----------
const HEART = 'M12 20.5S3.5 15.6 3.5 9.3A4.6 4.6 0 0 1 12 6.9a4.6 4.6 0 0 1 8.5 2.4c0 6.3-8.5 11.2-8.5 11.2Z';
let heartN = 0;
const heart = (id, on) => { const c = 'hc' + ++heartN; return `<button type="button" class="heart ${on ? 'on' : ''}" data-heart="${esc(id)}" aria-pressed="${!!on}" aria-label="Favorita" title="Favorita"><svg viewBox="0 0 24 24"><clipPath id="${c}"><path d="${HEART}"/></clipPath>
  <g clip-path="url(#${c})"><g class="wave"><path d="M-24 3q6-4 12 0t12 0 12 0 12 0 12 0V26H-24Z"/></g></g><path class="edge" d="${HEART}"/></svg></button>`; };

// ---------- Carregar e revelar ----------
const bones = n => `<div class="card flush" role="status" aria-label="Carregando">${Array.from({ length: n }, (_, i) => `<div class="bone-row"><span class="bone" style="width:${[34, 46, 28, 40][i % 4]}%"></span><span class="bone" style="width:70px"></span><span class="bone" style="width:70px"></span></div>`).join('')}</div>`;
const skeleton = title => `<div class="head"><h2>${esc(title)}</h2></div>${bones(6)}`;
function reveal(el) { el.classList.remove('reveal'); void el.offsetWidth; el.classList.add('reveal'); setTimeout(() => el.classList.remove('reveal'), 600); }

// Números que sobem até o valor na primeira vez que a tela abre. O valor certo já está no HTML; isto é só o movimento.
function countUp(el) {
  if (matchMedia('(prefers-reduced-motion: reduce)').matches || document.hidden) return;
  el.querySelectorAll('[data-n]').forEach(x => { const n = +x.dataset.n, end = x.textContent; if (!(n > 9)) return; const t0 = performance.now(), ms = 500;
    const step = t => { const k = Math.min(1, (t - t0) / ms); if (!x.isConnected) return; x.textContent = k < 1 ? Math.round(n * (1 - (1 - k) ** 3)).toLocaleString('pt-BR') : end; if (k < 1) requestAnimationFrame(step); };
    requestAnimationFrame(step); setTimeout(() => { x.textContent = end; }, ms + 200); });
}
const empty = (title, text, action = '') => `<div class="empty"><b>${esc(title)}</b>${text ? `<div class="muted">${esc(text)}</div>` : ''}${action}</div>`;

// ---------- Aviso curto no rodapé, para ações pedidas num menu (que some ao clicar) ----------
function toast(text, bad) {
  document.querySelectorAll('.toast').forEach(x => x.remove());
  const t = document.createElement('div'); t.className = 'toast' + (bad ? ' bad' : ''); t.setAttribute('role', bad ? 'alert' : 'status'); t.textContent = text;
  document.body.append(t); t.onclick = () => t.remove(); setTimeout(() => { t.classList.add('bye'); setTimeout(() => t.remove(), 200); }, bad ? 9000 : 6000);
}

// ---------- Atualizar sozinho enquanto a tela está aberta e em uso. ms = 0 desliga ----------
// Para depois de 30 min sem ninguém mexer: tela esquecida aberta não pode manter a sessão viva para sempre.
let touched = Date.now();
['pointerdown', 'pointermove', 'keydown', 'wheel', 'touchstart'].forEach(n => document.addEventListener(n, () => { touched = Date.now(); }, { passive: true, capture: true }));
function every(el, ms, fn) {
  clearInterval(el.timer); if (!ms) return;
  let on = false, bad = 0, good = Date.now();
  const stale = text => { const s = document.getElementById('stale'); if (s && el.isConnected) s.innerHTML = text ? `<div class="banner bad">${esc(text)}</div>` : ''; };
  const t = el.timer = setInterval(async () => {
    if (!el.isConnected) return clearInterval(t);
    if (on || document.hidden || NOTICE.down || Date.now() - touched > 18e5 || document.querySelector('.menu, dialog[open]')) return;
    on = true; try { await fn(); good = Date.now(); if (bad > 1) stale(''); bad = 0; } catch (e) { if (e.message !== 'auth' && ++bad === 2) stale(`Esta tela parou de atualizar às ${new Date(good).toLocaleTimeString('pt-BR', { hour: '2-digit', minute: '2-digit' })}: ${friendly(e)} Ela volta sozinha.`); } on = false;
  }, ms);
}

// ---------- Copiar (também em http na rede local, onde a Clipboard API não existe) ----------
async function copyText(v) {
  try { await navigator.clipboard.writeText(v); return; } catch (_) { /* tenta do outro jeito */ }
  const t = document.createElement('textarea'); t.value = v; t.style.position = 'fixed'; t.style.opacity = '0';
  (document.querySelector('dialog[open]') || document.body).append(t); t.select(); document.execCommand('copy'); t.remove();
}

// ---------- Aviso para todos: atualizando (alterações pausadas) ou sem conexão (só quando o servidor não responde) ----------
const NOTICE = { locked: false, down: false, version: null };
function showNotice(text, { off = false, reload = false } = {}) {
  const n = document.getElementById('notice');
  n.hidden = !text; n.classList.toggle('off', off);
  if (!text) return;
  const t = n.querySelector('[data-text]'); if (t.textContent !== text) t.textContent = text;
  n.querySelector('.spinner').hidden = reload; n.querySelector('[data-reload]').hidden = !reload;
}
async function checkNotice() {
  try {
    const r = await fetch('/api/v1/notice', { cache: 'no-store', signal: AbortSignal.timeout(8000) });
    if (r.status >= 502) throw new Error('fora'); // proxy de pé, painel não
    const a = await r.json(); NOTICE.down = false;
    if (!r.ok || !a.version) return;
    if (NOTICE.version === null) NOTICE.version = a.version;
    NOTICE.locked = a.updating;
    if (a.updating) showNotice('O servidor está sendo atualizado. As alterações ficam pausadas por alguns instantes; as CPEs que chamarem agora tentam de novo sozinhas.');
    else if (a.version !== NOTICE.version) showNotice(`O QuasarACS foi atualizado para a versão ${a.version}.`, { reload: true });
    else showNotice('');
  } catch (_) {
    if (NOTICE.down || NOTICE.locked) showNotice(NOTICE.locked ? 'O painel está reiniciando com a versão nova. Volta em alguns segundos.' : 'Sem conexão com o servidor. Tentando de novo…', { off: !NOTICE.locked });
    NOTICE.down = true; // só avisa na segunda falha seguida
  }
  document.body.classList.toggle('locked', NOTICE.locked);
}
(async () => { for (;;) { if (!document.hidden) await checkNotice(); await wait(NOTICE.locked || NOTICE.down ? 2500 : 12000); } })();
document.addEventListener('visibilitychange', () => { if (!document.hidden) checkNotice(); });
document.addEventListener('click', e => { if (e.target.closest('[data-reload]')) location.reload(); });
