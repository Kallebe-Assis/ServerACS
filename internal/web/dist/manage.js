'use strict';
// Gestão das CPEs: Wi-Fi, PPPoE, firmware, padrão de fábrica e configuração automática. Usa as peças de ui.js e app.js.
const CH = { '2.4': [1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13], '5': [36, 40, 44, 48, 52, 56, 60, 64, 100, 104, 108, 112, 116, 120, 124, 128, 132, 136, 140, 144, 149, 153, 157, 161, 165] };
const manage = (c, body, done) => api(`/cpes/${c.id}/tasks`, { method: 'POST', body }).then(done);
const passField = (id, name, hint, extra = '') => `<div class="copy"><input id="${id}" name="${name}" type="password" autocomplete="new-password" placeholder="${esc(hint)}" ${extra}><button type="button" class="btn" data-peek="${id}" data-free aria-label="Mostrar a senha">Mostrar</button></div>`;

// ---------- Wi-Fi: um bloco por rede; só o que a pessoa mudar é enviado ----------
function wifiDialog(c, done) {
  const nets = c.wifi || [];
  if (!nets.length) return toast('Nenhuma rede lida desta CPE. Clique em Sincronizar agora e tente de novo.', true);
  const block = (w, i) => { const list = CH[w.band] || [...CH['2.4'], ...CH['5']], cur = w.auto_channel ? 0 : w.channel || 0;
    return `<div data-net="${i}"><h3>${esc(w.ssid || 'Rede ' + w.index)} <span class="tag">${esc(w.band ? w.band.replace('.', ',') + ' GHz' : 'banda desconhecida')}</span></h3>
      <label for="wn${i}">Nome da rede</label><input id="wn${i}" data-k="ssid" maxlength="32" required value="${esc(w.ssid || '')}">
      <label for="wp${i}">Senha nova</label>${passField('wp' + i, 'p' + i, 'Em branco: não muda', 'data-k="password" minlength="8" maxlength="63"')}
      <label for="wc${i}">Canal</label><select id="wc${i}" data-k="channel"><option value="0">Automático${w.auto_channel && w.channel ? ` (agora no ${esc(w.channel)})` : ''}</option>${cur && !list.includes(cur) ? `<option>${esc(cur)}</option>` : ''}${list.map(n => `<option>${n}</option>`).join('')}</select>
      <label class="check"><input type="checkbox" data-k="enabled" ${w.enabled ? 'checked' : ''}> Rede ligada</label></div>`; };
  const order = nets.map((w, i) => [w, i]).sort((a, b) => b[0].enabled - a[0].enabled);
  const d = dialogBox({ title: 'Wi-Fi de ' + (c.pppoe_username || c.serial_number), ok: 'Gravar na CPE', body: `<p class="muted" style="margin-top:0">Só o que você mudar é gravado. Os aparelhos ligados na rede caem por alguns segundos e, se o nome ou a senha mudar, precisam conectar de novo.</p><div class="cols nets">${order.map(x => block(...x)).join('')}</div>`,
    onOk: async () => { const networks = [];
      d.querySelectorAll('[data-net]').forEach(x => { const w = nets[+x.dataset.net], g = k => x.querySelector(`[data-k=${k}]`), n = { index: w.index };
        if (g('ssid').value !== (w.ssid || '')) n.ssid = g('ssid').value;
        if (g('password').value) n.password = g('password').value;
        if (+g('channel').value !== (w.auto_channel ? 0 : w.channel || 0)) n.channel = +g('channel').value;
        if (g('enabled').checked !== !!w.enabled) n.enabled = g('enabled').checked;
        if (Object.keys(n).length > 1) networks.push(n); });
      if (!networks.length) throw new Error('Você não mudou nada.');
      await manage(c, { type: 'wifi', networks }, done); } });
  nets.forEach((w, i) => { d.querySelector('#wc' + i).value = String(w.auto_channel ? 0 : w.channel || 0); });
}

// ---------- PPPoE ----------
const pppoeDialog = (c, done) => dialogBox({ title: 'Trocar o login PPPoE', small: true, danger: true, ok: 'Gravar na CPE', body: `<p style="margin:0">A internet do cliente cai e volta com o login novo. <b>Se o login, a senha ou a VLAN estiver errado, a CPE não volta</b> e só dá para corrigir no local.</p>
    <label for="pp-u">Login</label><input id="pp-u" name="u" required maxlength="64" autocomplete="off" value="${esc(c.pppoe_username || '')}"><label for="pp-p">Senha</label>${passField('pp-p', 'p', 'Senha do login', 'maxlength="64"')}
    <label for="pp-v">VLAN (opcional)</label><input id="pp-v" name="v" type="number" min="1" max="4094" placeholder="Em branco: não muda"><p class="small muted" style="margin:12px 0 0">Segure o botão até a barra encher.</p>`,
  onOk: f => manage(c, { type: 'pppoe', pppoe: { username: f.u.value, password: f.p.value, vlan: +f.v.value || 0 } }, done) });

const factoryDialog = (c, done) => confirmBox('Voltar ao padrão de fábrica?', [`${cpeName(c)}, serial ${c.serial_number}.`, 'Apaga tudo o que está configurado nela: PPPoE, Wi-Fi e o endereço deste ACS.', 'O cliente fica sem internet, e a CPE só volta a este painel se alguém configurar o TR-069 de novo ou se a rede entregar o endereço por DHCP.',
  'Se ela conseguir voltar e houver uma configuração automática para o serial, o ACS grava tudo de novo.'], 'Voltar ao padrão', () => manage(c, { type: 'factory_reset' }, done), true);

// ---------- Firmware ----------
const sameModel = (a, b) => ['manufacturer', 'product_class', 'hardware_version'].every(k => String(a[k] || '').toLowerCase() === String(b[k] || '').toLowerCase());
async function firmwareDialog(c, done) {
  let all; try { all = await api('/firmwares'); } catch (e) { return toast(e.message, true); }
  const xs = all.filter(f => f.complete && sameModel(f, c));
  if (!xs.length) return dialogBox({ title: 'Nenhum firmware para este modelo', small: true, ok: 'Ir para Firmware', body: `<p style="margin:0">Envie o arquivo de ${esc(cpeName(c))}, hardware ${esc(c.hardware_version || 'não informado')}, na tela Firmware.</p>`, onOk: async () => { setTimeout(() => go('/firmware')); } });
  dialogBox({ title: 'Atualizar o firmware', small: true, danger: true, ok: 'Atualizar', body: `<div class="kv" style="grid-template-columns:110px 1fr"><div>CPE</div><div>${esc(cpeName(c))}, ${esc(c.serial_number)}</div><div>Versão atual</div><div>${esc(c.software_version || '—')}</div></div>
    <label for="fw-s">Firmware</label><select id="fw-s" name="fw">${xs.map(f => `<option value="${f.id}">${esc(f.version)} · ${esc(f.name)}</option>`).join('')}</select>
    <ul class="points" style="margin-top:12px"><li>O cliente fica sem internet por alguns minutos.</li><li><b>A CPE não pode ser desligada durante a gravação</b>: isso pode inutilizá-la.</li></ul><p class="small muted" style="margin:12px 0 0">Segure o botão até a barra encher.</p>`,
    onOk: f => manage(c, { type: 'firmware', firmware_id: +f.fw.value }, done) });
}

const manageMenu = (c, done) => [can('cpes.wifi.write') && ['Mudar o Wi-Fi', () => wifiDialog(c, done)], can('cpes.pppoe.write') && ['Trocar o login PPPoE', () => pppoeDialog(c, done)], can('firmware.manage') && ['Atualizar o firmware', () => firmwareDialog(c, done)]];

async function pageFirmware(el) {
  const again = () => pageFirmware(el).catch(e => pageError(el, e)), xs = await api('/firmwares');
  el.innerHTML = `<div class="head"><h2>Firmware</h2>${tip('Arquivos que o ACS entrega às CPEs. A atualização é pedida na tela de cada CPE e só aparece para o mesmo fabricante, modelo e versão de hardware.')}<div class="actions"><button class="btn primary" id="new">Enviar arquivo</button></div></div>
    <div class="card flush tbl">${xs.length ? `<table class="fit"><tr class="hd"><th>Arquivo</th><th>Versão</th><th>Modelo</th><th>Hardware</th><th>CPEs</th><th>Tamanho</th><th>Enviado</th><th></th></tr>
    ${xs.map(f => `<tr><td class="wrap">${esc(f.name)}${f.complete ? '' : ' <span class="pill failed">arquivo ausente</span>'}<div class="small muted mono" title="SHA-256: ${esc(f.sha256)}">${esc(f.sha256.slice(0, 16))}…</div></td><td data-l="Versão">${esc(f.version)}</td><td data-l="Modelo">${esc(cpeName(f))}</td><td data-l="Hardware">${esc(f.hardware_version || '—')}</td>
      <td data-l="CPEs">${esc(f.cpes)}</td><td data-l="Tamanho">${fmtBytes(f.size)}</td><td data-l="Enviado">${fmtDate(f.created_at)}<div class="small muted">${esc(f.uploaded_by)}</div></td><td class="act">${dotsBtn(`data-f="${f.id}"`)}</td></tr>`).join('')}</table>` : empty('Nenhum firmware enviado', 'Baixe o arquivo no site do fabricante, para o modelo e a versão de hardware exatos, e envie aqui.')}</div>
    ${xs.some(f => !f.complete) ? '<p class="small muted">Arquivo ausente: os arquivos de firmware não entram nos backups. Apague a linha e envie de novo.</p>' : ''}`;
  el.querySelectorAll('[data-f]').forEach(b => b.onclick = e => { const f = xs.find(x => x.id === +b.dataset.f); openMenu(e, [['Copiar SHA-256', () => copyText(f.sha256).then(() => toast('SHA-256 copiado.'))],
    ['Apagar', () => confirmBox('Apagar este firmware?', [f.name, 'As CPEs que já o usam não mudam.'], 'Apagar', async () => { await api('/firmwares/' + f.id, { method: 'DELETE' }); again(); }, true), 'danger']]); });
  el.querySelector('#new').onclick = async e => {
    const b = e.currentTarget; b.disabled = true; let ms; try { ms = await api('/firmwares/models'); } catch (x) { return toast(x.message, true); } finally { b.disabled = false; }
    if (!ms.length) return toast('O modelo vem das CPEs do painel, e nenhuma informou ainda.', true);
    dialogBox({ title: 'Enviar firmware', small: true, ok: 'Enviar', body: `<label for="ff">Arquivo do fabricante (até 256 MB)</label><input id="ff" name="file" type="file" required><label for="fv">Versão</label><input id="fv" name="version" required maxlength="80" placeholder="Como aparece no site do fabricante">
      <label for="fm">Serve para</label><select id="fm" name="cpe" required><option value="">Escolha o modelo</option>${ms.map(m => `<option value="${esc(m.cpe)}">${esc(cpeName(m))} · ${esc(m.hardware_version || 'hardware não informado')}</option>`).join('')}</select>
      <p class="small muted" style="margin:12px 0 0">O arquivo precisa ser desse modelo e dessa versão de hardware. Se o fabricante entrega um .zip, envie só o arquivo de dentro.</p>`,
      onOk: async f => { const x = f.file.files[0]; if (/\.(zip|rar|7z)$/i.test(x.name)) throw new Error('Este arquivo está compactado. Extraia e envie o de dentro.');
        if (x.size > 256 * 1048576) throw new Error('O arquivo passa de 256 MB.');
        await request('/firmwares?' + new URLSearchParams({ name: x.name, version: f.version.value.trim(), cpe: f.cpe.value }), { method: 'POST', body: x }, 12e5); again(); } }); };
}

// ---------- Configuração automática ----------
async function pageProvisions(el) {
  let r = await api('/provisions'), xs = r.items, timer;
  el.innerHTML = `<div class="head"><h2>Configuração automática</h2>${tip('Cadastre o serial antes de instalar. Quando a CPE chegar nova ou resetada, o ACS grava sozinho o Wi-Fi e o PPPoE.')}<div class="actions"><button class="btn primary" id="new">Cadastrar CPE</button></div></div>
    <div class="toolbar">${searchBox('', 'Serial, login ou rede')}</div><div class="card flush tbl" id="list"></div><p class="small muted" id="more-n" hidden></p>
    <p class="small muted">A CPE precisa chegar até este servidor para receber a configuração: com o endereço do ACS gravado nela ou entregue pela rede. Se o Wi-Fi ou o PPPoE for mudado por este painel, o cadastro acompanha.</p>`;
  const L = el.querySelector('#list'), q = el.querySelector('#q');
  const state = x => { if (x.broken) return '<span class="pill failed">não abre: cadastre de novo</span>'; if (!x.cpe_id) return '<span class="pill">Esperando a CPE chegar</span>'; if (!x.tasks.length) return '<span class="pill">No painel, ainda não aplicada</span>';
    return x.tasks.map(t => `<div><span class="pill ${esc(t.status)}" title="${esc(taskResult(t))}">${esc(TASKS[t.type])}: ${esc(TSTATUS[t.status].toLowerCase())}</span></div>`).join(''); };
  const draw = () => { const w = q.value.trim(), ys = xs, m = el.querySelector('#more-n');
    m.hidden = r.total <= ys.length; m.textContent = `Mostrando ${ys.length} de ${r.total}. Use a busca para achar os outros.`;
    const h = ys.length ? `<table class="fit"><tr class="hd"><th>Serial</th><th>Wi-Fi</th><th>PPPoE</th><th>Situação</th><th>Alterado</th><th></th></tr>${ys.map(x => `<tr><td class="mono">${x.cpe_id ? `<a href="/cpes/${esc(x.cpe_id)}?tab=acoes" data-go>${esc(x.serial)}</a>` : esc(x.serial)}</td>
      <td data-l="Wi-Fi">${esc(x.ssid || '—')}${x.ssid5 && x.ssid5 !== x.ssid ? `<div class="small muted">5 GHz: ${esc(x.ssid5)}</div>` : ''}</td><td data-l="PPPoE">${esc(x.pppoe_username || '—')}${x.vlan ? `<div class="small muted">VLAN ${esc(x.vlan)}</div>` : ''}</td><td data-l="Situação">${state(x)}</td><td data-l="Alterado">${ago(x.updated_at)}</td><td class="act">${dotsBtn(`data-p="${x.id}"`)}</td></tr>`).join('')}</table>`
      : w ? empty('Nada bate com a busca', '') : empty('Nenhuma CPE cadastrada', 'Cadastre pelo serial da etiqueta. Serve também para uma CPE em uso: se ela for resetada, volta com a configuração do cliente.');
    if (L.dataset.h === h) return; L.innerHTML = L.dataset.h = h;
    L.querySelectorAll('[data-p]').forEach(b => b.onclick = e => { const x = xs.find(y => y.id === +b.dataset.p); openMenu(e, [['Editar', () => provisionDialog(x, load)],
      x.cpe_id && ['Aplicar agora', () => confirmBox('Aplicar agora nesta CPE?', [`${cpeName(x)}, serial ${x.serial}.`, x.ssid && 'O Wi-Fi é gravado e os aparelhos caem por alguns segundos.', x.pppoe_username && 'A internet cai e volta com o login do cadastro. Se ele estiver errado, a CPE não volta.'].filter(Boolean), 'Aplicar', async () => { const r = await api(`/provisions/${x.id}/apply`, { method: 'POST' }); go(`/cpes/${r.cpe_id}?tab=acoes`); }, true)],
      ['Apagar', () => confirmBox('Apagar este cadastro?', ['Serial ' + x.serial + '.', 'A CPE continua como está, mas não recebe mais a configuração se for resetada.'], 'Apagar', async () => { await api('/provisions/' + x.id, { method: 'DELETE' }); await load(); }, true), 'danger']]); }); };
  const load = async () => { const v = q.value.trim(), x = await api('/provisions?q=' + encodeURIComponent(v)); if (v !== q.value.trim()) return; r = x; xs = r.items; draw(); };
  q.oninput = () => { clearTimeout(timer); timer = setTimeout(() => load().catch(e => toast(friendly(e), true)), 300); }; draw(); every(el, 10000, load);
  el.querySelector('#new').onclick = () => provisionDialog(null, load);
}
const provisionDialog = (x, done) => dialogBox({ title: x ? 'Configuração de ' + x.serial : 'Cadastrar CPE', ok: 'Salvar', body: `<div class="cols">
    <div><h3>Equipamento</h3><label for="pv-s">Serial</label><input id="pv-s" name="serial" required minlength="4" maxlength="64" autocomplete="off" ${x ? 'disabled' : ''} value="${esc(x ? x.serial : '')}"><p class="small muted">Igual ao que a CPE informa ao ACS. Em muitas marcas é o serial da etiqueta; em outras (como a Mercusys), o MAC sem os dois-pontos.</p>${x ? '<p class="small muted">Salvar não mexe na CPE agora: vale quando ela for resetada, ou use Aplicar agora.</p>' : ''}</div>
    <div><h3>Wi-Fi</h3><label for="pv-w">Nome da rede</label><input id="pv-w" name="ssid" maxlength="32" value="${esc(x ? x.ssid : '')}"><label for="pv-wp">Senha</label>${passField('pv-wp', 'wifi_password', x && x.has_wifi_password ? 'Em branco: mantém a guardada' : 'De 8 a 63 caracteres', 'minlength="8" maxlength="63"')}
      <label for="pv-5">Nome na 5 GHz (opcional)</label><input id="pv-5" name="ssid5" maxlength="32" placeholder="Em branco: o mesmo nome" value="${esc(x ? x.ssid5 : '')}">${x && x.has_wifi_password5 ? `<label for="pv-5p">Senha na 5 GHz</label>${passField('pv-5p', 'wifi_password5', 'Em branco: mantém a guardada', 'minlength="8" maxlength="63"')}` : ''}</div>
    <div><h3>PPPoE</h3><label for="pv-u">Login</label><input id="pv-u" name="pppoe_username" maxlength="64" autocomplete="off" value="${esc(x ? x.pppoe_username : '')}"><label for="pv-p">Senha</label>${passField('pv-p', 'pppoe_password', x && x.has_pppoe_password ? 'Em branco: mantém a guardada' : 'Senha do login', 'maxlength="64"')}
      <label for="pv-v">VLAN (opcional)</label><input id="pv-v" name="vlan" type="number" min="1" max="4094" value="${esc(x && x.vlan || '')}"><p class="small muted">Deixe o PPPoE em branco se a CPE já sai de fábrica ou da OLT com ele.</p></div></div>`,
  onOk: async f => { const b = Object.fromEntries(new FormData(f)); b.vlan = +b.vlan || 0; await api('/provisions' + (x ? '/' + x.id : ''), { method: x ? 'PUT' : 'POST', body: b }); await done(); } });
