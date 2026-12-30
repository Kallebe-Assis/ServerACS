# QuasarACS

**Servidor ACS TR-069 (CWMP) para provedores de internet.** O QuasarACS conversa com as ONTs, ONUs e roteadores
Wi-Fi dos assinantes pelo protocolo TR-069. Ele recebe os informes periódicos de cada CPE, lê o sinal óptico, o
PPPoE, o Wi-Fi, os dispositivos conectados e a CPU e memória, guarda tudo por 30 dias e deixa o suporte agir na
hora: sincronizar, ping, traceroute, reiniciar, mudar o Wi-Fi, trocar o login PPPoE, atualizar o firmware e
configurar sozinho um equipamento novo.

> **Em uma frase:** o técnico aponta a CPE para o ACS uma vez, e daí em diante o provedor vê o sinal e a saúde
> dessa CPE no painel, com histórico, sem precisar entrar nela nem ligar para o cliente.

É instalado, atualizado e licenciado pela **Central NQ**, no mesmo modelo do NetQuasar (família "VM com Docker").
O produto se chama **QuasarACS**; o repositório é `Kallebe-Assis/ServerACS` e a imagem `ghcr.io/kallebe-assis/serveracs`.

Este README descreve **o sistema inteiro, item por item**: cada tela, o que ela faz, como funciona por trás, como
instalar e como resolver problemas. Ele foi escrito a partir do código da versão **0.3** (dezembro de 2026).
O projeto completo, com todas as decisões (D1 a D33) e as fases seguintes, está em
[`roteiro_server_ACS.md`](roteiro_server_ACS.md).

---

## Índice

1. [O que o QuasarACS faz (e o que ainda não faz)](#1-o-que-o-quasaracs-faz-e-o-que-ainda-não-faz)
2. [Onde ele fica no ecossistema](#2-onde-ele-fica-no-ecossistema)
3. [Primeiros passos: do servidor vazio à primeira CPE](#3-primeiros-passos-do-servidor-vazio-à-primeira-cpe)
4. [Como é usar a interface](#4-como-é-usar-a-interface)
5. [Tela por tela](#5-tela-por-tela)
6. [Como uma CPE conversa com o ACS (sessão CWMP)](#6-como-uma-cpe-conversa-com-o-acs-sessão-cwmp)
7. [O que é coletado e como vira métrica](#7-o-que-é-coletado-e-como-vira-métrica)
8. [O que o ACS grava nas CPEs](#8-o-que-o-acs-grava-nas-cpes)
9. [Ações leves](#9-ações-leves)
10. [Vínculo CPE ↔ assinante](#10-vínculo-cpe--assinante)
11. [Drivers](#11-drivers)
12. [Usuários, perfis e segurança](#12-usuários-perfis-e-segurança)
13. [Licença e Central NQ](#13-licença-e-central-nq)
14. [Arquitetura técnica](#14-arquitetura-técnica)
15. [Banco de dados, fila e retenção](#15-banco-de-dados-fila-e-retenção)
16. [Instalação, atualização e desinstalação](#16-instalação-atualização-e-desinstalação)
17. [Configuração (variáveis de ambiente)](#17-configuração-variáveis-de-ambiente)
18. [Escala: faixas de 500 a 50.000 CPEs](#18-escala-faixas-de-500-a-50000-cpes)
19. [Desenvolvimento e testes](#19-desenvolvimento-e-testes)
20. [Mapa de rotas (interface e API)](#20-mapa-de-rotas-interface-e-api)
21. [Resolução de problemas](#21-resolução-de-problemas)
22. [Situação da versão e próximos passos](#22-situação-da-versão-e-próximos-passos)

---

## 1. O que o QuasarACS faz (e o que ainda não faz)

| Faz na versão 0.3 | Fica para depois |
|---|---|
| Recebe os informes TR-069 de qualquer CPE TR-098 ou TR-181 | Criar conexões na rede normal (o PPPoE do zero só é criado na recuperação) |
| Lê sinal RX/TX, temperatura, PPPoE, IP WAN, Wi-Fi, dispositivos, CPU, memória, tempo ligado | Configurar em massa (presets por modelo ou plano) |
| Guarda **todas** as leituras por 30 dias (sem resumir) e apaga depois | Firmware em lote, com janela de horário e parada automática se algo falhar |
| Marca CPE **online**, **offline** e **sinal crítico**; **alertas** (sinal, degradação, reinícios, queda em massa, temperatura), guarda de disco e aviso dos alertas ao **NetQuasar** por webhook | Status de OLT/PON consultado pelo próprio ACS (o NetQuasar cruza do lado dele) |
| Vincula a CPE ao assinante pelo **login PPPoE** lido dela | Busca do assinante no ERP (HubSoft, IXC) |
| Sincronizar agora, Ping, Traceroute e Reiniciar; sincronizar uma lista de até 500 CPEs | Ping/Reiniciar em massa |
| **Muda a CPE quando alguém pede:** Wi-Fi (nome, senha, canal, liga e desliga), login PPPoE e VLAN, firmware e padrão de fábrica | |
| **Configuração automática** pelo serial: a CPE nova ou resetada recebe o Wi-Fi e o PPPoE sozinha | |
| **Recuperação** de roteador resetado: ele pede numa rede só para isto, uma pessoa libera e o ACS cria o PPPoE; **bloqueio** por serial | |
| Por conta própria grava só o **intervalo de informe** e as **credenciais de Connection Request** | |
| Painel com login, 2FA, perfis, auditoria, Adoção, Modo Campo e **Configurações** (redes, IPs do painel, retenção, backup, NetQuasar) | Restaurar o banco pelo painel (é pela linha de comando) |
| **Backup**: configuração cifrada na Central NQ (diário e quando ela pede) e banco no S3 (B2, R2, AWS, MinIO) com 30 dias | |
| **Atualiza pelo próprio painel**, consultando o GitHub (com ou sem token), ou pela Central; volta sozinho se a versão nova não subir | |
| Licença pela Central NQ, com as métricas do ACS no check-in | Drivers de cada marca (feitos na bancada, com CPE real) |

O ACS **nunca muda a CPE por conta própria** além do intervalo e das credenciais dele: o resto só acontece quando uma
pessoa pede ou cadastra na Configuração automática. Tudo isso vale enquanto a CPE tiver o endereço deste ACS gravado;
se ela perder essa configuração, só volta pela rede de recuperação ([§5.4.3](#543-recuperação-recuperacao--recoverymanage)).

---

## 2. Onde ele fica no ecossistema

| Sistema | Papel |
|---|---|
| **Central NQ** | Cadastra o projeto QuasarACS, vincula ao plano e ao cliente, instala e atualiza pelo SSH, emite a licença e recebe as métricas do ACS a cada 5 minutos |
| **QuasarACS** (este repositório) | Roda numa VM Debian dentro da rede do provedor, fala com as CPEs na porta 7547 e mostra o painel na porta 8090 |
| **NetQuasar** | Monitoramento da rede. A integração (tela da ONU com os dados do ACS, alertas ópticos) é de uma fase seguinte |
| **CPEs** | ONTs, ONUs e roteadores dos assinantes, que abrem a conexão com o ACS |

```
                       ┌───────────── Central NQ ─────────────┐
                       │ instala/atualiza (SSH) · licença      │
                       └───────▲───────────────────┬───────────┘
              check-in 5 min   │                   │ install.sh / update
              (licença +       │                   ▼
               métricas)   ┌───┴──────────── VM Debian (QuasarACS) ───────────────┐
                           │  api (painel 8090) ── worker ── PostgreSQL           │
 CPEs ── 7547 (TR-069) ──► │  cwmp ──────────────► Redis (fila) ──► worker        │
 (rede CGNAT 100.64/10)    └──────────────────────────────────────────────────────┘
```

A VM precisa ter rota para a rede das CPEs (normalmente `100.64.0.0/10` pelo concentrador), porque o ACS também
chama as CPEs (Connection Request) quando alguém pede uma ação.

---

## 3. Primeiros passos: do servidor vazio à primeira CPE

1. **Preparar a VM** e testar a rede (§16.9): Debian 12, 2 vCPU, 4 GB, 40 GB, SSH liberado para a Central.
2. **Cadastrar o projeto** na Central: **Projetos** → **Novo projeto**, repositório `Kallebe-Assis/ServerACS`, token
   vazio (o repositório é público), **Identificar**, conferir com a tabela da §16.10 e **Cadastrar projeto**. Se ele já
   está na lista: menu de ações → **Verificar agora**.
3. **Vincular** o projeto ao plano ou ao cliente, **cadastrar o servidor** (IP, SSH, tipo de máquina, porta `8090`) e
   **Instalar**. O instalador verifica o servidor, instala o Docker se faltar, gera senhas e chaves, sobe os
   containers e espera o painel responder. Se algo falhar, a própria tela diz a causa e o que fazer (§16.11).
4. Abrir `http://<ip-da-vm>:8090`. Aparece o **assistente do primeiro acesso**: criar o administrador. Ao terminar,
   o sistema cria as **credenciais do ACS** (usuário `acs` e uma senha aleatória de 20 caracteres) e abre a tela
   **Adoção**.
5. Na tela **Adoção**, copiar a **URL do ACS**, o **usuário** e a **senha**.
6. Numa CPE de teste, em *TR-069 / ACS / Gerenciamento remoto*: preencher URL, usuário e senha, ligar o informe
   periódico e deixar o Connection Request em branco.
7. Em poucos segundos a CPE aparece em **CPEs**. O ACS coleta tudo, grava o intervalo de informe certo e cria as
   credenciais de Connection Request dela.
8. Depois disso, cada CPE do parque é adotada aos poucos, pelo técnico em campo ou por acesso remoto.

---

## 4. Como é usar a interface

- **Menu lateral** com as telas que o seu perfil pode ver. Embaixo: seu nome (abre **Minha conta**), o
  tema e **Sair**. Trocar de tela só troca o miolo; o menu fica parado.
- **Busca rápida** (`Ctrl K` ou o campo no menu): acha telas e CPEs por serial, login, assinante, MAC, IP ou modelo.
- **Claro, escuro ou automático** (segue o computador). A escolha fica na conta do usuário e vale em qualquer navegador;
  antes de entrar, fica no navegador (`theme.js`, que roda antes de a página aparecer).
- No celular o menu abre pelo botão no topo e cada linha de tabela vira um bloco, sem rolagem para o lado.
- Visual do padrão dos painéis Origem (v1.1.0): tons neutros com uma cor de destaque (o azul da logo); cor de estado só no que
  pede atenção. HTML, CSS e JavaScript ficam dentro do binário (`ui.js` = peças comuns; `app.js` = telas;
  `logo-256.png` e `logo-64.png` = símbolo com fundo transparente). Cores só pelas variáveis do topo do `app.css`.
- **Janelas** ocupam 75% da tela, com os dados em colunas; confirmações são pequenas e dizem o que vai acontecer.
- **Segurar para confirmar** nas ações delicadas (reiniciar CPE, gerar senha nova do ACS, desativar usuário, zerar 2FA,
  apagar CPE ou driver, remover token, restaurar backup): só acontece quando a barra enche; soltar antes cancela.
- O **próprio botão** mostra o andamento e termina em sucesso ou erro, com a explicação ao lado.
- **Menu ⋮** junta as ações de cada linha e da CPE; a busca abre pelo ícone; enquanto carrega, aparece o formato da tela.
- **Atualiza sozinho**: Painel, CPEs, Alertas e a tela da CPE a cada 30 s, Sistema a cada 15 s e Adoção a cada 5 s. Para
  depois de 30 minutos sem ninguém mexer, para uma tela esquecida não manter a sessão aberta.
- Eventos, auditoria e resultados de ações aparecem em português, sem código nem JSON. Se uma tela não carrega, ela diz
  o motivo e tem **Tentar de novo**; se para de se atualizar, avisa desde que horas. Ver [§12.5](#125-tratamento-de-erros).
- **Coração** na lista e na tela da CPE marca favoritas (de cada usuário; filtro *Favoritas*).
- **Aviso no topo, para todos os logados:** enquanto o servidor atualiza, as alterações ficam pausadas e só a leitura
  continua. "Sem conexão" só aparece quando o servidor realmente não responde.
- Telas de entrada: órbitas lentas no fundo, e a logo se inclina ao passar o mouse.
- Quem pede menos movimento no sistema operacional não vê animações.
- **Situação da CPE**: ponto e texto, verde *Online*, cinza *Offline*, vermelho *Sinal crítico*. CPE atendida por
  driver genérico mostra a etiqueta *genérico*.
- Tempos relativos ("há 3 min") nas listas e data completa nos detalhes.
- Se a licença estiver bloqueada, qualquer tela vira **Acesso suspenso**, com o motivo e o botão **Verificar
  novamente**. As CPEs continuam sendo atendidas.
- Sessão de 12 horas renovada enquanto você usa. Sair encerra a sessão no servidor.

---

## 5. Tela por tela

### 5.1 Assistente do primeiro acesso
Só aparece enquanto não existe nenhum usuário. Pede nome, e-mail e senha (mínimo 8 caracteres, repetida). Cria o
**Administrador**, as credenciais do ACS e já entra no painel. Uma segunda tentativa recebe "a configuração inicial
já foi feita".

### 5.2 Entrar
E-mail e senha. Se o usuário tem 2FA ligado, aparece o campo do **código do autenticador**. Limite de 10 tentativas
a cada 10 minutos por IP. Mensagem igual para e-mail inexistente e senha errada. Avisa se o
Caps Lock está ligado e tem **Mostrar** na senha. Se a sessão terminou com o painel aberto, a tela diz isso e, depois de
entrar, volta para onde a pessoa estava.

### 5.3 Painel (`/`)
Números do parque: **CPEs**, **Online** (inclui as de sinal crítico), **Sinal crítico**, **Offline**, **Sem
vínculo**, **Alertas abertos**, **Informes por minuto** e **Na fila** (mensagens esperando o worker). Cada número abre a
lista correspondente. Abaixo, os 8 alertas mais importantes, **Sinal das CPEs online** (bom, atenção,
crítico e sem leitura, pelos limites da Adoção) e **Por fabricante** (10 maiores, sem diferenciar maiúsculas;
clicar filtra a lista). Sem nenhuma CPE ainda, mostra um aviso que leva para **Adoção**.

### 5.4 CPEs (`/cpes`)
Lista paginada (50 por página, mais recentes primeiro). Colunas: situação, serial, fabricante e modelo, login PPPoE,
assinante, sinal RX, IP do último informe, último informe.

- **Busca** (com pausa de 0,3 s): serial, login PPPoE, MAC WAN, IP do informe, IP WAN, fabricante,
  modelo ou nome do assinante. Várias palavras se somam ("mercusys mr30g"); o MAC vale com ou sem separador.
- **Filtro**: Todas, Online, Sinal crítico, Offline, Sem vínculo, Driver genérico.
- **Ordenar**: clicar no título da coluna (cresce, decresce, volta ao padrão).
- Busca, filtro, ordem e página ficam no endereço: dá para salvar o link, e **← CPEs** volta para a mesma lista.
- Clicar na linha abre os detalhes. O **⋮** tem sincronizar, ping, traceroute, copiar serial, vincular, reiniciar e apagar.
- **Baixar planilha**: CSV (separado por ponto e vírgula, abre no Excel) com todas as CPEs da busca, filtro e ordem
  atuais. Fica na auditoria.
- **Sincronizar a lista** (com `cpes.sync`): pede "Sincronizar agora" para todas as CPEs da busca e do filtro atuais,
  até 500 por vez. CPE que já tem uma sincronização esperando não ganha outra. As que têm credenciais de Connection
  Request são chamadas em segundo plano (5 ao mesmo tempo, cerca de 10 por segundo); as outras sincronizam no
  próximo informe.

### 5.4.1 Alertas (`/alertas`)
Abas **Abertos**, **Fechados (30 dias)** e **Regras**, com busca e filtro por tipo. Cada linha: tipo (vermelho = crítico, amarelo =
atenção), título com o valor, CPE (link), assinante, quando abriu, última verificação e **Reconhecer** (com
`alerts.manage`; só registra quem viu, não fecha). O número de alertas abertos aparece no menu e os 8 mais
importantes no Painel.

Um alerta **abre** quando a condição aparece e **fecha sozinho** quando ela some. A verificação roda a cada minuto
no worker (um por vez); a degradação de sinal, a cada 15 minutos.

| Tipo | Regra padrão (editável na aba Regras) | Fecha quando |
|---|---|---|
| Sinal crítico | RX abaixo do *sinal crítico* da Adoção (−27 dBm) ou acima de −8 dBm (saturação) | O sinal volta à faixa com a CPE online |
| Degradação de sinal | Média de RX da última hora ≥ 3 dB abaixo da média da mesma hora 24 h antes | A queda fica abaixo de 2 dB |
| CPE reiniciando | 3 ou mais boots em 60 min | Nenhum boot na janela |
| Queda em massa | 30 ou mais CPEs ficaram offline nos últimos 10 min → **um** alerta com a contagem | Menos da metade do limite continua offline |
| Temperatura alta | Acima de 70 °C | Abaixo de 68 °C com a CPE online |
| Guarda de disco | Disco acima de 85 % (não é editável) | Abaixo de 80 % |

Sinal e temperatura não fecham com a CPE offline (não há leitura nova). Desligar uma regra fecha os alertas dela.

**Guarda de disco:** acima de 85 % de uso, o worker para de gravar o histórico de métricas (o estado atual de cada
CPE continua atualizado), abre o alerta e o painel mostra um aviso vermelho no topo de todas as telas. Abaixo de
80 % volta sozinho.

### 5.4.2 Sem vínculo (`/sem-vinculo`)
CPEs sem login PPPoE e sem vínculo manual (bridge, IPoE, IP fixo), com serial, modelo, IP, situação, primeira vez
vista e último informe. Com `cpes.link`, cada linha tem **Vincular** (login ou código do assinante).

### 5.4.3 Recuperação (`/recuperacao`) — `recovery.manage`
Para o roteador que voltou de fábrica: sem PPPoE, sem o endereço e sem a senha do ACS. O concentrador (BNG) entrega a
quem está em IP dinâmico um IP de uma faixa isolada, com o endereço do ACS na **opção 43** do DHCP. Serve qualquer
concentrador, de qualquer marca ou versão: o ACS reconhece a rede só pelo **IP de quem chama**. O roteador chama e:

1. Aparece em **Pedidos** (e um número no menu). **Não recebe nada**, só o aviso para chamar de novo a cada minuto.
2. Alguém confere o serial da etiqueta com o cliente e clica em **Liberar**: login e senha do PPPoE, Wi-Fi opcional. Se
   o serial está na Configuração automática, os campos vêm prontos (as senhas não aparecem).
3. Na chamada seguinte ele recebe a senha do ACS, o Wi-Fi e, por último, o PPPoE com o endereço definitivo do ACS. Se
   a conexão PPPoE não existe, o ACS a cria e desliga o IP dinâmico.
4. Fica **Recuperado** quando volta pela rede normal conectado com o login novo.

| Aba | Tem |
|---|---|
| **Pedidos** | Situação de cada um, por que falhou e o aviso de **mesmo serial em dois IPs** (pode ser imitação). Menu ⋮: cancelar a liberação, copiar, bloquear |
| **Bloqueados** | Motivo, quem bloqueou, tentativas e a última; **Desbloquear** |
| **Rede** | As faixas, uma por concentrador (vazio = desligada; só `settings.manage` muda), e o texto pronto do DHCP para Huawei, MikroTik, Cisco, Juniper, ISC dhcpd ou outro (opção 43 em hexadecimal ou texto, e opção 125) |

**Requisitos em qualquer concentrador:** faixa só para isto; opção 43 com a subopção 1 (tipo `01`, tamanho, URL com o **IP**
do ACS); liberar da faixa só a porta CWMP deste servidor e negar o resto; rota de volta para a faixa; **sem NAT** até o ACS
(com NAT ele não vê a faixa). O roteador costuma se identificar com `dslforum.org` na opção 60, e dá para usar isso como filtro.

**Huawei NE8000 / NE40E / ME60 (guias V800R023; ainda não testado aqui):**
- Na interface BAS, `authentication-method bind` não convive com os outros métodos, mas `ppp web` é aceito. PPPoE e DHCP podem
  então dividir a interface: `access-type layer2-subscriber default-domain pre-authentication <recuperação> authentication force <clientes>`.
  Quem disca PPPoE segue no domínio dos clientes; quem pede DHCP cai no de pré-autenticação.
- O domínio de recuperação usa autenticação e contabilização `none`, `ip-pool` e `user-group` próprios; o isolamento é por ACL de
  usuário (6000–9999) com `source user-group`, numa política de tráfego global.
- Opção 43 na faixa: `option 43 hex …` e `option force-reply 43` (responde mesmo que o roteador não peça).
- Testar antes numa subinterface nova, com VLAN só de teste.

**Regras da faixa de recuperação** (quem está nela, mesmo que mande a senha certa do ACS):
- Só fala TR-069. Painel, API, saúde, firmware e qualquer outro pedido: a conexão é derrubada sem resposta.
- A liberação vale 30 minutos, para **um serial em um IP**, e é conferida de novo antes de cada gravação.
- Limites por IP: 90 pedidos por minuto e 3 seriais novos por hora; 500 pedidos novos por hora no total.
- Não vira CPE, não entra na fila e não dispara a Configuração automática sozinha.
- Se o banco não responder, ninguém recebe nada.

**Bloqueio por serial:** vale em qualquer rede, mesmo com a senha certa, e corta até uma sessão em andamento (em até
2 s). Cancela o que esperava, apaga as senhas guardadas para isso e impede novas ações. Também está no menu ⋮ da CPE.
**Limites do bloqueio:** ele fecha o ACS, não o IP nem a internet do aparelho (isso é no BNG), e o serial é o que o
aparelho diz ser: um equipamento adulterado pode dizer outro. Por isso a faixa precisa ser isolada na rede, liberando
só a porta CWMP deste servidor, e toda liberação passa por uma pessoa.

### 5.5 Detalhes da CPE (`/cpes/<id>`)
Título com fabricante, modelo, serial e situação, **Sincronizar agora** e o menu **⋮** conforme o perfil: **Ping**,
**Traceroute** (pedem o destino; padrão `8.8.8.8`), **Copiar serial**, **Vincular a um assinante**, **Voltar ao vínculo
automático**, **Mudar o Wi-Fi**, **Trocar o login PPPoE**, **Atualizar o firmware**, **Voltar ao padrão de fábrica** (ver
[§9.1](#91-mudar-a-configuração-da-cpe)), **Reiniciar** (segurar: o cliente fica sem internet de 1 a 3 minutos) e **Apagar do painel** (segurar:
apaga também o histórico; se ela continuar configurada para este ACS, volta como nova no próximo informe).

Depois de pedir uma ação, uma faixa no topo **acompanha até o fim** e mostra o resultado ("4 de 4 respostas · média
12 ms"), e os dados da tela se atualizam. Ela diz se a CPE foi chamada agora ou se a ação roda no próximo informe.
Alertas abertos da CPE também aparecem no topo. Abas:

| Aba | Conteúdo |
|---|---|
| *(sempre visível)* | Sinal RX, temperatura, tempo do PPPoE, tempo ligada, clientes no Wi-Fi e último informe |
| **Geral** | *Conexão:* assinante e origem do vínculo, PPPoE e estado, IP WAN, IPv6, IP do informe, MAC WAN, sinal TX. *Equipamento:* firmware, hardware, modelo de dados, driver, CPU e memória. *Wi-Fi:* cada rede com banda, canal e clientes. *Conversa com o ACS:* último informe, intervalo, credenciais de Connection Request e primeiro informe. *Anotações:* texto livre de até 2000 letras (local, contato, avisos), editado por quem tem `cpes.link` |
| **Histórico** | Gráficos de sinal RX, temperatura, dispositivos ativos e CPU em 24 horas, 7 dias ou 30 dias, com escala, horários e o valor de cada ponto ao passar o mouse ou tocar. Período sem leitura fica em branco |
| **Dispositivos** | Hosts da LAN e do Wi-Fi: ativo, nome, MAC, IP, interface, visto pela última vez |
| **Ações** | Últimas 50 ações: tipo e destino, situação (na fila, rodando, concluída, falhou, venceu), quem pediu, quando e o resultado |
| **Eventos** | Últimos 200 eventos (ver [§15.3](#153-eventos-da-cpe)) |

### 5.6 Adoção (`/adocao`) — perfil com `settings.manage`
Aba **Configurar uma CPE**: à esquerda, o que o técnico digita, com botões **Copiar** e **Mostrar** (senha):

- **URL do ACS**: a configurada ou, se vazia, `http://<endereço do painel>:<porta CWMP>/`.
- **Usuário** e **Senha** do ACS.
- Informe periódico ligado (o ACS ajusta o intervalo) e Connection Request em branco.
- Lembrete da porta e das redes de onde as CPEs podem falar.

À direita, ao vivo (a cada 5 s), para acompanhar enquanto se configura o equipamento:

- **Últimas CPEs a chegar**: as 8 mais novas.
- **Chamadas recusadas** (24 horas, até 20), com o IP e o motivo:

| Motivo | O que fazer |
|---|---|
| Usuário do ACS errado / Senha do ACS errada | Digitar de novo na CPE os dados da tela |
| Chamou sem usuário e senha do ACS | Preencher usuário e senha (aparece no 3.º pedido seguido sem credencial) |
| Endereço fora das redes das CPEs | Incluir a rede em Configurações → Rede, ou corrigir o NAT no caminho |
| A CPE usa autenticação Basic | Ligar *Aceitar Basic* nos Ajustes, se a CPE não tiver Digest |
| A mensagem da CPE não é um XML válido | Outro programa chamou a porta, ou defeito no firmware |

O endereço some das recusas quando consegue informar. Se a CPE não aparece em **nenhuma** das duas listas, a chamada
não chega ao servidor: conferir rota, firewall e porta.

Aba **Ajustes**: URL mostrada aos técnicos, **intervalo de informe** (60 a 86.400 s; o padrão vem da faixa), **sinal
crítico** e **sinal de atenção** em dBm, **aceitar Basic** (só CPE antiga sem Digest) e **gravar credenciais de
Connection Request**. **Gerar nova senha** (segurar) troca a senha do ACS (as CPEs já configuradas precisam da nova).
Mudar o intervalo faz cada CPE receber o valor novo na próxima sessão.

### 5.6.1 Configuração automática (`/automatica`) — `ztp.manage`
Cadastro pelo **serial** (como a CPE o informa; na Mercusys é o MAC sem os dois-pontos): nome e senha do Wi-Fi, nome
diferente na 5 GHz (opcional), login, senha e VLAN do PPPoE. Wi-Fi ou PPPoE podem ficar em branco. A lista mostra a
situação de cada um. No menu **⋮**: editar, **Aplicar agora** (segurar) e apagar.

Quando a CPE chega pela primeira vez, ou volta de fábrica (`0 BOOTSTRAP`), o ACS cria as ações de Wi-Fi e depois de
PPPoE, que rodam na sessão seguinte (até um intervalo de informe). O que já estiver igual não é gravado de novo. Se
alguém mudar o Wi-Fi ou o PPPoE pelo painel, o cadastro acompanha. As senhas ficam cifradas e não voltam para a tela.

### 5.6.2 Firmware (`/firmware`) — `firmware.manage`
Envio do arquivo do fabricante (até 256 MB) para um **fabricante, modelo e versão de hardware** que já existam no
painel. A atualização é pedida na tela de cada CPE, uma por vez, e só oferece arquivos do mesmo modelo e hardware.
Os arquivos ficam no banco, mas **fora dos backups**: depois de restaurar, aparecem como "arquivo ausente".

### 5.7 Drivers (`/drivers`)
Lista os drivers: nome e slug, situação (homologado, comunidade, genérico), modelo de dados, padrões de fabricante e
classe, origem (embutido ou enviado) e quantas CPEs usam cada um. Com `drivers.manage`: **Importar driver ou
pacote** (arquivo JSON), **Exportar** e **Apagar** (só os enviados). Ver [§11](#11-drivers).

### 5.8 Usuários (`/usuarios`) — `users.manage`
Aba **Usuários**: nome, e-mail, perfil, 2FA, situação e último acesso. No **⋮**: **Trocar perfil**, **Nova senha**
(derruba as sessões), **Zerar 2FA** e **Desativar/Ativar** (desativar derruba as sessões). **Novo usuário** no topo.
Ninguém desativa a si mesmo nem troca o próprio perfil.

Aba **Perfis**: o que cada perfil pode, quantos usuários ativos tem e **Editar** (permissões e exigir 2FA). O
Administrador sempre pode tudo.

### 5.9 Auditoria (`/auditoria`) — `audit.view`
Quando, quem, o que fez, CPE, detalhe e IP, de 100 em 100. Abre em *Feito por pessoas*; o filtro mostra também o que o
sistema fez. Busca por pessoa, IP, serial ou ação. Guardada por 30 dias. Ver [§12.4](#124-auditoria).

### 5.9.1 Configurações (`/configuracoes`) — `settings.manage`

Cinco abas: Rede, Retenção, Backup, NetQuasar e Atualização.

**Rede**
- **Redes das CPEs**: lista em CIDR (IP sozinho vira /32). Só esses endereços falam com a porta CWMP, e o ACS só faz
  Connection Request para dentro delas. Vazio = `QACS_CPE_NETWORKS` do `.env`. Vale em até 30 s em todos os
  processos, sem reiniciar. `0.0.0.0/0` é recusado.
- **IPs que podem abrir o painel**: vazio = qualquer um (senha e 2FA continuam valendo). Uma lista que deixaria de
  fora o seu próprio endereço é recusada (para não trancar o painel). O próprio servidor (`127.0.0.1`), o `/health`
  e as rotas do NetQuasar passam sempre. Atrás do Caddy, o endereço vem do `X-Forwarded-For` (`QACS_TRUSTED_PROXIES`).
- **HTTPS**: só leitura (domínio e certificado vêm da instalação pela Central), mais o limite de pedidos
  simultâneos da porta CWMP.

**Retenção**: dias (7 a 90; padrão 30) para histórico de métricas, eventos/tarefas/alertas fechados, dispositivos da
LAN e auditoria. Mostra a estimativa de disco por dia de histórico. A limpeza roda a cada hora.

**Backup**
- *Backup de configuração* (configurações, senha do ACS e segredos, regras de alerta, drivers enviados, assinantes
  cadastrados à mão ou pelo NetQuasar, perfis e usuários; nunca o histórico das CPEs). Com licença da Central, vai
  cifrado para ela todo dia e sempre que ela pede (contrato §12.4.1: `POST /agent/v1/config-backup`, AES-256-GCM
  com chave derivada da licença, `_schema.kind = "quasaracs_configuration"`); o estado do último envio vai em
  `config_backup` no check-in. **Enviar agora**, **Baixar arquivo** e **Importar** (nada é apagado; segredos e
  usuários só se marcados; a lista de IPs do painel não é restaurada, para não trancar ninguém).
- *Banco de dados no S3*: endereço, região, bucket, pasta, chave e segredo, dias para guardar (padrão 30) e
  *Sem o histórico de métricas* (backup bem menor). **Testar** grava, lista e apaga um arquivo pequeno; **Ver
  backups no S3** lista o bucket. O envio acontece junto do backup diário do servidor (`quasaracs backup diario`):
  `pg_dump` no host → `docker compose exec -T api quasaracs backup-upload NOME < arquivo` → apaga do bucket os mais
  velhos que o prazo (os 3 mais novos ficam sempre). Falha no envio não apaga o backup local.

**NetQuasar** — integração nos dois sentidos, com um segredo compartilhado (gerado pelo ACS e mostrado uma vez):
- *ACS → NetQuasar*: cada alerta aberto (`acs.alert.opened`) e fechado (`acs.alert.closed`) vai por `POST` JSON para
  o endereço configurado, no mesmo formato do webhook de equipamentos do NetQuasar: cabeçalhos
  `X-NetQuasar-Event`, `X-NetQuasar-Delivery`, `X-NetQuasar-Timestamp` e
  `X-NetQuasar-Signature: sha256=<hex HMAC-SHA256(segredo, timestamp + "." + corpo)>`. O corpo leva `alert`
  (tipo, gravidade, título, detalhe, abertura/fechamento), `cpe` (serial, PPPoE, assinante, sinal, IP, link para a
  tela da CPE) e, na queda em massa, `cpes` com as CPEs afetadas (até 500) para o NetQuasar cruzar com OLT/PON.
  Dá para escolher os tipos enviados. Falhou: tenta de novo com espera crescente (1 → 64 min); alerta aberto há mais
  de 24 h sem entrega é deixado de lado. **Enviar teste** manda um `acs.ping`.
- *NetQuasar → ACS* (sem sessão; assinatura `X-NetQuasar-Timestamp` + `X-NetQuasar-Signature: sha256=<hex
  HMAC-SHA256(segredo, timestamp + "." + MÉTODO + " " + caminho?consulta + "." + corpo)>`, relógio com até 5 min de
  diferença, 600 pedidos/min por IP):
  - `GET /api/v1/integrations/netquasar/cpe?pppoe=|serial=|mac=` → até 20 CPEs com estado atual;
  - `PUT /api/v1/integrations/netquasar/subscribers` `{"items":[{"pppoe","name","code"}]}` (até 5.000) → cria ou
    atualiza o nome do assinante pelo login PPPoE e liga as CPEs sem vínculo (vínculo manual não é trocado).
- *Link para abrir a CPE*: `https://<painel>/abrir?pppoe=…` (ou `serial=`, `mac=`) abre a CPE direto (ou a lista,
  se houver mais de uma).

**Atualização**
- Versão instalada, versão nova (se houver) e **o que muda** (a primeira linha de cada commit). O painel consulta o
  GitHub 1 minuto depois de subir e a cada 6 horas; **Verificar agora** consulta na hora. Com versão nova, o menu
  *Configurações* mostra um aviso.
- **Atualizar agora**: baixa o pacote e a imagem da Release, confere tamanho e SHA-256, copia o banco, troca os
  containers e espera responder. A tela mostra cada etapa ao vivo. Se a versão nova não subir, a anterior volta sozinha.
- **Token** (só para repositório privado): fine-grained, só este repositório, *Contents: read*. É testado antes de
  gravar, fica cifrado no banco, não aparece de novo e não entra no backup de configuração. Sem token, a consulta é
  pública (limite do GitHub: 60 por hora por IP).
- O repositório é o do `.env` (`QACS_UPDATE_REPO`); não dá para trocar pelo painel, de propósito.

### 5.10 Sistema (`/sistema`)
Versão e commit, se o banco de dados e a fila respondem, última migração do banco, porta CWMP (e se tem HTTPS), faixa de CPEs, informes por minuto, fila e
disco usado. Cartão **Licença**: situação, cliente, plano, último contato com a Central, validade e último erro.
**Verificar agora** (com `settings.manage`) faz um check-in na hora.

### 5.11 Minha conta (`/conta`)
Quatro abas:

- **Meus dados**: mudar o próprio nome, aparência (automática, clara, escura) e o que o seu perfil pode fazer.
- **Segurança**: **Trocar senha** (pede a atual e encerra as outras sessões) e **Verificação em duas etapas**: *Ligar*
  mostra um QR code e a chave para o aplicativo autenticador (Google Authenticator, Authy, Microsoft Authenticator) e
  pede um código para confirmar; *Desligar* pede um código atual e não é possível se o perfil exige 2FA.
- **Sessões**: aparelhos conectados, IP, entrada e último uso, com **Encerrar** em cada um e **Encerrar as outras**.
- **Atividade**: as suas 30 ações mais recentes.

### 5.12 Modo Campo (`/campo`) — `field.use`
Tela para o celular do técnico. Um campo de busca (mínimo 4 caracteres): **serial da etiqueta**, **login PPPoE** ou
**MAC**. Cada resultado mostra modelo, situação, serial, **sinal RX em destaque**, sinal TX, há quanto tempo
informou, PPPoE e assinante, e o botão **Sincronizar agora** (com `cpes.sync`); a leitura nova aparece sozinha. Se nada aparece, a CPE ainda não foi
configurada para falar com o ACS.

---

## 6. Como uma CPE conversa com o ACS (sessão CWMP)

A CPE sempre abre a conexão (HTTP POST na porta 7547). Uma sessão típica:

| # | CPE manda | ACS responde | O que acontece por trás |
|---|---|---|---|
| 1 | `Inform` sem credencial | `401` com desafio Digest | Nonce assinado e válido por 5 min (vale em qualquer nó cwmp) |
| 2 | `Inform` com Digest | `InformResponse` + cookie `QACS_SID` | Publica o informe na fila e monta o **plano da sessão** |
| 3 | POST vazio | `GetParameterValues` | Coleta pelos caminhos do driver |
| 4 | `GetParameterValuesResponse` | `SetParameterValues` (se precisar) | Publica a coleta; decide o que gravar ([§8](#8-o-que-o-acs-grava-nas-cpes)) |
| 5 | `SetParameterValuesResponse` | ações pedidas (`Reboot`, diagnóstico) ou `204` | Resultado das gravações vai para a fila |
| 6 | POST vazio ou resposta | `204 No Content` | Fim da sessão |

Detalhes:

- **Quem pode falar:** só IPs das redes de CPE (`QACS_CPE_NETWORKS`, padrão `100.64.0.0/10`, `10.0.0.0/8`,
  `172.16.0.0/12`, `192.168.0.0/16`) e o próprio servidor. Os outros recebem `403` (e um registro no log, no máximo
  um a cada 10 min por IP).
- **Rede de recuperação:** entra sem senha, com as regras da [§5.4.3](#543-recuperação-recuperacao--recoverymanage). **Serial bloqueado:** conexão derrubada.
- **Autenticação:** Digest MD5 com `qop=auth` (e o formato antigo RFC 2069). Basic só se ligado na Adoção. Antes do
  assistente (sem credenciais) o ACS aceita sem autenticação.
- **Sessão:** guardada no Redis por 2 minutos sem mensagem. CPE que não guarda cookie é reconhecida pelo IP (cada
  CPE tem IP próprio na rede do provedor).
- **Coleta repetida:** se a CPE coletou há menos de 60 s, a sessão não coleta de novo (rajadas de `4 VALUE CHANGE`).
  `0 BOOTSTRAP`, `1 BOOT`, `6 CONNECTION REQUEST`, CPE nova e **Sincronizar agora** sempre coletam.
- **CPE que recusa a coleta em lote:** se o `GetParameterValues` com vários caminhos parciais der erro, o ACS pede um
  caminho por vez e ignora os que ela não tem.
- **Outros pedidos da CPE:** `TransferComplete`, `AutonomousTransferComplete` e `GetRPCMethods` são respondidos.
- **Licença bloqueada não afeta esta porta.** As CPEs nunca ficam em erro por causa da licença.
- **HTTPS opcional** na porta CWMP, servido pelo próprio binário (TLS 1.2 ou mais novo), com
  `QACS_CWMP_TLS_ADDR`, `QACS_CWMP_TLS_CERT` e `QACS_CWMP_TLS_KEY`.

---

## 7. O que é coletado e como vira métrica

O driver diz quais caminhos pedir (`collect`) e onde achar cada valor (`map`). O resultado são **chaves
padronizadas**, iguais para todas as marcas:

| Chave | O que é | Onde aparece |
|---|---|---|
| `rx_power`, `tx_power` | Sinal óptico em dBm | Lista, detalhes, histórico, Modo Campo, situação "sinal crítico" |
| `temperature` | Temperatura do transceptor em °C | Detalhes, histórico |
| `uptime_s` | Tempo ligado | Detalhes, histórico |
| `cpu_pct`, `mem_pct`, `mem_total`, `mem_free` | Recursos (a % de memória é calculada se a CPE só der total e livre) | Detalhes, histórico |
| `pppoe_username`, `pppoe_status`, `pppoe_uptime_s` | PPPoE (prefere a conexão com login preenchido e "Connected") | Detalhes, vínculo com assinante |
| `wan_ip`, `mac_wan` | IP e MAC da WAN (no TR-181 prefere IP público) | Detalhes, busca |
| `wan_rx_bytes`, `wan_tx_bytes` | Contadores de tráfego da WAN | Histórico |
| `software_version`, `hardware_version` | Firmware e hardware | Detalhes |
| `conn_req_url`, `inform_interval` | Endereço de Connection Request e intervalo atual | Ações e gravações |
| hosts | MAC, nome, IP, interface e ativo de cada dispositivo (até 256) | Aba Dispositivos, histórico |
| Wi-Fi | SSID, banda (pela faixa de frequência ou canal), canal, ligada e nº de clientes | Detalhes, histórico (clientes 2,4 e 5 GHz) |

**Conversões de unidade** (`transform`): `auto_dbm`, `dbm`, `dbm_div10`, `dbm_div1000`, `uw_to_dbm` (µW),
`uw01_to_dbm` (0,1 µW), `mw_to_dbm`, `temp_auto`, `percent`, `int`, `string`, `ip`, `mac`, `bool`.

`auto_dbm` é a conversão dos drivers genéricos, para quando a unidade é desconhecida: valor negativo vira dBm,
décimos ou milésimos de dBm pela grandeza; positivo até 10 é dBm; positivo maior é tratado como potência linear
(0,1 µW, depois µW), aceitando só resultados entre −45 e +10 dBm. Zero é "sem leitura" (sem fibra). Os drivers de
cada marca dizem a unidade exata e não dependem dessa adivinhação.

**Situação da CPE**, recalculada a cada coleta:
- **Sinal crítico**: RX abaixo do limite (padrão −27 dBm, ajustável na Adoção). Gera evento ao entrar e ao sair.
- **Offline**: sem informe há mais de 3 intervalos de informe (no mínimo 15 minutos). Verificado a cada minuto.
- **Online**: o resto. Uma CPE offline volta a online no próximo informe.

---

## 8. O que o ACS grava nas CPEs

**Por conta própria, só duas coisas**, e só quando faltam ou estão diferentes (o que uma pessoa pede está na
[§9.1](#91-mudar-a-configuração-da-cpe)):

**1. Intervalo de informe** (`PeriodicInformInterval` + `PeriodicInformEnable=true`). O valor vem da Adoção (padrão
pela faixa: 300 s até 2.000 CPEs, 600 s até 10.000, 900 s acima) com uma variação fixa de **±7% por CPE**
calculada pelo serial, para o parque não informar todo no mesmo segundo. Só grava se o valor atual estiver mais de
15% longe do desejado.

**2. Credenciais de Connection Request.** Usuário `qacs-<serial em minúsculas>` (até 32 caracteres) e senha
aleatória de 24 caracteres, diferente em cada CPE. A senha fica cifrada no banco (AES-256-GCM com a
`QACS_DATA_KEY`) e é usada quando alguém pede uma ação. Pode ser desligado na Adoção.

As duas vão num único `SetParameterValues`. Se a CPE recusar o lote, o ACS tenta cada uma separada e marca como
**recusada** só a que ela não aceitou (não tenta de novo). Um `0 BOOTSTRAP` (CPE resetada) apaga essas marcas e o
ACS grava tudo de novo. Toda gravação vira evento `acs_write` e linha na auditoria.

---

## 9. Ações leves

| Ação | Permissão | O que a CPE recebe | Quando termina |
|---|---|---|---|
| **Sincronizar agora** | `cpes.sync` | Coleta completa | Ao fim da coleta ("Coleta feita", nº de parâmetros) |
| **Ping** | `cpes.diagnostics` | `IPPingDiagnostics`: destino, 4 repetições, 3 s | Quando a CPE avisa `8 DIAGNOSTICS COMPLETE` e o ACS lê o resultado |
| **Traceroute** | `cpes.diagnostics` | `TraceRouteDiagnostics`: destino, 1 tentativa, 5 s, até 30 saltos | Idem |
| **Reiniciar** | `cpes.reboot` | `Reboot` | Quando a CPE aceita (depois vem o evento `reboot_done`) |

Como uma ação chega à CPE:

1. O painel cria a tarefa (vale por 30 minutos) e registra na auditoria. Não deixa criar duas iguais ao mesmo tempo.
2. Se o ACS já tem as credenciais de Connection Request dessa CPE, ele a **chama na hora** (GET no endereço que ela
   informou, com Digest). A CPE abre uma sessão em segundos e a ação roda.
3. Sem credenciais, ou se a CPE não atender, a ação roda no **próximo informe periódico**.
4. Se a CPE recusar as credenciais, o ACS limpa a marca e grava credenciais novas na próxima sessão.
5. Tarefa que não terminou em 30 minutos vira **Venceu** (`cpe_did_not_connect` ou `no_result`).

Por segurança, o Connection Request só é feito para endereços dentro das redes de CPE.

### 9.1 Mudar a configuração da CPE

| Ação | Permissão | O que a CPE recebe | Quando termina |
|---|---|---|---|
| **Mudar o Wi-Fi** | `cpes.wifi.write` | `SetParameterValues` só com o que mudou: nome, senha, canal (ou automático), ligada | Quando a CPE confirma; uma coleta em seguida mostra o resultado |
| **Trocar o login PPPoE** | `cpes.pppoe.write` | Login, senha e, se informada, a VLAN | Quando ela **volta conectada com o login novo** (não basta aceitar) |
| **Atualizar o firmware** | `firmware.manage` | `Download` com o endereço do arquivo neste servidor | Quando ela avisa o fim (`TransferComplete`) ou volta com outra versão |
| **Voltar ao padrão de fábrica** | `cpes.factory_reset` | `FactoryReset` | Quando ela aceita |

- Antes de gravar, o ACS lê da CPE os caminhos e os tipos que **ela** usa, e só grava o que está diferente.
- **PPPoE errado deixa o cliente sem internet e a CPE fora do alcance**: a correção é no local. O ACS avisa antes, e
  não mexe quando há mais de um PPPoE igual ou quando a CPE não mostra a VLAN pedida.
- **Padrão de fábrica** apaga também o endereço do ACS. A CPE só volta pela rede de recuperação ou se alguém o gravar.
- **Na recuperação** o ACS pode criar a conexão (`AddObject`). Se a CPE recusar, ele tenta uma gravação mais simples; se
  ainda recusar, apaga o que criou e explica na tela. Com mais de uma conexão em IP dinâmico, não mexe.
- As senhas ficam cifradas só até a ação terminar. Não aparecem no painel, na auditoria nem nos registros.
- O arquivo de firmware sai pela mesma porta CWMP, num endereço que só vale para aquela ação e enquanto ela roda.
- A recusa da CPE aparece traduzida, com o código TR-069 original e o parâmetro recusado.
- PPPoE sem retorno vence em 30 minutos; firmware, em 60; as ações da configuração automática esperam 24 horas.

---

## 10. Vínculo CPE ↔ assinante

- **Automático pelo PPPoE:** a cada coleta, o login PPPoE lido da CPE vira a chave do assinante (minúsculas, sem
  `@domínio`). O assinante é criado se não existir e a CPE fica vinculada (`pelo PPPoE`). Se o login mudar, sai o
  evento `pppoe_changed`.
- **Manual:** para CPE sem PPPoE (bridge, IPoE), na aba Geral → *Vínculo manual*, com o login ou código do
  assinante. Um vínculo manual **nunca** é trocado sozinho. *Voltar ao automático* desfaz.
- **Sem vínculo:** CPE sem login e sem vínculo manual aparece como *Sem vínculo* (filtro na lista e número no
  Painel).
- Nome e código do assinante vêm, por enquanto, do vínculo manual. A busca no ERP é de uma fase seguinte.

---

## 11. Drivers

Cada driver é um arquivo JSON que traduz os parâmetros de uma família de CPEs. Embutidos no binário:

| Driver | Para |
|---|---|
| `generic-tr098` | Qualquer CPE `InternetGatewayDevice.` (TR-098). Procura também parâmetros de fabricante (`X_*`) pelo nome |
| `generic-tr181` | Qualquer CPE `Device.` (TR-181), com o objeto padrão `Device.Optical` |

**Escolha do driver:** primeiro os enviados pelo provedor, depois os embutidos; dentro de cada grupo, o de maior
prioridade cujos padrões de fabricante (ou OUI), classe, firmware e modelo de dados casam. Sempre sobra um
genérico. Drivers enviados são relidos do banco a cada minuto pelos três papéis.

**Formato:**

```json
{
  "slug": "zte-f670l",                       // minúsculas, números, . _ -  (generic-* é reservado)
  "name": "ZTE F670L",
  "status": "community",                     // homologated | community
  "data_model": "tr098",                     // tr098 | tr181 | "" (qualquer)
  "manufacturer": "^ZTE", "product_class": "F670", "firmware": "",   // regex, sem maiúsculas/minúsculas
  "priority": 10,
  "version": "1",
  "collect": ["InternetGatewayDevice.DeviceInfo.", "InternetGatewayDevice.WANDevice."],   // 1 a 40 caminhos
  "map": {
    "rx_power": {"paths": ["*.X_ZTE-COM_WANPONInterfaceConfig.RXPower"], "transform": "dbm"},
    "pppoe_username": {"paths": ["*.WANPPPConnection.*.Username"], "transform": "string", "prefer_nonempty": true}
  },
  "hosts": {"table": "InternetGatewayDevice.LANDevice.1.Hosts.Host.", "mac": "MACAddress", "hostname": "HostName",
            "ip": "IPAddress", "interface": "InterfaceType", "active": "Active"},
  "wifi":  {"mode": "tr098", "table": "InternetGatewayDevice.LANDevice.1.WLANConfiguration.", "ssid": "SSID",
            "clients": "TotalAssociations", "channel": "Channel", "enabled": "Enable", "standard": "Standard"},
  "write": {"inform_interval": "…PeriodicInformInterval", "inform_enable": "…PeriodicInformEnable",
            "conn_req_user": "…ConnectionRequestUsername", "conn_req_pass": "…ConnectionRequestPassword"},
  "diagnostics": {"ping": "InternetGatewayDevice.IPPingDiagnostics.", "traceroute": "InternetGatewayDevice.TraceRouteDiagnostics."}
}
```

(JSON não aceita comentários: os `//` acima são só explicação. O exemplo é ilustrativo, não um driver testado.)

Regras dos campos `map`: `*` casa qualquer trecho (inclusive pontos); a ordem dos caminhos é a prioridade;
`prefer_nonempty`, `prefer_nonzero`, `prefer` (valor preferido, ex. `"Connected"`) e `public_first` escolhem entre
várias instâncias.

**Importar** aceita um driver (objeto), uma lista `[...]` ou um pacote `{"drivers": [...]}` com até 500 drivers. Um
driver inválido recusa o pacote inteiro e diz qual item. **Exportar** baixa o JSON de qualquer driver.

Os drivers das marcas mais comuns (Mercusys, TP-Link, ZTE, Intelbras, Unee e outras desde 2015) serão escritos e
homologados **com CPEs reais na bancada**: os caminhos de fabricante não foram inventados.

---

## 12. Usuários, perfis e segurança

### 12.1 Perfis prontos

| Permissão | O que libera | Admin | Eng. N2 | Suporte N1 | Técnico | Leitura |
|---|---|:-:|:-:|:-:|:-:|:-:|
| `cpes.view` | Ver CPEs, painel, drivers | ✔ | ✔ | ✔ | ✔ | ✔ |
| `cpes.sync` | Sincronizar agora | ✔ | ✔ | ✔ | ✔ | |
| `cpes.diagnostics` | Ping e traceroute | ✔ | ✔ | ✔ | ✔ | |
| `cpes.reboot` | Reiniciar | ✔ | ✔ | ✔ | | |
| `cpes.link` | Vínculo manual | ✔ | ✔ | ✔ | ✔ | |
| `cpes.secrets.view` | (reservada: ver segredos da CPE) | ✔ | ✔ | | | |
| `cpes.tree` | Valores padronizados da última coleta (API) | ✔ | ✔ | | | |
| `cpes.delete` | Apagar CPE e seu histórico | ✔ | ✔ | | | |
| `cpes.wifi.write` | Mudar o Wi-Fi | ✔ | ✔ | ✔ | | |
| `cpes.pppoe.write` | Trocar o login PPPoE e a VLAN | ✔ | ✔ | | | |
| `cpes.factory_reset` | Voltar ao padrão de fábrica | ✔ | ✔ | | | |
| `firmware.manage` | Enviar firmware e atualizar CPEs | ✔ | ✔ | | | |
| `ztp.manage` | Configuração automática | ✔ | ✔ | | | |
| `recovery.manage` | Liberar e bloquear roteadores na Recuperação | ✔ | ✔ | ✔ | | |
| `drivers.manage` | Importar, exportar e apagar drivers | ✔ | ✔ | | | |
| `alerts.manage` | Reconhecer alertas e editar as regras | ✔ | ✔ | | | |
| `field.use` | Modo Campo | ✔ | ✔ | ✔ | ✔ | |
| `users.manage` | Usuários e perfis | ✔ | | | | |
| `settings.manage` | Adoção, configurações, verificar licença | ✔ | | | | |
| `backups.manage` | (reservada: backups) | ✔ | | | | |
| `audit.view` | Auditoria | ✔ | ✔ | | | |

As permissões de cada perfil são ajustadas em Usuários → Perfis (ou `PUT /api/v1/roles/{id}`), e o perfil pode exigir 2FA.
Quem é de um perfil que exige e ainda não ligou só consegue abrir **Minha conta → Segurança**; o resto do painel e da API
responde `2fa_required` até ligar.
O **Administrador** sempre tem todas (ninguém fica trancado para fora).

### 12.2 Login e sessão
Senhas com bcrypt (custo 12, 8 a 72 caracteres). Sessão em cookie `qacs_session` (`HttpOnly`, `SameSite=Strict`,
`Secure` atrás de HTTPS), guardada como hash no banco, 12 horas deslizantes. 2FA por TOTP (RFC 6238, 6 dígitos,
30 s, aceita a janela anterior e a próxima), segredo cifrado no banco.

### 12.3 Proteções
- Todo pedido que altera algo precisa do cabeçalho `X-QACS: 1` (a interface manda; um site de fora não consegue).
- Cabeçalhos de segurança: `Content-Security-Policy` sem script de fora, `X-Frame-Options: DENY`, `nosniff`.
- A rede de recuperação não abre o painel nem a API, e serial bloqueado não passa da porta CWMP (§5.4.3).
- A interface escapa todo texto vindo da CPE ou do banco antes de mostrar.
- Atrás do Caddy (domínio HTTPS), o IP real vem do `X-Forwarded-For` só se o pedido veio de `QACS_TRUSTED_PROXIES`.
- **Esqueci a senha do administrador:** no servidor, `quasaracs reset-password email@dominio` gera uma senha nova
  (mostrada uma vez), reativa o usuário e derruba as sessões.

### 12.4 Auditoria
Registra login (certo e errado), primeiro administrador, troca de senha, 2FA, criação e alteração de usuários e
perfis, cada ação pedida numa CPE, vínculo manual, exclusão de CPE, importação e exclusão de drivers, mudanças nas
configurações do ACS (sem a senha), pedidos de atualização, troca do token do GitHub, planilhas baixadas, anotações, sessões encerradas e cada gravação feita nas CPEs. Guarda 30 dias.

### 12.5 Tratamento de erros
| Situação | O que o usuário vê |
|---|---|
| Servidor não responde | Faixa no topo na segunda falha seguida; volta sozinha. Pedido que passa de 90 s é interrompido com aviso |
| Banco de dados travado (não responde nem recusa) | Todo pedido desiste em 20 s e explica; não fica carregando para sempre |
| Redis fora | O Painel abre em 2 s, sem os números da fila; a tela Sistema mostra quem parou |
| Banco de dados parado | "O banco de dados não respondeu" (503), nunca a tela de login nem a de configuração inicial. Ao abrir, o painel tenta de novo a cada 10 s |
| Uma gravação falhou | "O banco de dados não confirmou a alteração" (`not_saved`), nunca um "Salvo" falso (`internal/api/errors.go`: `must`, `mustExec`) |
| Defeito no servidor | Mensagem clara (`internal`); o detalhe técnico vai só para o log |
| Defeito na própria tela | Aviso para recarregar; o detalhe fica no console do navegador |
| Tela parou de se atualizar | Faixa com a hora da última atualização; some quando volta |
| Sessão terminou | Aviso na tela de entrada e volta para a mesma tela |
| Endereço errado ou sem permissão | Página própria, dizendo qual permissão falta |
| Arquivo não chegou inteiro | Aviso; o navegador não guarda pela metade |

---

## 13. Licença e Central NQ

- Na inicialização e a cada 5 minutos (1 minuto enquanto falhar), o papel **api** faz o check-in assinado
  (`POST {Central}/agent/v1/check`, HMAC com a chave de licença, que nunca trafega) com `"project":"QuasarACS"`,
  versão, hardware e as **métricas do ACS**: `cpes_total`, `cpes_online`, `cpes_critical`, `cpes_offline`,
  `cpes_unlinked`, `alerts_open`, `disk_guard`, `informs_per_min`, `queue_backlog`, `disk_free_pct` e `tier`. A Central mostra essas métricas no card «Contato
  dos projetos» do servidor.
- A resposta é assinada em Ed25519 pela Central; só vale para esta chave, este projeto e o nonce do pedido.
- Sem contato, vale a última resposta válida (`license-state.json`) por até **72 horas**.
- **Bloqueada:** a API responde `403 license_blocked` (menos saúde, estado da licença e situação do assistente) e a
  interface mostra **Acesso suspenso**. A porta CWMP e o worker **continuam**: as CPEs são atendidas e o histórico
  não se perde.
- A imagem oficial é compilada com `LICENSE_ENFORCE=true`: sem chave, o painel fica bloqueado. Em desenvolvimento
  (sem essa opção e sem chave) a licença fica desligada.
- A Central entrega `NQ_LICENSE_KEY`, `NQ_PUBLIC_KEY` e `NQ_CENTRAL_URL` ao instalador, que grava
  `QACS_LICENSE_KEY`, `QACS_CENTRAL_PUBKEY` e `QACS_CENTRAL_URL` no `.env`.

---

## 14. Arquitetura técnica

Um binário Go (`quasaracs`) com três papéis, cada um num container:

| Papel (`QACS_ROLE`) | Porta | Faz |
|---|---|---|
| `cwmp` | 7547 (e HTTPS opcional) | Atende as CPEs, conduz as sessões, publica tudo na fila. Lê do banco só o necessário para planejar a sessão |
| `api` | 8090 | Painel, API `/api/v1`, licença, Connection Request das ações |
| `worker` | — | Consome a fila e grava no PostgreSQL; manutenção (partições, limpeza, offline, tarefas vencidas) |
| `all` | as duas | Tudo num processo (desenvolvimento e testes) |

Por que a fila: depois de uma queda de energia, milhares de CPEs informam ao mesmo tempo. A porta CWMP só responde e
põe na fila; os workers gravam no ritmo que o banco aguenta. Nada se perde se o banco ficar fora do ar por um
tempo: as mensagens esperam no Redis.

**Pacotes do código:**

| Pasta | Conteúdo |
|---|---|
| `cmd/quasaracs` | Comandos `serve`, `migrate`, `reset-password`, `healthcheck`, `version` |
| `internal/cwmp` | Envelope SOAP (leitura tolerante a prefixos e versões cwmp-1-0 a 1-4), montagem dos RPCs, Digest servidor e cliente |
| `internal/acs` | Porta CWMP: sessão, plano, coleta, gravações, ações, Connection Request |
| `internal/queue` | Redis: stream `qacs:in`, grupo `workers`, sessões, contadores, travas curtas |
| `internal/worker` | Gravação dos informes, coletas e gravações; manutenção |
| `internal/drivers` | Drivers JSON, escolha e extração das métricas |
| `internal/api` | Painel: autenticação, 2FA, CPEs, ações, drivers, usuários, auditoria, sistema |
| `internal/web` | Interface (HTML/JS/CSS embutidos) |
| `internal/license` | Licença da Central |
| `internal/store` | Acesso comum ao banco (configurações, plano da CPE, tarefas, auditoria, drivers enviados) |
| `internal/secret` | Cifra AES-256-GCM e senhas aleatórias |
| `internal/db` | Conexão (espera o banco por até 2 min) e migrações com trava (os três containers sobem juntos) |
| `internal/config` | Leitura das variáveis de ambiente |
| `deploy/` | `docker-compose.yml`, `Caddyfile.tmpl` |
| `scripts/` | `install.sh`, `uninstall.sh`, `quasaracs-cli.sh`, `build-installer.sh` |

**Containers** (`deploy/docker-compose.yml`, projeto Docker `qacs-<pasta>`): `cwmp`, `api`, `worker` (mesma
imagem), `postgres:16-alpine`, `redis:7-alpine` (AOF ligado, senha, sem descarte de chaves) e `caddy:2.8.4-alpine`
só com domínio (perfil `https`). Logs limitados a 10 MB × 3 por container. Todos reiniciam sozinhos.

---

## 15. Banco de dados, fila e retenção

### 15.1 Tabelas

| Tabela | Guarda |
|---|---|
| `settings` | Configurações chave/valor (segredos cifrados em `value_enc`) |
| `roles`, `users`, `sessions` | Perfis, usuários (2FA cifrado), sessões |
| `audit_logs` | Auditoria (30 dias) |
| `device_drivers` | Drivers enviados pelo provedor |
| `subscribers` | Assinantes (chave = login PPPoE base) |
| `cpes` | Estado atual de cada CPE (único por OUI + serial) |
| `cpe_events` | Eventos (30 dias) |
| `cpe_hosts` | Dispositivos conectados (some depois de 30 dias sem ser visto) |
| `cpe_tasks` | Ações pedidas (30 dias); a senha vai cifrada em `secret_enc` e é apagada no fim |
| `provisions` | Configuração automática por serial (cifrada). Vai no backup do banco, não no de configuração da Central |
| `recovery_requests` | Pedidos da rede de recuperação e liberações (somem 7 dias depois da última chamada) |
| `cpe_blocks` | Seriais bloqueados, com motivo e tentativas. Vão também no backup de configuração |
| `firmwares`, `firmware_chunks` | Arquivos de firmware em pedaços de 1 MB (`firmware_chunks` fica fora do backup) |
| `cpe_metrics` | Histórico completo, **uma partição por dia** (30 dias) |
| `alert_rules`, `alerts` | Regras editáveis e ocorrências dos alertas (fechados: 30 dias); `nq_*` = entrega ao NetQuasar |

### 15.2 Retenção e manutenção
- A cada minuto: CPEs sem informe viram offline; tarefas vencidas viram *Venceu*.
- A cada minuto também: alertas, guarda de disco e entrega dos alertas pendentes ao NetQuasar.
- A cada hora (um worker por vez, por trava no banco): cria as partições de hoje até daqui a 2 dias, **apaga as
  partições mais velhas que a retenção** (rápido, sem `DELETE` linha a linha), limpa eventos, auditoria, hosts,
  tarefas e alertas fechados pelos prazos de Configurações → Retenção (padrão 30 dias, de 7 a 90) e sessões vencidas.

### 15.3 Eventos da CPE

| Evento | Quando |
|---|---|
| `first_seen` | Primeiro informe da CPE |
| `bootstrap` | CPE resetada ou reconfigurada (`0 BOOTSTRAP`) |
| `boot` | CPE ligou (`1 BOOT`) |
| `reboot_done` | Voltou de um reinício pedido pelo ACS (`M Reboot`) |
| `online` / `offline` | Voltou a informar / parou de informar |
| `signal_critical` / `signal_normal` | Sinal passou do limite / voltou |
| `pppoe_changed` | Login PPPoE diferente do anterior |
| `acs_write` | Resultado das gravações (intervalo, credenciais, erro da CPE) |

### 15.4 Fila (Redis)
Stream `qacs:in` (teto aproximado de 500 mil mensagens), grupo `workers`. Mensagens `inform`, `collect` e
`settings`, gravadas com "insere ou atualiza". O worker lê a fila num só leitor e reparte as mensagens em
`QACS_WORKERS` pistas pela CPE (OUI + serial): as mensagens de uma mesma sessão são processadas na ordem, e CPEs
diferentes em paralelo. (Sem isso, o teste de carga mostrou ~9% das CPEs novas perdendo as credenciais de Connection
Request: a gravação chegava antes do informe que cria a CPE.) Mensagem não confirmada
por um worker que morreu é retomada depois de 2 minutos. Se o banco cair, o worker para de confirmar e tenta de novo;
se o erro for do dado, descarta e registra no log.

---

## 16. Instalação, atualização e desinstalação

### 16.1 Entrega (GitHub → Central → servidor)
O workflow `.github/workflows/pacote.yml` roda a cada push na `main` (e em tags `v*`):

**Versão:** cada commit na `main` é uma versão. O número é `VERSION` + quantidade de commits (`scripts/version.sh`):
com `VERSION` = `0.3`, o 57º commit é a **0.3.57**. Para mudar o começo do número, edite `VERSION`. A Central mostra
uma numeração própria no cadastro; a versão do ACS é a do painel e a do `/api/health`.

1. **testes**: `go vet` e `go test` com PostgreSQL 16 e Redis.
2. **imagem**: publica `ghcr.io/<dono>/serveracs:<sha7>` e `:latest` (ou `:<versão>` na tag), com
   `LICENSE_ENFORCE=true`.
3. **instalador**: gera `quasaracs-<versão>-installer.tar.gz` e publica na Release `build-<sha7>` (pré-lançamento),
   junto com a imagem (`quasaracs-<versão>-image.tar.gz`, usada na atualização pelo painel), guardando as 10 últimas. A imagem é publicada antes da Release, então quando a Central acha o pacote a imagem já
   existe.

O servidor **não recebe código-fonte**: recebe o instalador (scripts + compose) e baixa a imagem compilada.

O `nq-project.json` diz à Central: pacote da Release (`*installer.tar.gz`), versões por commit, `install.sh` com o
argumento `install` ou `update`, `uninstall.sh`, pasta `/opt/quasaracs`, porta `8090`, imagem
`ghcr.io/kallebe-assis/serveracs`. O token do projeto na Central precisa de `read:packages` (ou um token só do
registro no campo *Imagem Docker privada*).

### 16.2 `install.sh check`
Verifica sem alterar nada e imprime uma linha `::check::` por item. Qualquer falha → sai com **2**.

| Item | ok | aviso | falha |
|---|---|---|---|
| Sistema | Debian ≥ 11, Ubuntu ≥ 20.04 | derivado do Debian | outro |
| Arquitetura | x86_64 | — | outra |
| Virtualização | VM ou física | LXC (precisa Nesting), container/WSL | OpenVZ |
| Memória (pela faixa) | recomendado | entre mínimo e recomendado | abaixo do mínimo |
| Disco livre | ≥ 20 GB | 10 a 20 GB | < 10 GB |
| Init | systemd | outro (backup vai para o cron) | — |
| Portas CWMP e painel | livres ou já desta instalação | — | ocupadas por outro programa |
| Central NQ (`/healthz`) | responde | — | não responde |
| Rede | gateway, internet e DNS funcionando | IPv6 anunciado sem saída (usa só IPv4) | sem gateway, gateway mudo (VLAN/bridge), sem NAT ou DNS parado: diz qual |
| Registro de imagens | responde | não responde (a imagem virá da Release) | — |
| Docker | ≥ 20 ou será instalado | versão antiga, ou get.docker.com sem resposta (usa o do Debian/Ubuntu) | — |
| Instalação existente | banco, senhas e chaves serão mantidos | — | — |

### 16.3 `install.sh install` (também reinstala)
Verificação → Docker (instala pelo get.docker.com se faltar) → trava contra projeto Docker de mesmo nome de outra
pasta → `.env` → cópia do compose e do comando `quasaracs` → `docker login` com o token, `pull`, `logout` → backup do
banco se for reinstalação → `up -d` → espera o painel responder (até 3 min; se falhar, mostra as 30 últimas linhas
com senhas mascaradas) → timer de backup diário e serviço de atualização pelo painel. A espera confere painel, porta
CWMP e worker, e desiste antes se um container estiver caindo em ciclo. Se o registro recusar o token, tenta sem login
(a imagem é pública).

**O `.env`** (permissão 600): gerados **uma única vez** `POSTGRES_PASSWORD`, `REDIS_PASSWORD`,
`QACS_SESSION_SECRET` e `QACS_DATA_KEY` (**nunca troque a `QACS_DATA_KEY`**: ela cifra as senhas gravadas nas
CPEs). Reescritos a cada vez: imagem, versão, portas, faixa, workers, memória do PostgreSQL, licença e domínio.

### 16.4 `install.sh update`
Backup do banco (`pg_dump`, conferido, mantém 10; **sem backup não atualiza**) → guarda a imagem e o compose em uso →
baixa só `cwmp`, `api` e `worker` → troca os containers → espera responder. **Se não subir:** volta a imagem e o
compose anteriores; se ainda assim não responder (banco já migrado), restaura o backup e sobe de novo. Termina com
código 1 e "a atualização falhou e o sistema voltou para X".

### 16.4.1 Atualização pedida no painel
O painel roda num container **sem acesso ao Docker**. Ele só grava um pedido (a tag e, se houver, o token) em
`atualizacao/pedido`. No servidor, `quasaracs-update.path` (systemd; sem systemd, cron de 1 minuto) percebe e chama
`quasaracs painel-atualizar`, que confere o formato, baixa do repositório fixado no `.env` e roda o mesmo
`install.sh update` do pacote novo. O andamento fica em `atualizacao/estado`, que o container só lê; as atualizações
feitas pela Central também aparecem ali.

### 16.5 Outras ações e arquivos
- `status` (versão, containers, saúde), `restart`, `diagnose` (só mostra a causa e o que fazer) e `repair` (§16.11).
- Trava contra duas execuções ao mesmo tempo (`/run/lock/qacs-<pasta>.lock`, espera até 10 min).
- Log de cada execução em `/var/log/quasaracs/<ação>-<data>.log` (guarda 30).
- Recusa pastas perigosas (`/`, `/opt`, `/usr`, `/var/lib/docker`…).
- **HTTPS do painel:** com `QACS_DOMAIN` e `QACS_ACME_EMAIL`, o instalador gera o `Caddyfile` e liga o Caddy (portas
  80 e 443, Let's Encrypt). A porta CWMP não passa pelo Caddy.

| No servidor | Conteúdo |
|---|---|
| `/opt/quasaracs/docker-compose.yml` | Compose (substituído a cada atualização) |
| `/opt/quasaracs/.env` | Senhas, chaves, licença, imagem, versão (600) |
| `/opt/quasaracs/backups/` | Backups do banco (`.dump`) |
| `/opt/quasaracs/atualizacao/` | Pedido e andamento da atualização pelo painel |
| `/opt/quasaracs/Caddyfile` | Só com domínio |
| `/opt/quasaracs/instalador/` | Cópia do instalador: diagnosticar, reparar e desinstalar funcionam sem a Central |
| `/var/backups/quasaracs/` | Cópia do `.env` que funcionou por último e o que foi guardado antes de "apagar tudo" (600) |
| `/usr/local/bin/quasaracs` | Comando de manutenção |
| `quasaracs-ao-ligar.service` | Ao ligar o servidor, repara uma atualização que tenha sido interrompida |
| `quasaracs-backup.timer` | Backup diário às 02:40 (+ até 30 min aleatórios), guarda 7 diários |

### 16.6 Comando de manutenção

```
quasaracs status                 versão, faixa, containers e saúde
quasaracs logs [serviço]         segue o log (padrão: api; também cwmp, worker, postgres, redis)
quasaracs diagnostico            mostra o que está errado, a causa e o que fazer (não altera nada)
quasaracs reparar                recupera o que faltar e sobe de novo, com os dados mantidos
quasaracs restart
quasaracs backup                 backup manual do banco (e envio ao S3, se ligado em Configurações → Backup)
quasaracs backup-upload ARQUIVO  envia um backup já feito para o S3
quasaracs backups                lista os backups
quasaracs restaurar ARQUIVO      volta o banco para um backup (guarda o atual antes; se falhar, nada muda)
quasaracs reset-password EMAIL   nova senha para um usuário
quasaracs version
quasaracs desinstalar [--apagar-tudo] [--sem-copia]
```

### 16.7 Desinstalar
`uninstall.sh` **mantém os dados por padrão**: para e remove os containers e deixa os volumes (banco, Redis) e a
pasta com `.env` e backups. **Instalar** de novo volta como estava. `quasaracs desinstalar --apagar-tudo` remove também
volumes, pasta, imagens, comando e serviços, mas antes guarda o banco e as chaves em
`/var/backups/quasaracs/removido-<data>/`; se não conseguir guardar, não apaga nada. `--sem-copia` dispensa essa cópia
(não tem volta). O backup diário e a atualização pelo painel são desligados nos dois casos.

### 16.8 Sem a Central (só com o repositório)
```
git clone https://github.com/Kallebe-Assis/ServerACS.git
sudo bash ServerACS/scripts/instalar.sh       # não pergunta nada; opções por variável (ver .env.example)
sudo bash ServerACS/scripts/atualizar.sh
sudo bash ServerACS/scripts/desinstalar.sh    # mantém os dados; REMOVER_DADOS=1 apaga tudo
```
Usa a imagem pronta do commit; se ela não existir, compila no servidor. **Sem chave de licença o painel fica
bloqueado**: para uso normal, instale pela Central.

### 16.9 Preparar a VM e testar a rede
No Proxmox, prefira **VM** a LXC (o Docker em LXC exige Nesting). Deixe um IP fixo e, na VM, como root:

```
ping -c 2 GATEWAY
for h in github.com ghcr.io get.docker.com download.docker.com registry-1.docker.io deb.debian.org; do
  curl -s -o /dev/null --connect-timeout 5 https://$h && echo "$h ok" || echo "$h FALHOU"
done
```

(`ping github.com` não serve de teste: o GitHub não responde ping.) O instalador faz a mesma conferência e aponta o item:

| O que aparece | Causa provável | O que fazer |
|---|---|---|
| O gateway não responde | VLAN (tag) ou bridge errada na placa da VM, máscara errada ou IP repetido | Conferir a placa no Proxmox: `qm config ID` (campo `net0`, `tag=`) |
| O gateway responde, mas nada volta da internet | Falta NAT ou liberação para o IP da VM no roteador | MikroTik: `/ip firewall nat add chain=srcnat src-address=IP-DA-VM action=src-nat to-addresses=IP-PÚBLICO` |
| Há internet, mas não resolve nomes | DNS errado | Corrigir `/etc/resolv.conf` |
| Só alguns endereços falham (docker.com, debian.org) | IPv6 anunciado, mas sem saída | O instalador passa a usar IPv4 sozinho. Para desligar o IPv6: `net.ipv6.conf.all.disable_ipv6=1` em `/etc/sysctl.d/` |
| A Central não alcança a VM | IP interno sem rota até a Central, ou SSH de root bloqueado | Conferir rota/VPN e a porta 22; `PermitRootLogin yes` ou usuário com sudo no cadastro |
| `Central NQ` não respondeu | A VM não sai até o endereço da Central | Liberar a saída; sem a Central não há licença |

**CPEs atrás de NAT:** o ACS precisa ver o IP real da CPE. Se o roteador troca o endereço de origem do CGNAT, crie uma
exceção para o destino IP da VM.

### 16.10 Cadastro do projeto na Central
Depois de **Identificar**, confira:

| Campo | Valor |
|---|---|
| Nome do projeto | `QuasarACS` (exatamente assim: a licença depende do nome) |
| O que vai para o servidor | Pacote anexado à Release do GitHub, arquivo `*installer.tar.gz` |
| Imagem Docker | `ghcr.io/kallebe-assis/serveracs` |
| Instalar / atualizar | `install.sh` nos dois, com o argumento `install` ou `update` |
| Desinstalar | `uninstall.sh`, sem argumento (mantém os dados) |
| Pasta e porta | `/opt/quasaracs` e `8090` |

O número de versão da Central (1.1.x) é o dela; o do ACS (0.3.x) aparece no painel. O que identifica a versão nos dois é
o **commit**.

| Erro no cadastro | O que fazer |
|---|---|
| **Identificar** não encontra o repositório | Conferir `dono/repositório`; se o repositório virou privado, gravar um token com leitura de Contents e `read:packages` |
| A versão nova não aparece | A geração no GitHub leva uns 3 minutos: ver a aba **Actions** do repositório; depois, **Verificar agora** |
| **Instalar** não aparece no servidor | O projeto não está vinculado ao cliente (ou ao plano) dele |
| Instalou, mas o painel mostra **Acesso suspenso** | Nome do projeto diferente de `QuasarACS`, licença bloqueada, ou a VM sem acesso à Central |

### 16.11 Quando algo dá errado
Todo erro mostra, na tela da Central: **o que houve**, **causa provável**, **o que fazer**, **em que situação o servidor
ficou** e onde está o registro completo. Repetir a mesma ação é sempre seguro: ela continua de onde parou.

| Falha | O que o sistema faz sozinho | Se não bastar |
|---|---|---|
| **Instalar** | | |
| get.docker.com fora do ar | Usa o Docker do Debian/Ubuntu e baixa o compose do GitHub (conferido por sha256) | Instalar o Docker à mão e repetir |
| `apt` ocupado ou quebrado (VM nova se atualizando) | Espera a trava, conserta o `dpkg` e tenta 3 vezes, a última só por IPv4 | `apt-get update` mostra o motivo |
| Registro de imagens fora do ar | Baixa a imagem da Release (conferida por sha256); banco e fila, do espelho `mirror.gcr.io` | Esperar e repetir |
| Porta ocupada | Não altera nada e diz qual programa usa a porta | Parar o programa ou trocar a porta |
| Containers não sobem | Tenta de novo, recriando | `quasaracs diagnostico` |
| Docker com a porta presa a um container que não existe mais | Reinicia o Docker, se não houver containers de outros programas | `systemctl restart docker` e **Instalar** |
| `.env` perdido ou incompleto | Recupera da cópia em `/var/backups/quasaracs` | Devolver o `.env` original; sem ele, o instalador para e não toca no banco |
| **Atualizar** | | |
| Backup do banco falha | Tenta 2 vezes; sem backup, não atualiza | Conferir disco e banco |
| Pouco disco | Apaga imagens antigas; com menos de 1 GB, não começa | Aumentar o disco |
| Versão não baixa, não sobe ou é interrompida | Volta para a anterior; se o banco já mudou, restaura o backup | `quasaracs reparar` |
| A conexão da Central cai no meio | O servidor termina o trabalho sozinho | Ver com `quasaracs status` |
| Queda de energia no meio | Ao ligar, o servidor percebe e se repara; se a versão nova não subir, volta para a anterior | `quasaracs reparar` |
| **Desinstalar** | | |
| Docker parado | Liga o Docker; se não subir, não altera nada | `journalctl -u docker` |
| Compose ou `.env` danificado | Remove os containers um a um | — |
| Não consegue copiar o banco antes de "apagar tudo" | Não apaga nada e religa o sistema | Corrigir, ou `--sem-copia` se os dados não importam |
| Rodar de novo sem nada instalado | Avisa que não há o que remover | — |

**No servidor, a ordem é sempre:** `quasaracs diagnostico` → `quasaracs reparar` → **Instalar** na Central (mantém os
dados) → `quasaracs restaurar ARQUIVO`, se o problema for no banco.

**Recuperar depois de apagar tudo** (troque a data pela da pasta):
```
mkdir -p /opt/quasaracs
cp /var/backups/quasaracs/removido-DATA/env /opt/quasaracs/.env     # antes de instalar: traz as chaves de volta
# agora, na Central: Instalar
quasaracs restaurar /var/backups/quasaracs/removido-DATA/banco.dump
```

**O que não tem plano B:** perder a VM inteira sem backup fora dela. Ligue o envio ao S3 em Configurações → Backup e
guarde o `.env` em outro lugar: sem a `QACS_DATA_KEY`, as senhas gravadas nas CPEs não podem ser lidas.

---

## 17. Configuração (variáveis de ambiente)

| Variável | Padrão | Para que serve |
|---|---|---|
| `QACS_ROLE` | `all` | `cwmp`, `api`, `worker` ou `all` |
| `QACS_DATABASE_URL` | — (obrigatória) | PostgreSQL |
| `QACS_REDIS_URL` | `redis://localhost:6379/0` | Redis |
| `QACS_DATA_DIR` | `/var/lib/quasaracs` | `install-id` e `license-state.json` |
| `QACS_PANEL_ADDR` | `:8090` | Endereço do painel |
| `QACS_CWMP_ADDR` | `:7547` | Endereço da porta CWMP |
| `QACS_CWMP_TLS_ADDR`, `_CERT`, `_KEY` | vazios | HTTPS na porta CWMP (os três juntos) |
| `QACS_CPE_NETWORKS` | `100.64.0.0/10,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16` | Redes de onde as CPEs podem falar e para onde o Connection Request pode ir (o painel pode trocar em Configurações → Rede) |
| `QACS_TRUSTED_PROXIES` | vazio | Proxies cujo `X-Forwarded-For` é aceito |
| `QACS_SESSION_SECRET` | — (≥ 32, papel api) | Segredo do painel |
| `QACS_DATA_KEY` | — (≥ 32) | Cifra dos segredos no banco e dos nonces Digest |
| `QACS_WORKERS` | `4` | Pistas do worker (mensagens processadas em paralelo, em ordem por CPE) |
| `QACS_CWMP_MAX_SESSIONS` | pela faixa (300, 800, 1.500, 2.000) | Pedidos simultâneos na porta CWMP; acima disso a CPE recebe 503 com `Retry-After` aleatório de 30 a 300 s |
| `QACS_TIER` | `2000` | Faixa de CPEs (intervalo padrão, recursos) |
| `QACS_LICENSE_KEY`, `QACS_CENTRAL_URL`, `QACS_CENTRAL_PUBKEY` | vazios | Licença da Central |

| `QACS_UPDATE_REPO` | `Kallebe-Assis/ServerACS` | Repositório consultado pela atualização do painel |
| `QACS_GITHUB_API` | `https://api.github.com` | Endereço da API do GitHub |
| `QACS_UPDATE_DIR` | vazio | Pasta de pedidos de atualização (o compose define; vazio = atualização pelo painel desligada) |

O `.env.example` lista todas as variáveis do servidor.

No `.env` do servidor também: `QACS_PANEL_PORT`, `QACS_CWMP_PORT`, `QACS_PANEL_BIND`, `QACS_CWMP_BIND`,
`PG_SHARED_BUFFERS`, `QACS_DOMAIN`, `QACS_ACME_EMAIL`, `COMPOSE_PROFILES`.

---

## 18. Escala: faixas de 500 a 50.000 CPEs

| Faixa | Intervalo padrão | Workers | `shared_buffers` | Memória mínima / recomendada |
|---|---|---|---|---|
| 500 | 300 s | 4 | 256 MB | 2 GB / 2 GB |
| 2.000 | 300 s | 4 | 256 MB | 2 GB / 4 GB |
| 10.000 | 600 s | 8 | 1 GB | 4 GB / 8 GB |
| 50.000 | 900 s | 16 | 3 GB | 8 GB / 16 GB |

O instalador escolhe a faixa pela memória da VM (≥ 15 GB → 50.000; ≥ 7,5 GB → 10.000; senão 2.000), ou usa
`QACS_TIER` do `.env`. Com 50.000 CPEs a 900 s chegam ~55 informes por segundo, e cada um vira uma linha de métrica
por coleta: planeje o disco para 30 dias de histórico. Para crescer além disso, rodam mais containers `cwmp`
(a sessão está no Redis e o nonce é assinado, então qualquer nó atende qualquer CPE); no `worker`, aumente
`QACS_WORKERS` (a ordem por CPE só é garantida dentro de um processo worker).

**Teste de carga (21/12/2026, no PC de desenvolvimento — não é a VM de produção):** Windows 11, 12 threads,
PostgreSQL 16 e Redis 7 no Docker Desktop (configuração padrão), papel `all` num processo só, simulador na mesma
máquina com um IP de origem por CPE (`127.x.y.z`).

| Cenário | Resultado |
|---|---|
| Tempestade de boot, 5.000 CPEs novas, 150 simultâneas, `QACS_WORKERS=8` | sessões em 7,5 s (~700/s), p95 262 ms, 0 erro, 0 503; tudo gravado no banco em 45 s |
| Mesma tempestade com CPEs já conhecidas, `QACS_WORKERS=32` | sessões em 8,7 s; fila zerada em 22 s (~680 mensagens/s no worker) |
| Tempestade de boot, 20.000 CPEs conhecidas, 150 simultâneas, `QACS_WORKERS=32` | sessões em 60 s (~390/s), p95 655 ms, p99 797 ms, 0 erro; fila zerada em 93 s |
| Regime, 20.000 CPEs a cada 300 s, 5 min | 67 sessões/s (= ~4.000 informes/min), sessão p50 58 ms / p95 65 ms / p99 75 ms, 0 erro, fila nunca passou de 37 mensagens |
| Histórico sintético: 20.000 CPEs × 30 dias × 96 leituras/dia | 57 milhões de linhas, **8,2 GB**, carga em 2 min 40 s; histórico de uma CPE: 24 h p95 4 ms, 7 dias p95 7 ms, **30 dias p95 23 ms**; consulta do alerta de degradação (todas as CPEs) 0,58 s a cada 15 min; manutenção de partições 7 ms |

Leituras:
- Com 300 sessões simultâneas o **Windows** recusou conexões (fila de `accept` do sistema); o ACS não chegou a
  responder 503. Na VM Linux isso tem de ser medido de novo — é lá que o limite `QACS_CWMP_MAX_SESSIONS` importa.
- O teste achou e corrigiu um defeito: mensagens da mesma CPE fora de ordem no worker (§15.4).
- Disco por extrapolação: ~140 bytes por leitura com índice → **50.000 CPEs a 900 s ≈ 20 GB** para 30 dias; a 300 s,
  ≈ 60 GB. Use *Retenção* ou *Sem o histórico de métricas* no backup se o disco for pequeno.
- Falta repetir na VM de produção (Linux, disco real) com 50.000 CPEs.

---

## 19. Desenvolvimento e testes

Precisa de Go 1.24, PostgreSQL 16 e Redis 7.

```bash
export QACS_DATABASE_URL='postgres://postgres@localhost:5432/qacs?sslmode=disable'
export QACS_REDIS_URL='redis://localhost:6379/0'
export QACS_SESSION_SECRET="$(head -c 48 /dev/urandom | base64)" QACS_DATA_KEY="$(head -c 48 /dev/urandom | base64)"
export QACS_DATA_DIR=/tmp/qacs QACS_ROLE=all
go run ./cmd/quasaracs            # painel :8090 e CWMP :7547; licença desligada (sem Enforce e sem chave)
```

**Testes:**

```bash
go test ./...                      # unidade (SOAP, Digest, drivers)
QACS_TEST_DB='postgres://postgres@localhost:5432/qacs_test?sslmode=disable' \
QACS_TEST_REDIS='redis://localhost:6379/5' go test -p 1 ./...
```

Os testes de ponta a ponta (`internal/acs/integration_test.go`) **apagam o esquema do banco de teste** e simulam:

- uma CPE TR-098 do desafio Digest até o fim da sessão: coleta, gravação do intervalo e das credenciais, gravação no
  banco pelo worker, assinante criado pelo PPPoE, métrica, host e eventos;
- reinício pedido no painel e entregue no informe seguinte;
- CPE que recusa a gravação em lote (o ACS separa e marca só a recusada);
- manutenção (partições) e CPE ficando offline;
- Connection Request com Digest (certo, senha errada, endereço fora das redes de CPE);
- painel: assistente, credenciais do ACS, lista, tarefa (e repetida), técnico sem permissão de reiniciar, Modo
  Campo, proteção do cabeçalho `X-QACS`, interface servida e métricas do check-in.
- alertas, guarda de disco e sincronização em massa (`alerts_test.go`);
- Configurações (`settings_test.go`): redes das CPEs aplicadas na porta CWMP, IPs do painel atrás do proxy (e a
  recusa de lista que trancaria o painel), retenção aplicada pela limpeza, limite de sessões com 503 + `Retry-After`,
  backup de configuração cifrado para uma Central falsa (inclusive o pedido vindo no check-in), exportar → estragar →
  importar, assinatura SigV4 conferida com o exemplo oficial da AWS e, com `QACS_TEST_S3`, envio real a um S3
  (testado com SeaweedFS: `QACS_TEST_S3=http://CHAVE:SEGREDO@127.0.0.1:9010/bucket`), webhook do NetQuasar (abertura,
  filtro por tipo, falha e nova tentativa, fechamento) e as consultas assinadas.

**Teste de carga** (`cmd/qacs-sim` e `cmd/qacs-seedhist`, só para laboratório):

```bash
# CPEs simuladas (Digest, cookie, coleta completa, 3 hosts, 3% com sinal crítico)
go run ./cmd/qacs-sim -url http://127.0.0.1:7547/ -user acs -pass SENHA -n 20000 -c 150 -mode storm
go run ./cmd/qacs-sim -url … -n 20000 -mode steady -interval 300 -duration 5m
# uma CPE só, que guarda o que gravam nela, atende a chamada e baixa firmware: para usar o painel sem um aparelho
go run ./cmd/qacs-sim -url http://127.0.0.1:7547/ -user acs -pass SENHA -mode live -interval 20
# um roteador resetado, sem senha, na rede de recuperação (ligue antes 127.0.9.0/24 em Recuperação → Rede)
go run ./cmd/qacs-sim -url http://127.0.0.1:7547/ -mode reset -from 127.0.9.10 -interval 5
# 30 dias de histórico sintético e tempo das consultas (cria CPEs SEED… se faltarem — nunca em produção)
go run ./cmd/qacs-seedhist -db "$QACS_DATABASE_URL" -n 50000 -days 30 -interval 900
```

**Imagem local:** `docker build -t quasaracs:dev --build-arg VERSION=dev .`
**Pacote do instalador:** `bash scripts/build-installer.sh` → `release/quasaracs-<versão>-installer.tar.gz`.
**Publicar:** `push_github.bat` (commit e push para `Kallebe-Assis/ServerACS`).

---

## 20. Mapa de rotas (interface e API)

**Interface:** `/` Painel · `/cpes` · `/cpes/<id>?tab=geral|historico|hosts|acoes|eventos` · `/alertas` · `/sem-vinculo` · `/recuperacao?tab=pedidos|bloqueados|rede` · `/adocao` ·
`/automatica` · `/firmware` · `/drivers` · `/configuracoes?tab=rede|retencao|backup|netquasar|atualizacao` · `/usuarios` · `/auditoria` · `/sistema` · `/conta` · `/campo` ·
`/abrir?pppoe=|serial=|mac=` (link vindo do NetQuasar).

**Porta CWMP:** `POST /` (qualquer caminho) para as CPEs · `GET /firmware/{ação}/{chave}/{arquivo}` só durante a atualização · `GET /health` só do próprio servidor.

**Saúde:** `GET` ou `HEAD` em **`/api/health`** (sem login, liberada mesmo com restrição de IP ou licença bloqueada):
`200` com `{"status":"ok","version","commit","db","redis","updating"}` ou `503` se o banco ou o Redis falharem. É a URL
para cadastrar em qualquer monitor: `http://<ip>:8090/api/health`.

**API** (`/api/v1`, JSON; pedidos que alteram precisam de `X-QACS: 1`):

| Método e caminho | Permissão | Faz |
|---|---|---|
| `GET /health` | livre | O mesmo que `/api/health` |
| `GET /notice` | livre | Versão e se o servidor está atualizando |
| `GET /update` · `POST /update/check` · `POST /update/start` `{tag}` · `PUT /update/token` `{token}` | `settings.manage` | Atualização pelo painel |
| `GET /setup/status` | livre | Precisa do assistente? |
| `GET /license/status` | livre | Situação da licença |
| `POST /setup` | licença | Primeiro administrador + credenciais ACS |
| `POST /auth/login`, `/auth/logout` | licença | Entrar e sair |
| `GET /auth/me` · `PUT /auth/me` `{name, theme}` · `POST /auth/password` | logado | Usuário atual · mudar nome e aparência · trocar senha |
| `GET /auth/profile` · `DELETE /auth/sessions/{id}` (ou `others`) | logado | Sessões e atividade · encerrar sessão |
| `POST /auth/2fa/setup`, `/enable`, `/disable` | logado | 2FA |
| `POST /license/refresh` | `settings.manage` | Check-in agora |
| `GET /dashboard` | `cpes.view` | Números do Painel |
| `GET /cpes?q=&status=&sort=&dir=&page=` | `cpes.view` | Lista (`sort`: status, serial, model, pppoe, subscriber, rx, ip, inform; `dir=desc`) |
| `GET /cpes/export?q=&status=&sort=&dir=` | `cpes.view` | Planilha (CSV) da busca |
| `GET /cpes/lookup?pppoe=|serial=|mac=` | `cpes.view` | Acha a CPE (link `/abrir`) |
| `GET /cpes/{id}` · `/metrics?hours=` · `/events` · `/hosts` · `/tasks` | `cpes.view` | Detalhes e abas |
| `GET /cpes/{id}/params` | `cpes.tree` | Valores padronizados da última coleta |
| `POST /cpes/{id}/tasks` `{type, host, networks, pppoe, firmware_id}` | pela ação | `sync`, `ping`, `traceroute`, `reboot`, `wifi`, `pppoe`, `firmware`, `factory_reset` |
| `GET /provisions?q=` · `POST /provisions` · `PUT` / `DELETE /provisions/{id}` · `POST /provisions/{id}/apply` | `ztp.manage` | Configuração automática |
| `GET /firmwares` · `GET /firmwares/models` · `POST /firmwares?name=&version=&cpe=` (corpo = arquivo) · `DELETE /firmwares/{id}` | `firmware.manage` | Firmware |
| `POST /cpes/bulk-sync` `{q, status}` | `cpes.sync` | Sincronizar a lista (até 500; `too_many` acima disso) |
| `PUT` / `DELETE /cpes/{id}/favorite` | `cpes.view` | Favorita do usuário logado |
| `PUT /cpes/{id}/link` `{login,name,code}` ou `{auto:true}` | `cpes.link` | Vínculo manual |
| `PUT /cpes/{id}/notes` `{notes}` | `cpes.link` | Anotações |
| `DELETE /cpes/{id}` | `cpes.delete` | Apaga a CPE e o histórico |
| `GET /field/search?q=` | `field.use` | Modo Campo |
| `GET /alerts?status=open\|closed&type=&cpe=&page=` · `GET /alerts/summary` | `cpes.view` | Alertas · contagem e guarda de disco |
| `POST /alerts/{id}/ack` | `alerts.manage` | Reconhecer |
| `GET /alert-rules` · `PUT /alert-rules/{type}` `{enabled, threshold, window_min}` | `cpes.view` · `alerts.manage` | Regras |
| `GET /recovery` · `GET /recovery/pending` | `recovery.manage` | Pedidos, bloqueados e rede · quantos esperam |
| `POST /recovery/{id}/release` `{ip, pppoe_username, pppoe_password, vlan, ssid, wifi_password, ssid5, keep}` · `POST /recovery/{id}/cancel` | `recovery.manage` | Liberar (409 se o IP mudou) · cancelar |
| `POST /blocks` `{serial, reason}` · `DELETE /blocks/{serial}` | `recovery.manage` | Bloquear e desbloquear |
| `PUT /recovery/network` `{network}` | `settings.manage` | Faixa da rede de recuperação |
| `GET /drivers` | `cpes.view` | Lista de drivers |
| `GET /drivers/{slug}/export` · `POST /drivers` · `DELETE /drivers/{slug}` | `drivers.manage` | Exportar, importar, apagar |
| `GET` / `PUT /settings/acs` | `settings.manage` | Adoção e configurações |
| `GET /adoption` | `settings.manage` | Últimas CPEs a chegar e chamadas recusadas (24 h) |
| `GET` / `PUT /settings/system` `{cpe_networks, panel_allowed_ips, retention}` | `settings.manage` | Configurações → Rede e Retenção |
| `GET /backup` · `PUT /backup/s3` · `POST /backup/s3/test` · `GET /backup/s3/list` | `settings.manage` | Backup no S3 |
| `POST /backup/config/send` · `GET /backup/config/export` · `POST /backup/config/import?secrets=1&users=1` | `settings.manage` | Backup de configuração |
| `GET` / `PUT /settings/netquasar` · `POST /settings/netquasar/test` | `settings.manage` | Integração com o NetQuasar |
| `GET /integrations/netquasar/cpe` · `PUT /integrations/netquasar/subscribers` | assinatura HMAC | Chamadas do NetQuasar (§5.9.1) |
| `GET /users` · `POST /users` · `PUT /users/{id}` | `users.manage` | Usuários |
| `GET /roles` · `PUT /roles/{id}` | `users.manage` | Perfis e permissões |
| `GET /audit?q=&who=user\|system&page=` | `audit.view` | Auditoria |
| `GET /system` | logado | Versão, banco, métricas, redes |

Respostas de erro: `{"error": "<código>", "message": "<texto para mostrar>"}`. Códigos comuns:
`unauthenticated` (401), `forbidden`, `csrf`, `license_blocked` (403), `not_found`, `already_queued` (409),
`updating` (503, atualização em andamento), `rate_limited` (429), `totp_required`, `totp_invalid`, `ip_not_allowed` (403), `lockout`, `bad_signature` (401).

---

## 21. Resolução de problemas

| Sintoma | Causa provável | O que fazer |
|---|---|---|
| A CPE não aparece em CPEs | Não alcança a VM na 7547, URL errada ou senha errada | Do lado da CPE, testar a URL; ver `quasaracs logs cwmp` (recusas por rede aparecem lá) |
| Log "recusado … fora das redes de CPE" | IP da CPE fora de `QACS_CPE_NETWORKS` | Incluir a rede no `.env` e `quasaracs restart` |
| CPE informa e fica em 401 | Usuário/senha do ACS diferentes na CPE | Conferir em Adoção; CPE antiga sem Digest: ligar *Aceitar Basic* |
| Sinal RX vazio | Driver genérico não achou o parâmetro de sinal daquela marca | Ver `GET /cpes/{id}/params`; escrever ou importar o driver da família |
| Sinal com valor estranho (ex. −50 dBm) | Unidade adivinhada errada pelo `auto_dbm` | Driver da família com a conversão exata (`dbm_div10`, `uw01_to_dbm`…) |
| Ações sempre "no próximo informe" | Sem credenciais de Connection Request, CPE recusou gravar, ou a VM não tem rota para a CPE | Ver *Connection Request* na aba Geral; conferir a rota para `100.64.0.0/10` |
| Tarefa "Venceu" | A CPE não se conectou em 30 minutos | Ver se está online; o intervalo de informe pode estar alto |
| Wi-Fi ou PPPoE: "a CPE não deixa gravar este parâmetro" | O fabricante bloqueia a escrita por TR-069 naquele firmware | Ver o parâmetro citado na aba Ações; testar outro firmware ou configurar no local |
| PPPoE novo "Venceu" | Login, senha ou VLAN errados, ou o login ainda preso no concentrador | Conferir no concentrador; se a CPE seguir offline, corrigir no local |
| Firmware: "não alcançou o servidor do arquivo" | A CPE não chega à porta CWMP pelo endereço que usa para informar | Conferir firewall e o endereço em Adoção |
| Configuração automática não aplicou | Serial diferente do que a CPE informa, ou ela não chegou ao ACS | Comparar com o serial na tela CPEs; usar **Aplicar agora** |
| Roteador resetado não aparece em Recuperação | Não pegou IP da faixa, o modelo ignora a opção 43, ou o caminho até a porta CWMP está fechado | Ver o IP entregue no BNG; gravar a URL do ACS à mão num aparelho de teste para separar rede de opção 43 |
| Recuperação: "recebeu o login, mas continua na rede de recuperação" | O aparelho aceitou e não aplicou, ou não autenticou | Conferir login e senha no BNG e liberar de novo; se repetir, configurar no local |
| CPE fica "offline" mas funciona | Intervalo da CPE maior que o esperado e ela recusou a gravação | Ver *Intervalo de informe* na aba Geral (marcado "a CPE recusou") |
| Painel mostra **Acesso suspenso** | Licença bloqueada na Central ou sem contato há mais de 72 h | Sistema → Licença; testar acesso à Central; as CPEs seguem funcionando |
| Fila crescendo no Painel | Worker parado ou banco lento | `quasaracs logs worker`; disco livre; aumentar `QACS_WORKERS` |
| Aviso vermelho "Histórico pausado" | Disco acima de 85% (guarda de disco) | Liberar espaço ou aumentar o disco da VM; o histórico volta sozinho abaixo de 80% |
| "Este endereço não pode abrir o painel" | IP fora de Configurações → Rede → IPs permitidos | Pelo próprio servidor: `docker compose exec postgres psql -U … -c "UPDATE settings SET value='' WHERE key='panel_allowed_ips'"` (vale em até 30 s) |
| Log "limite de N pedidos simultâneos atingido; respondendo 503" | Muitas CPEs ao mesmo tempo (volta de energia) | Normal por alguns minutos: elas voltam em 30–300 s. Se for constante, subir `QACS_CWMP_MAX_SESSIONS` ou a faixa |
| Backup no S3 com erro | Chave, bucket ou região errados; relógio do servidor fora | Configurações → Backup → **Testar** mostra a resposta do S3 |
| NetQuasar não recebe os alertas | Endereço ou segredo diferentes dos dois lados | Configurações → NetQuasar → **Enviar teste**; "falhando" mostra o último erro |
| Esqueci a senha | — | `quasaracs reset-password email@dominio` |
| Instalar, atualizar ou desinstalar falhou | A tela da operação diz a causa e a situação do servidor | Ver a §16.11; registro em `/var/log/quasaracs/` |
| O sistema não abre depois de mexer no servidor | `.env`, compose ou container danificado | `quasaracs diagnostico` e `quasaracs reparar` |

---

## 22. Situação da versão e próximos passos

**v0.1.0 (17/12/2026)** — início da fase 1. Testado na nuvem com testes de unidade, CPE simulada de ponta a ponta
(PostgreSQL 16 + Redis) e o binário com licença obrigatória. **Ainda não rodou numa VM de verdade nem com uma CPE
real.**

**v0.2.0 (21/12/2026):** alertas e guarda de disco; telas Alertas, Sem vínculo e **Configurações** (rede, IPs do
painel, retenção, backup, NetQuasar); backup de configuração na Central e do banco no S3; integração com o NetQuasar
(lado do ACS); limite de sessões na porta CWMP; simulador de CPEs e teste de carga (§18), que achou e corrigiu a
ordem das mensagens no worker.

**Interface (29/12/2026):** telas revistas pelo padrão v1.1.0: Adoção ao vivo com o motivo das recusas, acompanhamento
das ações até o resultado, ordenação e busca guardadas no endereço, gráficos com leitura por ponto, perfis editáveis,
apagar CPE, uso no celular. Depois: logo, claro e escuro, busca rápida, Minha conta completa (dados, QR code do 2FA,
sessões, atividade), planilha, anotações, sinal do parque no Painel e o tratamento de erros da §12.5. Testado no navegador com 180 CPEs simuladas; falta ver com uma CPE real.

**Recuperação de falhas (29/12/2026):** plano B e explicação em cada erro de instalar, atualizar e desinstalar;
`diagnostico`, `reparar` e `restaurar` (§16.11). As falhas foram provocadas no mesmo ambiente
simulado descrito abaixo, não numa VM de verdade.

**v0.3.N (28/12/2026):** cada commit vira uma versão; `/api/health`; atualização pelo painel com ou sem token;
visual do padrão v1.1.0; favoritas; instalação só com o repositório. Instalar, reinstalar, atualizar (pela Central e
pelo painel), volta automática de uma versão defeituosa, desinstalar, restaurar o banco e apagar tudo foram testados
num Debian 12 com systemd simulado em container, usando o lançador real da Central. **Falta repetir numa VM de verdade,
pela Central publicada, e com uma CPE real.**

**Primeira CPE real (dezembro de 2026):** Mercusys MR30G (TR-181) em produção, com coleta e Connection Request funcionando.

**Gestão das CPEs (30/12/2026):** Wi-Fi, PPPoE e VLAN, firmware, padrão de fábrica e configuração automática (§9.1, §5.6.1,
§5.6.2). Testado com uma CPE simulada que guarda o que gravam nela (`internal/vcpe`), de ponta a ponta e pelo navegador.
**Falta testar numa CPE real**: cada fabricante pode recusar parte das gravações.

**Recuperação e bloqueio (30/12/2026):** §5.4.3. Testado com roteador TR-181 simulado (imitação de serial, bloqueio no
meio da sessão, recusa da CPE, volta completa) e pelo navegador; em TR-098 só o plano de gravação foi testado. **Falta
testar com roteador real**: nem todo modelo aceita a opção 43 ou deixa criar o PPPoE por TR-069.

Próximos passos (roteiro §21):
1. Testar a gestão na MR30G, começando pelo Wi-Fi; repetir o teste de carga na VM (Linux) com 50.000 CPEs.
2. Drivers das famílias mais comuns, homologados na bancada; "Sugerir driver" a partir de uma CPE desconhecida.
3. Alerta de PPPoE instável (precisa de notificação de mudança de valor, depois da bancada).
4. No NetQuasar: receber o webhook `acs.alert.*`, enviar os nomes dos assinantes (`PUT …/subscribers`), cruzar a
   queda em massa com OLT/PON e mostrar o bloco da CPE com o link `/abrir`.

Na Central ainda faltam: o campo "CPEs previstas" (faixa) e o aviso de faixa no plano (roteiro §22). O backup de
configuração de projetos já existe nela.
