'use strict';
// ---------- Recuperação: roteadores resetados que pedem configuração, e os bloqueados ----------
const RSTATE = { pending: ['Esperando liberação', 'warning'], released: ['Liberado, esperando ele chamar', 'queued'], sent: ['Recebeu o login, esperando voltar', 'running'], done: ['Recuperado', 'done'], failed: ['Não voltou', 'failed'] };
const blockDialog = (serial, done) => dialogBox({ title: serial ? 'Bloquear este roteador?' : 'Bloquear um serial', small: true, ok: 'Bloquear', danger: !!serial,
  body: `${serial ? `<p class="mono" style="margin:0 0 8px">${esc(serial)}</p>` : '<label for="bk-s">Serial</label><input id="bk-s" name="serial" required minlength="4" maxlength="64" autocomplete="off">'}
    ${points(['O ACS derruba a conexão dele em qualquer rede, mesmo com a senha certa.', 'O que estava esperando por ele é cancelado.', 'Ele não recebe mais nada do ACS até alguém desbloquear.', 'Isto não tira o IP nem a internet dele: para isso, bloqueie também no concentrador (BNG).'])}
    <label for="bk-r">Motivo (opcional)</label><input id="bk-r" name="reason" maxlength="200" autocomplete="off">${serial ? '<p class="small muted" style="margin:12px 0 0">Segure o botão até a barra encher.</p>' : ''}`,
  onOk: async f => { await api('/blocks', { method: 'POST', body: { serial: serial || f.serial.value.trim(), reason: f.reason.value } }); await done(); } });
const unblock = (serial, done) => confirmBox('Desbloquear este roteador?', [`Serial ${serial}.`, 'Ele volta a ser atendido. Na rede de recuperação, ainda precisa ser liberado para receber configuração.'], 'Desbloquear',
  async () => { await api('/blocks/' + encodeURIComponent(serial), { method: 'DELETE' }); await done(); });

const releaseDialog = (x, done) => dialogBox({ title: 'Liberar ' + x.serial, ok: 'Liberar e configurar', body: `${x.other_ip || x.twin ? `<div class="banner bad">${recWarn(x)}</div>` : ''}<div class="cols">
    <div><h3>Roteador</h3><div class="kv"><div>Modelo</div><div>${esc(recName(x))}</div><div>Serial</div><div class="mono">${esc(x.serial)}</div><div>IP</div><div class="mono">${esc(x.ip)}</div>${x.subscriber_name ? `<div>Assinante</div><div>${esc(x.subscriber_name)}</div>` : ''}</div>
      <p class="small muted">Confira o serial com o cliente: está na etiqueta do aparelho. A liberação vale 30 minutos, só para este serial neste IP.</p></div>
    <div><h3>PPPoE</h3><label for="rl-u">Login</label><input id="rl-u" name="pppoe_username" required maxlength="64" autocomplete="off" value="${esc(x.pppoe_username)}"><label for="rl-p">Senha</label>${passField('rl-p', 'pppoe_password', x.has_pppoe_password ? 'Em branco: usa a guardada' : 'Senha do login', 'maxlength="64"' + (x.has_pppoe_password ? '' : ' required'))}
      <label for="rl-v">VLAN (opcional)</label><input id="rl-v" name="vlan" type="number" min="1" max="4094" value="${esc(x.vlan || '')}"><p class="small muted">Quase sempre em branco: preencha só se este roteador precisar marcar a VLAN.</p></div>
    <div><h3>Wi-Fi (opcional)</h3><label for="rl-w">Nome da rede</label><input id="rl-w" name="ssid" maxlength="32" autocomplete="off" value="${esc(x.ssid)}"><label for="rl-wp">Senha</label>${passField('rl-wp', 'wifi_password', x.has_wifi_password ? 'Em branco: usa a guardada' : 'De 8 a 63 caracteres', 'minlength="8" maxlength="63"')}
      <label for="rl-5">Nome na 5 GHz (opcional)</label><input id="rl-5" name="ssid5" maxlength="32" autocomplete="off" placeholder="Em branco: o mesmo nome" value="${esc(x.ssid5)}">
      <label class="check"><input type="checkbox" name="keep" checked> Guardar na Configuração automática</label></div></div>`,
  onOk: async f => { const b = Object.fromEntries(new FormData(f)); b.vlan = +b.vlan || 0; b.keep = f.keep.checked; b.ip = x.ip; await api(`/recovery/${x.id}/release`, { method: 'POST', body: b }); await done(); } });
const recName = x => [x.manufacturer, x.product_class].filter(Boolean).join(' ') || 'Modelo não informado';
const recWarn = x => [x.other_ip && `O mesmo serial também chamou do IP ${esc(x.other_ip)}. Pode ser outro aparelho se passando por este.`, x.twin && 'Este serial está informando agora pela rede normal. Pode ser outro aparelho se passando por ele.'].filter(Boolean).join(' ');

// O endereço do ACS nos formatos que os servidores DHCP pedem. TR-069: subopção 1 = URL, na opção 43 ou na 125 (empresa 3561).
const hexOf = xs => xs.map(n => n.toString(16).padStart(2, '0')).join('');
const acsHex = url => { const tlv = [1, url.length, ...[...url].map(c => c.charCodeAt(0))]; return { o43: hexOf(tlv), o125: hexOf([0, 0, 0x0d, 0xe9, tlv.length, ...tlv]) }; };
const BNGS = [
  ['outro', 'Outro (valores padrão)', (u, h) => `Opção 43, hexadecimal:\n${h.o43}\n\nOpção 43, só texto (alguns modelos leem assim):\n${u}\n\nOpção 125, hexadecimal (se o roteador pedir a 125):\n${h.o125}`],
  ['huawei', 'Huawei (NE8000, NE40E, ME60)', (u, h) => `ip pool NOME-DA-FAIXA bas local\n option 43 hex ${h.o43}\n option force-reply 43\n commit`],
  ['mikrotik', 'MikroTik (RouterOS)', (u, h) => `/ip dhcp-server option add name=acs code=43 value=0x${h.o43}\n/ip dhcp-server network set [find address="FAIXA/24"] dhcp-option=acs`],
  ['cisco', 'Cisco (IOS, IOS XE)', (u, h) => `ip dhcp pool NOME-DA-FAIXA\n option 43 hex ${h.o43}`],
  ['juniper', 'Juniper (Junos)', (u, h) => `set access address-assignment pool NOME-DA-FAIXA family inet dhcp-attributes option 43 hex-string ${h.o43}`],
  ['linux', 'Linux (ISC dhcpd)', (u, h) => `subnet FAIXA netmask 255.255.255.0 {\n  option vendor-encapsulated-options ${h.o43.match(/../g).join(':')};\n}`],
];

async function pageRecovery(el) {
  const TABS = [['pedidos', 'Pedidos'], ['bloqueados', 'Bloqueados'], ['rede', 'Rede']];
  let tab = new URLSearchParams(location.search).get('tab'); if (!TABS.some(t => t[0] === tab)) tab = 'pedidos';
  let r = await api('/recovery');
  el.innerHTML = `<div class="head"><h2>Recuperação</h2>${tip('Roteador resetado chega aqui em IP dinâmico, por uma rede só para isto. Ele não recebe nada até você liberar.')}<div class="actions"><button class="btn" id="blk">Bloquear um serial</button></div></div>
    <div class="tabs">${TABS.map(t => `<a href="?tab=${t[0]}" data-tab="${t[0]}">${t[1]}</a>`).join('')}</div><div id="box"></div>`;
  const box = el.querySelector('#box');
  const load = async () => { r = await api('/recovery'); if (tab !== 'rede') draw(); refreshSummary(); };
  const put = h => { if (box.dataset.h === h) return false; box.innerHTML = box.dataset.h = h; return true; };
  const requests = () => {
    const h = `${r.network ? '' : `<div class="banner">A rede de recuperação está desligada: roteador sem a senha do ACS é recusado. <a href="?tab=rede" data-tab2>Ligar</a></div>`}<div class="card flush tbl">${r.items.length ? `<table class="fit"><tr class="hd"><th>Serial</th><th>Modelo</th><th>IP</th><th>Situação</th><th>Última chamada</th><th></th><th></th></tr>
      ${r.items.map((x, i) => { const s = RSTATE[x.state], bad = x.state === 'failed' || x.state === 'pending' ? x.tasks.filter(t => t.status === 'failed' || t.status === 'expired').map(t => `${TASKS[t.type]}: ${taskResult(t)}`) : []; return `<tr>
        <td class="mono">${x.cpe_id ? `<a href="/cpes/${esc(x.cpe_id)}?tab=acoes" data-go>${esc(x.serial)}</a>` : esc(x.serial)}${x.subscriber_name || x.pppoe_username ? `<div class="small muted">${esc(x.subscriber_name || x.pppoe_username)}</div>` : ''}</td>
        <td data-l="Modelo">${esc(recName(x))}</td><td data-l="IP" class="mono">${esc(x.ip)}</td>
        <td data-l="Situação" class="wrap"><span class="pill ${s[1]}">${s[0]}</span>${[recWarn(x), ...bad.map(esc), esc(x.note)].filter(Boolean).map(t => `<div class="small muted">${t}</div>`).join('')}</td>
        <td data-l="Última chamada" title="${esc(fmtDate(x.last_seen_at))}">${ago(x.last_seen_at)}</td>
        <td class="num">${x.state === 'pending' || x.state === 'failed' ? `<button class="btn small primary" data-rel="${i}">Liberar</button>` : ''}</td><td class="act">${dotsBtn(`data-m="${i}"`)}</td></tr>`; }).join('')}</table>`
      : empty('Nenhum roteador pedindo configuração', r.network ? 'Quando um roteador resetado pegar IP na rede de recuperação, aparece aqui.' : '')}</div>
      <p class="small muted">Pedidos sem contato há 7 dias somem da lista.</p>`;
    if (!put(h)) return;
    const link = box.querySelector('[data-tab2]'); if (link) link.onclick = e => { e.preventDefault(); show('rede'); };
    box.querySelectorAll('[data-rel]').forEach(b => b.onclick = () => releaseDialog(r.items[b.dataset.rel], load));
    box.querySelectorAll('[data-m]').forEach(b => b.onclick = e => { const x = r.items[b.dataset.m]; openMenu(e, [
      x.state === 'released' && ['Cancelar a liberação', () => api(`/recovery/${x.id}/cancel`, { method: 'POST' }).then(load, e => toast(e.message, true))],
      ['Copiar serial', () => copyText(x.serial).then(() => toast('Serial copiado.'))],
      ['Bloquear', () => blockDialog(x.serial, load), 'danger']]); });
  };
  const blocks = () => {
    if (!put(`<div class="card flush tbl">${r.blocks.length ? `<table class="fit"><tr class="hd"><th>Serial</th><th>Motivo</th><th>Bloqueado</th><th>Tentativas</th><th>Última tentativa</th><th></th></tr>
      ${r.blocks.map((b, i) => `<tr><td class="mono">${b.cpe_id && can('cpes.view') ? `<a href="/cpes/${esc(b.cpe_id)}" data-go>${esc(b.serial)}</a>` : esc(b.serial)}</td><td data-l="Motivo" class="wrap">${esc(b.reason || '—')}</td>
        <td data-l="Bloqueado" title="${esc(fmtDate(b.created_at))}">${ago(b.created_at)}<div class="small muted">${esc(b.created_by)}</div></td><td data-l="Tentativas" class="num">${esc(b.hits.toLocaleString('pt-BR'))}</td>
        <td data-l="Última tentativa">${b.last_seen_at ? `${ago(b.last_seen_at)}<div class="small muted mono">${esc(b.last_ip || '')}</div>` : '—'}</td><td><button class="btn small" data-un="${i}">Desbloquear</button></td></tr>`).join('')}</table>`
      : empty('Nenhum roteador bloqueado', 'Bloqueie pelo pedido, pelo menu da CPE ou digitando o serial.')}</div>`)) return;
    box.querySelectorAll('[data-un]').forEach(b => b.onclick = () => unblock(r.blocks[b.dataset.un].serial, load));
  };
  const network = () => {
    const ip = /^\d+\.\d+\.\d+\.\d+$/.test(location.hostname) ? location.hostname : (r.acs_url.match(/^https?:\/\/(\d+\.\d+\.\d+\.\d+)/) || [])[1] || '';
    box.dataset.h = ''; box.innerHTML = `<div class="split even"><form class="card" id="nf"><h3>Rede de recuperação</h3><p class="muted" style="margin-top:0">A faixa de IP que o concentrador (BNG) entrega a quem está em IP dinâmico. Serve qualquer marca: o ACS olha só o IP de quem chama. Use faixas só para isto.</p>
        <label for="nw">Faixas (uma por concentrador, separadas por vírgula)</label><input id="nw" name="network" class="mono" placeholder="10.254.0.0/24, 10.254.1.0/24" autocomplete="off" value="${esc(r.network)}" ${can('settings.manage') ? '' : 'disabled'}>
        <p class="small muted">Em branco: desligada. Quem vem destas faixas entra sem a senha do ACS, mas só para pedir: não abre o painel, não baixa arquivo e não recebe nada sem liberação.</p>
        <p class="small muted">Endereço que fica gravado no roteador liberado: ${r.acs_url ? `<span class="mono">${esc(r.acs_url)}</span>` : '<b>falta preencher</b>'}. ${can('settings.manage') ? '<a href="/adocao?tab=ajustes" data-go>Mudar</a>' : ''}</p>
        ${can('settings.manage') ? '<div class="actions gap"><button class="btn primary">Salvar</button><span id="m"></span></div>' : ''}</form>
      <div class="card"><h3>O que pôr no concentrador</h3><p class="muted" style="margin-top:0">O DHCP entrega o endereço do ACS ao roteador resetado, pela opção 43. Nem todo modelo aceita: teste um de cada.</p>
        <label for="o-ip">IP deste servidor na rede dos clientes</label><input id="o-ip" class="mono" inputmode="decimal" autocomplete="off" placeholder="Ex.: 172.16.0.10" value="${esc(ip)}">
        <label for="o-bng">Concentrador</label><select id="o-bng">${BNGS.map(b => `<option value="${b[0]}">${esc(b[1])}</option>`).join('')}</select>
        <label for="o-txt">Texto pronto</label><textarea id="o-txt" rows="9" readonly spellcheck="false"></textarea><div class="actions gap"><button type="button" class="btn" data-copy="o-txt">Copiar</button></div>
        <p class="small muted">Troque o que está em maiúsculas pelos seus nomes. Os comandos mudam entre versões: confira no equipamento antes de gravar. Aqui vai o IP, não o domínio, porque nesta rede o roteador pode não ter DNS.</p>
        <p class="small muted">Em qualquer marca: libere destas faixas só a porta ${esc(r.cwmp_port)} deste servidor, negue todo o resto e não faça NAT no caminho até ele, senão o ACS não reconhece a faixa.</p></div></div>`;
    const i = box.querySelector('#o-ip'), g = box.querySelector('#o-bng'), calc = () => { const v = i.value.trim(), ok = /^(\d{1,3}\.){3}\d{1,3}$/.test(v) && v.split('.').every(n => +n < 256), u = ok ? `http://${v}:${r.cwmp_port}/` : '';
      box.querySelector('#o-txt').value = u ? BNGS.find(b => b[0] === g.value)[2](u, acsHex(u)) : ''; box.querySelector('[data-copy="o-txt"]').disabled = !u; };
    i.oninput = g.onchange = calc; calc();
    const f = box.querySelector('#nf'); f.onsubmit = async e => { e.preventDefault(); const b = f.querySelector('.primary'); if (!b) return;
      const err = await busy(b, async () => { r.network = (await api('/recovery/network', { method: 'PUT', body: { network: f.network.value } })).network; f.network.value = r.network; }, 'Salvo'); msg(box, '#m', err ? err.message : '', !err); };
  };
  const draw = () => tab === 'pedidos' ? requests() : tab === 'bloqueados' ? blocks() : network();
  const show = t => { tab = t; history.replaceState(null, '', '?tab=' + t); el.querySelectorAll('[data-tab]').forEach(a => a.classList.toggle('active', a.dataset.tab === t)); box.dataset.h = ''; draw(); };
  el.querySelectorAll('[data-tab]').forEach(a => a.onclick = e => { e.preventDefault(); show(a.dataset.tab); });
  el.querySelector('#blk').onclick = () => blockDialog('', load);
  show(tab); every(el, 5000, load);
}
