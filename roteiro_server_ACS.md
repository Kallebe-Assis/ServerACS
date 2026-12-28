# QuasarACS — Documento Mestre de Engenharia e Roteiro de Implementação (TR-069 / CWMP)

**Projeto:** QuasarACS (`quasaracs`)
**Ecossistema:** Origem Digital • NetQuasar • Central NQ • QuasarLogs • ERP (HubSoft / IXC Soft, fase 2)
**Stack:** Go • Docker + Docker Compose • PostgreSQL • Redis • VM Debian 12 no Proxmox • WireGuard (fase posterior)
**Família na Central:** "VM com Docker" (mesma do NetQuasar) — ver `Central-NetQuasar/docs/padrao-projetos/02-vm-docker-netquasar.md`
**Escopo da v1:** **coletar métricas** de CPEs (roteadores, ONUs/ONTs) atrás de CGNAT (`100.64.0.0/10`) sem expor a WAN à internet, com poucas ações leves de suporte. A gestão completa (Wi-Fi, PPPoE, ZTP, auto-cura, troca de aparelho, firmware) é a **fase 2**.
**Escala:** a rede da Origem tem ~3.000 assinantes; o produto será vendido para provedores de **500 a 50.000** assinantes.
**Licença:** obrigatória pela Central (mesmo check-in do NetQuasar/QuasarLogs, `01-contrato-central.md` §12).

> Este arquivo substitui `roteiro_mestre_servidor_acs_tr_069.md` e `# Documento Mestre de Engenharia &.txt`
> (tinham o mesmo conteúdo). Tudo o que estava neles está aqui, ajustado às decisões de 16/12/2026.
> Onde algo ficou para depois, está marcado como **Fase 2**, não foi apagado.

---

## Índice

0. [Decisões tomadas (resumo)](#0-decisões-tomadas-resumo)
1. [Visão geral do produto](#1-visão-geral-do-produto)
2. [Arquitetura de rede e segurança (CGNAT)](#2-arquitetura-de-rede-e-segurança-cgnat)
3. [Engenharia do protocolo TR-069 / CWMP](#3-engenharia-do-protocolo-tr-069--cwmp)
4. [Decisões de arquitetura de software](#4-decisões-de-arquitetura-de-software)
5. [Infraestrutura: VM, Docker Compose e portas](#5-infraestrutura-vm-docker-compose-e-portas)
6. [Instalação, atualização e desinstalação pela Central](#6-instalação-atualização-e-desinstalação-pela-central)
7. [Licença pela Central](#7-licença-pela-central)
8. [Backups](#8-backups)
9. [Usuários, acesso e permissões](#9-usuários-acesso-e-permissões)
10. [Coleta de métricas (núcleo da v1)](#10-coleta-de-métricas-núcleo-da-v1)
11. [Ações leves da v1](#11-ações-leves-da-v1)
12. [Vínculo CPE ↔ assinante](#12-vínculo-cpe--assinante)
13. [Banco de dados (PostgreSQL) e filas (Redis)](#13-banco-de-dados-postgresql-e-filas-redis)
14. [Drivers de equipamentos (TR-098 × TR-181)](#14-drivers-de-equipamentos-tr-098--tr-181)
15. [Telas e UI/UX](#15-telas-e-uiux)
16. [Catálogo de erros e mensagens](#16-catálogo-de-erros-e-mensagens)
17. [Integrações (Central, NetQuasar, ERP, WhatsApp)](#17-integrações-central-netquasar-erp-whatsapp)
18. [Escala e desempenho (500 a 50.000 CPEs)](#18-escala-e-desempenho-500-a-50000-cpes)
19. [Fase 2: gestão das CPEs (ZTP, Wi-Fi, auto-cura, RMA, firmware)](#19-fase-2-gestão-das-cpes)
20. [Plano de testes e homologação](#20-plano-de-testes-e-homologação)
21. [Roadmap de implementação](#21-roadmap-de-implementação)
22. [O que precisa mudar na Central e no NetQuasar](#22-o-que-precisa-mudar-na-central-e-no-netquasar)
23. [Pendências e perguntas em aberto](#23-pendências-e-perguntas-em-aberto)

---

## 0. Decisões tomadas (resumo)

| # | Tema | Decisão | Observação |
|---|---|---|---|
| D1 | Nome | **QuasarACS** (`quasaracs`, pasta `/opt/quasaracs`) | Família Quasar, produto separado do NetQuasar |
| D2 | Linguagem | **Go** | Binário único; interface web (React/Vite) embutida no binário |
| D3 | Empacotamento | **Docker + Docker Compose** | Família "VM com Docker", igual ao NetQuasar |
| D4 | Motor TR-069 | **ACS próprio**, sem GenieACS | Sem MongoDB, controle total de licença e versão |
| D5 | Fila | **Redis** (container próprio, AOF + senha) | PostgreSQL guarda o estado; Redis guarda filas, travas e sessões |
| D6 | Onde roda | **VM Debian 12 no Proxmox, dentro da rede do provedor** | Alcança `100.64.0.0/10` pelo BNG; WireGuard/VPS em fase posterior |
| D7 | Porta CWMP 7547 | **HTTP + Digest por padrão; HTTPS (TLS 1.2+) opcional** | Servido pelo próprio binário, sem Caddy na frente da 7547 |
| D8 | Escala | **500 a 50.000 CPEs** por instalação | Faixas de tamanho (§18) |
| D9 | Licença | **Check-in padrão da Central (§12 do contrato)**, `project=QuasarACS` | |
| D10 | Licença bloqueada | **Bloqueia painel, API e ações; continua respondendo os Informs** | O assinante nunca sente nada |
| D11 | Instalar/atualizar | **Imagem no ghcr.io, como o NetQuasar** | Sem código-fonte no servidor; rollback automático |
| D12 | Comandos da Central | **Por SSH** (scripts), sem API de sistema no ACS | |
| D13 | Métricas na Central | **Sim, no mesmo check-in** | Permite plano por faixa de CPEs |
| D14 | Backup | **Configuração diária → Central; banco completo → B2/S3/R2 (30 dias)** | |
| D15 | Login | **Usuários próprios + 2FA (TOTP) opcional** | O ACS pode ser vendido sem NetQuasar |
| D16 | Perfis | **Perfis prontos + permissões por ação editáveis** | Admin, Engenharia (N2), Suporte (N1), Técnico de campo, Somente leitura |
| D17 | Modo Campo | **Login de técnico no celular** (`/campo`) | Auditado |
| D18 | Acesso ao painel | **IP interno; domínio com HTTPS (Let's Encrypt) opcional** | |
| D19 | Primeiro admin | **Assistente no 1.º acesso** + comando `quasaracs reset-password` | Senha nunca passa pela Central |
| D20 | Escopo v1 | **Métricas + ações leves** (Sincronizar agora, Ping/Traceroute, Reiniciar) | Nada de alterar configuração da CPE na v1 |
| D21 | Métricas | **Conjunto completo** (§10.2) | |
| D22 | Histórico | **30 dias com todas as leituras**, depois apaga | Partições diárias (§13.3) |
| D23 | Vínculo com assinante | **Pelo login PPPoE lido da própria CPE** | Sem PPPoE (bridge) → "Sem vínculo", manual |
| D24 | ERP | **Fora da v1** | Adaptador HubSoft/IXC na fase 2 |
| D25 | NetQuasar | **Integração nos dois sentidos, opcional** | §17.2 |
| D26 | WhatsApp | **Fora da v1** | QR Code do Wi-Fi só na fase 2 |
| D27 | Firmware OTA | **Fase 2** | |
| D28 | PPPoE/VLAN (fase 2) | **Depende do preset** (ACS ou OLT) | O ACS sempre cuidaria do Wi-Fi |
| D29 | Cobertura de modelos | **Ampla desde a v1:** biblioteca grande de drivers (várias marcas, roteadores e ONTs de 2015 em diante, linhas AC1200/AX1500/AX1800/AX3000 e equivalentes) + driver genérico + importação de pacotes de drivers | Cada provedor tem um parque diferente; o sistema não pode depender de uma rede só (§14) |
| D30 | Escritas permitidas na v1 | **O ACS grava o `PeriodicInformInterval`** (com *jitter*, pela faixa) **e as credenciais de Connection Request** | Só essas duas; nenhuma outra configuração da CPE é alterada na v1 (§10.3, §2.3) |
| D32 | Retenção | **Auditoria 30 dias; histórico de hosts 30 dias** (mesmo prazo das métricas) | Configurável |
| D33 | Limite do plano | **Sem limite de CPEs por enquanto** | A Central só recebe e mostra `cpes_total`; regra de plano por faixa decidida depois |
| D31 | Colocar as CPEs no ACS | **CPEs começam sem configuração TR-069**; adoção gradual (1 CPE de teste → aos poucos), feita por técnico no local ou por acesso remoto | O ACS traz guia de configuração por marca e acompanha a adoção (§2.5) |
| D34 | Versões | **Cada commit na `main` é uma versão**: `VERSION` (0.3) + número de commits | Ninguém edita número; painel, Release e `/api/health` mostram o mesmo |
| D35 | Atualização | Pela **Central** ou **pelo painel**, consultando o GitHub com ou sem token | O container não tem acesso ao Docker: só deixa um pedido; quem atualiza é um serviço do servidor, com backup e volta automática |
| D36 | Visual | Padrão dos painéis Origem v1.1.0, **sem Suporte e Ajuda por enquanto** | Mesma identidade dos outros produtos; as rotas `/painel/v1/*` não se aplicam (quem fala com o servidor do cliente é a Central) |

---

## 1. Visão geral do produto

### 1.1 O problema
* **Exposição de segurança:** abrir HTTP/HTTPS na WAN da CPE (`80`/`443`/`8080`) expõe o painel do roteador a varreduras, força bruta e botnets (Mirai, Mozi).
* **CGNAT:** os assinantes ficam em `100.64.0.0/10` atrás de IPs públicos compartilhados; DDNS e acesso "de fora para dentro" não funcionam.
* **Suporte às cegas:** hoje o atendente não vê sinal, Wi-Fi, clientes conectados nem histórico do roteador do assinante sem pedir para ele ler na tela ou mandar técnico.

### 1.2 A solução: TR-069 (CWMP) + servidor ACS
* A lógica é invertida: a CPE abre conexão **de saída** para o ACS (`http://acs.provedor:7547` ou `https://…`). A WAN continua 100% fechada.
* **v1 (este roteiro):** o QuasarACS **coleta e mostra** tudo o que a CPE informa, guarda 30 dias de histórico, avisa quando algo degrada e deixa o suporte fazer três ações leves (Sincronizar agora, Ping/Traceroute a partir da CPE, Reiniciar).
* **Fase 2:** alterar Wi-Fi, PPPoE, ZTP, auto-cura após reset, troca de aparelho herdando configuração, firmware em lote.

### 1.3 Quem usa
| Pessoa | O que faz no QuasarACS |
|---|---|
| Suporte N1 | Busca o assinante, vê sinal/Wi-Fi/hosts/histórico, roda Ping, reinicia a CPE |
| Engenharia N2 | Drivers, árvore TR-069 crua, métricas em massa, alertas |
| Técnico de campo | Modo Campo no celular: busca por serial/PPPoE, vê se a CPE chegou ao ACS e o sinal |
| Administrador do provedor | Usuários, permissões, configurações, backups, integrações |
| Origem Digital (Central) | Instala, atualiza, licencia, recebe métricas e backup de configuração |

### 1.4 Modelo de negócio
* Produto vendido por **licença na Central**, com **plano por faixa de CPEs** (a Central recebe `cpes_total` no check-in, §7.4).
* Pode ser vendido **sozinho** ou junto do NetQuasar (integração opcional, §17.2).

---

## 2. Arquitetura de rede e segurança (CGNAT)

### 2.1 Topologia (ACS ↔ BNG / CGNAT)
Para que o *Connection Request* (ACS acordando a CPE na hora) funcione:
1. **Roteamento interno, sem NAT:** o IP do ACS precisa alcançar `100.64.0.0/10` pela tabela de rotas interna do concentrador (BNG Huawei NE8000 / MikroTik CCR), **sem passar pelo NAT de saída** do firewall de borda (Hillstone).
2. **A CPE também precisa alcançar o ACS sem NAT** (para o ACS ver o IP real `100.64.x.x` dela, que é o mesmo da URL de Connection Request).
3. **Cenário VPS externa (fase posterior):** se o ACS ficar fora da rede do provedor, o instalador sobe **WireGuard (`wg0`)** até a borda e roteia `100.64.0.0/10` por dentro do túnel. A URL informada às CPEs passa a ser o IP do ACS dentro do túnel.

```
 Assinantes (CPEs 100.64.x.x)  ── PPPoE ──►  BNG (Huawei/MikroTik)  ── rota interna ──►  VM QuasarACS (IP privado do provedor)
        ▲                                                                                     │
        └──────────────── Connection Request (HTTP GET :7547, Digest) ◄─────────────────────┘
```

### 2.2 Regras de firewall
* **No BNG / CGNAT (proteção das CPEs):**
  * Bloquear TCP destino porta `7547` (e a porta de Connection Request do modelo, se diferente) vindo da internet pública.
  * Permitir TCP `7547` para os assinantes **somente** com origem = IP do ACS (impede *spoofing* de Connection Request entre assinantes).
* **Na VM do ACS (nftables, aplicado pelo instalador):**
  * `7547/tcp` (CWMP): aceito **somente** das redes configuradas como "redes das CPEs" (padrão `100.64.0.0/10`; editável).
  * Porta do painel (padrão `8090/tcp`): rede interna do provedor; `80/443` só se HTTPS do painel estiver ligado.
  * `5432` (PostgreSQL) e `6379` (Redis): **nunca publicadas** (só na rede interna do Docker).
  * SSH: liberado para a Central e para a rede de gerência.

### 2.3 Credenciais (duas vias)
1. **CPE → ACS** (`ACS_USERNAME` / `ACS_PASSWORD`): usuário e senha que o provedor grava em todas as CPEs (manualmente ou pela OLT/TR-069 de fábrica). Autenticação **Digest** (Basic aceito só se o provedor ligar, para modelos que não suportam Digest). Pode haver **mais de um par** (ex.: um por marca), cadastrados em Configurações.
2. **ACS → CPE** (Connection Request): o ACS **lê** `ConnectionRequestURL`, `ConnectionRequestUsername` e `ConnectionRequestPassword` que o provedor/fábrica configurou. **Na v1 o ACS grava essas credenciais (D30):** no primeiro contato (`0 BOOTSTRAP`/`1 BOOT`) e sempre que o Connection Request receber `401`, grava `ConnectionRequestUsername`/`ConnectionRequestPassword` (`*.ManagementServer.*`) com um par **aleatório por equipamento** (usuário `qacs-<serial>`, senha de 24 caracteres), cifrado no banco. Se o modelo recusar a escrita, usa o par padrão do provedor cadastrado em Configurações. Auditado como `set_conn_req_credentials` (sem mostrar a senha).

Todas as senhas de CPE ficam **cifradas** no banco (AES-GCM com chave do `.env`), nunca em log.

### 2.4 HTTP × HTTPS na 7547 (D7)
* **Padrão:** HTTP + Digest. A 7547 só aceita conexões das redes das CPEs, e o tráfego fica dentro da rede do provedor.
* **HTTPS opcional:** o binário serve TLS na 7547 com certificado enviado pelo provedor ou Let's Encrypt (se houver domínio). **TLS 1.2 mínimo**, com *cipher suites* compatíveis com ONT antiga (`TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256`, `TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384`). ONTs GPON antigas (ZTE F660/F670L, VSOL de 4–5 anos) costumam falhar com TLS 1.3 só.
* Os dois modos podem ficar ligados ao mesmo tempo (ex.: 7547 HTTP e 7548 HTTPS) para migrar aos poucos.

### 2.5 Como as CPEs passam a falar com o ACS (adoção, D31)
Na maioria dos provedores as CPEs **ainda não têm TR-069 configurado**. O QuasarACS precisa funcionar antes de qualquer CPE, e a adoção acontece aos poucos:

1. **Servidor no ar primeiro** (instalado pela Central, assistente concluído, redes das CPEs e credenciais ACS cadastradas).
2. **Uma CPE de teste** configurada à mão → aparece no inventário → coleta, Ping e Reiniciar conferidos.
3. **Adoção gradual** do resto do parque, por um ou mais destes caminhos (o provedor escolhe):

| Caminho | Como | Quando usar |
|---|---|---|
| Técnico no local | Na interface web da CPE: menu TR-069/CWMP/"Gerenciamento remoto" → liga, preenche URL do ACS, usuário/senha ACS, intervalo, usuário/senha de Connection Request | Instalações novas e visitas técnicas |
| Acesso remoto à CPE | Mesmo preenchimento, feito pelo suporte por acesso remoto já existente (ex.: gerência pela LAN/VPN do provedor) | Base já instalada, sem visita |
| Pela OLT (OMCI / perfil TR-069) | OLTs que suportam enviam URL e credenciais do ACS à ONT pelo perfil de serviço | Parques grandes de ONT da mesma OLT |
| DHCP opção 43 / 125 | Servidor DHCP entrega a URL do ACS | Redes IPoE/DHCP |
| De fábrica / distribuidor | CPE comprada já com a URL do ACS gravada | Compras novas em volume |

**O que o ACS oferece para isso:**
* Tela **"Adoção das CPEs"** (§15.14): os valores a preencher (URL, usuário/senha ACS, intervalo, usuário/senha de CR), copiáveis e em QR Code para o técnico, e um **guia passo a passo por marca** (onde fica o menu TR-069 em cada fabricante, com observações conhecidas: Digest × Basic, porta de CR, necessidade de reiniciar).
* **Contador de adoção:** CPEs que já chegaram ao ACS × total esperado (informado pelo provedor ou vindo do NetQuasar/BNG pelos logins PPPoE ativos), lista de logins PPPoE ativos **que ainda não apareceram** no ACS (com NetQuasar integrado).
* No Modo Campo, o técnico vê na hora se a CPE que acabou de configurar chegou ("Recebido há 5 s").
* **Credenciais de Connection Request:** o guia manda preencher o par padrão do provedor (Configurações) para "Sincronizar agora" funcionar já no primeiro contato; logo em seguida o ACS troca por um par único daquela CPE (§2.3).

---

## 3. Engenharia do protocolo TR-069 / CWMP

O TR-069 não é REST: é um protocolo **stateful** em SOAP 1.1 / XML sobre HTTP(S), com cookie de sessão. O ACS **nunca** abre conexão para mandar comandos; ele só pode "cutucar" a CPE com o Connection Request.

### 3.1 Fluxo de uma sessão
1. **CPE → ACS (`POST` / `Inform`):** `DeviceId` (Manufacturer, OUI, ProductClass, SerialNumber), `EventCodes`, `CurrentTime`, `ParameterList` (parâmetros que o fabricante manda em todo Inform).
2. **ACS → CPE (`200` / `InformResponse` + cookie):** abre a sessão.
3. **CPE → ACS (`POST` vazio + cookie):** pronta para receber pedidos.
4. **ACS → CPE (`200` / RPC):** v1 usa `GetParameterValues`, `GetParameterNames`, `Reboot`, `SetParameterValues` **só** para iniciar diagnóstico (`IPPingDiagnostics`/`TraceRouteDiagnostics` → `DiagnosticsState=Requested`) e para o intervalo de Inform (§10.3) e as credenciais de Connection Request (§2.3), e `SetParameterAttributes` (opcional, notificação de mudança). `Download`, `FactoryReset` e escrita de configuração ficam para a fase 2.
5. **CPE → ACS (`POST` / resposta):** resultado ou SOAP Fault.
6. **ACS → CPE (`204 No Content`):** encerra quando não há mais nada a pedir.

* **Connection Request (ACS → CPE):** `HTTP GET` autenticado (Digest) na `ConnectionRequestURL` (ex.: `http://100.64.x.x:7547/xxxx`). A CPE responde `200`/`204` e abre uma sessão nova com o evento `6 CONNECTION REQUEST`.
* **Sessão:** cookie próprio (`QACS_SID`), guardado no Redis com TTL de 60 s entre mensagens. Uma CPE = uma sessão ativa por vez (trava no Redis).
* **Limite por sessão:** no máximo N RPCs por sessão (padrão 20) e 120 s de duração; o resto fica para a próxima.

### 3.2 EventCodes tratados
| Código | Quando | O que o ACS faz na v1 |
|---|---|---|
| `0 BOOTSTRAP` | CPE nova ou depois de reset de fábrica | Cria/atualiza a CPE, coleta completa (GetParameterNames da árvore + leitura do driver). Fase 2: ZTP/auto-cura |
| `1 BOOT` | Religou (queda de energia, reinício) | Registra evento de reinício, coleta completa |
| `2 PERIODIC` | Check-in periódico | Coleta de rotina (§10) |
| `4 VALUE CHANGE` | Parâmetro com notificação mudou | Atualiza o valor e registra no histórico |
| `6 CONNECTION REQUEST` | Resposta ao "cutucão" | Executa as tarefas pendentes daquela CPE |
| `7 TRANSFER COMPLETE` | Fim de download | Fase 2 (firmware) |
| `8 DIAGNOSTICS COMPLETE` | Ping/Traceroute terminou | Lê o resultado e entrega na tela |
| `M Reboot` | Reinício pedido pelo ACS | Confirma a ação "Reiniciar" |

### 3.3 Payload SOAP
* Cabeçalho com `cwmp:ID` (ex.: `qacs-9f3a…`) para correlacionar pedido e resposta.
* `SetParameterValues` (só diagnóstico na v1): `ParameterList` de `ParameterValueStruct` com `Name` e `Value` (`xsi:type` correto: `xsd:string`, `xsd:unsignedInt`, `xsd:boolean`), escapando `&`, `<`, `>`.
* `ParameterKey` (ex.: `qacs_ping_1042`) para auditoria.
* Parser tolerante: namespaces `cwmp-1-0` a `cwmp-1-4`, prefixos variados, `SOAP-ENV`/`soap`, CPEs que mandam `Content-Length: 0` em vez de corpo vazio, chunked, cookies mal formados. Cada desvio vira caso de teste com o XML real capturado na bancada (§20).

### 3.4 Segurança do endpoint CWMP
* Corpo máximo 512 KB por mensagem (Inform de árvore grande cabe); acima disso `413`.
* Tempo máximo para ler o corpo: 15 s (contra *slowloris*).
* IP de origem fora das redes das CPEs → recusa sem resposta SOAP.
* Falhas de Digest repetidas do mesmo IP → bloqueio temporário (5 min) e contador na tela Sistema.

---

## 4. Decisões de arquitetura de software

### 4.1 Por que ACS próprio e não GenieACS
* **GenieACS** (opção descartada): resolve SOAP, filas e retentativas, mas traz Node.js + MongoDB, e a licença/versão ficaria dividida entre o nosso painel e um motor de terceiros.
* **ACS próprio em Go** (escolhido): stack única com NetQuasar e Central, um binário, licença protegendo tudo. Custo: escrever parser SOAP/XML, Digest, controle de sessão e concorrência (ver §20 para os testes que garantem isso).

### 4.2 Um binário, três papéis
O mesmo binário `quasaracs` roda em três containers, escolhendo o papel por variável:

| Papel (`QACS_ROLE`) | Faz | Escala |
|---|---|---|
| `cwmp` | Recebe as sessões TR-069 na 7547, responde rápido, grava o Inform cru no Redis e pede ao Redis a próxima tarefa da CPE | Leve; aguenta milhares de conexões |
| `api` | Painel web + API REST + Modo Campo + licença (check-in) | 1 instância |
| `worker` | Processa Informs (grava métricas no Postgres), dispara Connection Requests, roda diagnósticos, limpa histórico, alertas, integrações | `replicas` ajustável pela faixa (§18) |

### 4.3 Por que Redis (D5)
* Absorve picos (*thundering herd*): quando a energia volta num bairro, milhares de CPEs mandam `1 BOOT` juntas. O `cwmp` só enfileira e responde; o `worker` grava no Postgres no ritmo dele.
* Guarda o que é volátil: sessões CWMP, travas por CPE, filas de tarefas com TTL, limites de taxa.
* **Postgres é a fonte da verdade.** Se o Redis for perdido, nada importante some: tarefas pendentes são recriadas a partir da tabela `cpe_tasks` (§13).

---

## 5. Infraestrutura: VM, Docker Compose e portas

### 5.1 Requisitos da VM (checados pelo instalador, ação `check`)
Mesmos critérios do NetQuasar (`02-vm-docker-netquasar.md` §2), com tamanhos por faixa:

| Faixa (CPEs) | vCPU | RAM | Disco (SSD) | `worker` replicas |
|---|---|---|---|---|
| até 2.000 | 2 | 4 GB | 40 GB | 1 |
| até 10.000 | 4 | 8 GB | 100 GB | 2 |
| até 25.000 | 6 | 12 GB | 200 GB | 3 |
| até 50.000 | 8 | 16 GB | 400 GB | 4 |

* Debian 12 (Debian ≥ 11 / Ubuntu ≥ 20.04 aceitos), amd64, systemd, kernel ≥ 5.4.
* **VM recomendada.** LXC só com *Nesting*/*keyctl* ligados (aviso forte; mesma regra do NetQuasar).
* Rota para `100.64.0.0/10` testada no `check` (aviso, não para: o provedor pode acertar a rota depois).
* Relógio ≤ 90 s da Central (licença).
* O número de CPEs da faixa vem do cadastro na Central (campo "CPEs previstas") ou é perguntado na instalação manual.

### 5.2 Pasta e arquivos (`/opt/quasaracs`)
| Caminho | Conteúdo | Permissão |
|---|---|---|
| `docker-compose.yml` | serviços (vem dentro do pacote do instalador) | 644 |
| `.env` | senhas do banco/Redis, segredo de sessão, chave de cifra, licença, imagem e versão | 600 |
| `backups/` | dumps do banco (antes de atualizar + diários) | 700 |
| `certs/` | certificados do HTTPS (7547 e painel), se usados | 700 |
| `drivers/` | drivers extras enviados pelo provedor (além dos embutidos) | 750 |
| `/usr/local/bin/quasaracs` | comando de manutenção: `status`, `doctor`, `logs`, `backup`, `backups`, `restart`, `rollback`, `reset-password`, `version` | 755 |
| `/etc/systemd/system/quasaracs-backup.{service,timer}` | backup diário 02:30 (+ até 30 min aleatórios) | 644 |

### 5.3 Serviços (`docker-compose.yml`)
| Serviço | Imagem | Portas publicadas | Redes |
|---|---|---|---|
| `cwmp` | `ghcr.io/<dono>/serveracs:<tag>` (`QACS_ROLE=cwmp`) | `7547/tcp` (e `7548/tcp` se HTTPS) | `acs_public`, `acs_internal` |
| `api` | mesma imagem (`QACS_ROLE=api`) | `${QACS_PANEL_PORT:-8090}/tcp` | `acs_public`, `acs_internal` |
| `worker` | mesma imagem (`QACS_ROLE=worker`), `deploy.replicas` pela faixa | — | `acs_internal` (+ saída para CPEs, ver abaixo) |
| `postgres` | `postgres:16-alpine` (ajuste de memória por faixa) | — | `acs_internal` |
| `redis` | `redis:7-alpine`, `--appendonly yes`, `--requirepass` | — | `acs_internal` |
| `caddy` | `caddy:2-alpine`, **só se** o painel tiver domínio (perfil `https`) | `80`, `443` | `acs_public` |

* `acs_internal` é `internal: true` (sem saída); o `worker` também entra numa rede com saída para alcançar as CPEs (Connection Request) e a Central.
* O Caddy **só** cuida do painel com domínio. A 7547 nunca passa por ele (D7).
* Logs Docker `json-file` 10 MB × 3; todos `restart: unless-stopped`.
* Health: `GET /api/v1/health` (200 sem login) no `api`; `cwmp` e `worker` têm health interno no compose.
* Nome do projeto Docker: `qacs-<pasta>` (não colide com nada instalado à mão).

---

## 6. Instalação, atualização e desinstalação pela Central

### 6.1 Como o projeto entra na Central
* Cadastro na tela **Projetos**: repositório GitHub `Kallebe-Assis/ServerACS` (privado; produto QuasarACS), token cifrado na Central.
* `nq-project.json` na raiz:
```json
{
  "name": "QuasarACS",
  "description": "Servidor ACS TR-069 (métricas de CPEs) para provedores",
  "package": "release",
  "asset": "*installer.tar.gz",
  "version_source": "commits",
  "install": "install.sh",
  "update": "install.sh",
  "uninstall": "uninstall.sh",
  "install_args": "install",
  "update_args": "update",
  "uninstall_args": "",
  "install_dir": "/opt/quasaracs",
  "port": 8090
}
```
* **Dois artefatos por commit** (GitHub Actions):
  1. **Imagem** `ghcr.io/<dono>/serveracs:latest` e `:<sha7>` (e `:<versão>` em tag `v*`), compilada com `LICENSE_ENFORCE=true` e a chave pública da Central embutida.
  2. **Pacote do instalador** `quasaracs-<versão>-installer.tar.gz` na Release `build-<sha7>`: `install.sh`, `uninstall.sh`, `lib.sh`, `docker-compose.yml`, `quasaracs-cli.sh`, `VERSION`. A Central baixa esse pacote e o envia por SSH (o servidor nunca recebe código-fonte).
* O watcher da Central (5 min) cria uma versão por commit (`1.1.0` → `1.1.9` → `1.2.0`) e só publica quando a imagem terminou de compilar.

### 6.2 Ações do `install.sh` (mesmo formato do NetQuasar, `02` §3)
Uso: `bash install.sh <ação>` com as variáveis `NQ_*` da Central (`01-contrato-central.md` §5.1). Marcadores `::step::`, `::ok::`, `::error::`, `::check::`; códigos de saída 0 / 1 / 2.

| Ação | Faz |
|---|---|
| `check` | Verificações (§5.1) sem alterar nada; sai 0 ou 2 |
| `install` (também reinstala) | Verifica → instala Docker se faltar → cria `/opt/quasaracs` → gera `.env` (senhas só na 1.ª vez; reinstalação mantém) → grava licença (`NQ_LICENSE_KEY`, `NQ_CENTRAL_URL`, `NQ_PUBLIC_KEY`) → login no registro, `docker compose pull`, logout → `up -d` → espera `/api/health` até 180 s → aplica nftables → instala comando `quasaracs` e backup diário → `::ok:: Instalação concluída — versão X` |
| `update` | Espaço ≥ 3 GB → **backup do banco antes** (sem backup não atualiza) → guarda a imagem atual como rollback → pull da nova → troca `cwmp`, `api`, `worker` → health → ok; senão **volta a imagem anterior e, se preciso, restaura o banco** e sai 1 |
| `status` | Versão, containers, disco, memória, CPEs online, tamanho da fila, últimas linhas de log (senhas mascaradas) |
| `restart` | `docker compose restart` + health |
| `https` | Liga/reaplica HTTPS do painel (domínio) e/ou da 7547 (certificado) sem trocar a versão |
| `uninstall` (`uninstall.sh`) | 1) **backup**: cópia local de `.env` e compose + pede ao ACS para enviar agora o backup de configuração à Central (§8); 2) **remove**: containers, volumes, redes, imagens do projeto `qacs-<pasta>`, comando, timer, regras nftables, pasta. Não remove o Docker. Exige nome digitado + 2FA na Central |

### 6.3 Variáveis do `.env`
| Variável | Origem | Muda a cada atualização? |
|---|---|---|
| `POSTGRES_PASSWORD`, `REDIS_PASSWORD`, `QACS_SESSION_SECRET`, `QACS_DATA_KEY` | geradas uma vez (`openssl rand`) | não |
| `QACS_LICENSE_KEY`, `QACS_CENTRAL_URL`, `QACS_CENTRAL_PUBKEY` | Central (`NQ_*`) | só se vier valor novo |
| `QACS_IMAGE`, `QACS_VERSION`, `QACS_PREV_IMAGE`, `QACS_PREV_VERSION` | Central | sim |
| `QACS_PANEL_PORT`, `QACS_CWMP_PORT`, `QACS_TIER`, `QACS_WORKERS` | Central / faixa | sim |
| `QACS_CPE_NETWORKS` | instalação (padrão `100.64.0.0/10`), editável no painel | não |

### 6.4 Dependência na Central: imagem privada para projeto
Hoje a Central só envia o token de leitura do registro (`NQ_REG_TOKEN`) para o NetQuasar (instalador embutido). Projetos (`kind=system`) **não recebem segredos de registro** (divergência **D-06** em `07-divergencias.md`). Para o QuasarACS usar imagem privada no ghcr.io é preciso **uma das duas**:
* **(recomendado)** implementar a D-06: a Central passa `NQ_REG_TOKEN` (e `NQ_REG_HOST`) também para projetos marcados "imagem Docker privada";
* ou publicar a imagem como **pública** (o código continua protegido pela licença compilada, mas qualquer um baixa a imagem).

---

## 7. Licença pela Central

### 7.1 Como funciona (contrato §12)
* Na instalação/atualização a Central entrega `NQ_LICENSE_KEY`, `NQ_CENTRAL_URL`, `NQ_PUBLIC_KEY`; o instalador grava em `QACS_LICENSE_KEY`, `QACS_CENTRAL_URL`, `QACS_CENTRAL_PUBKEY`. Se não vier (atualização manual), mantém o que já tinha.
* O serviço `api` faz `POST {central}/agent/v1/check` na inicialização e a cada `check_every` (300 s; 60 s enquanto falhar), assinado com HMAC (`X-NQ-Key-Id`, `X-NQ-Timestamp`, `X-NQ-Nonce`, `X-NQ-Signature`).
* Corpo: `project: "QuasarACS"`, `install_id` (32 hex, arquivo na pasta de dados), `hostname`, `version`, `hw` (cpu, memória, disco, SO, kernel) **e `metrics` (§7.4)**.
* Resposta assinada Ed25519; só é aceita se assinatura, `key_id`, `nonce` e `project` conferem. Guarda a última resposta válida (`license-state.json`, 600) e vale até `valid_until` (+72 h) sem contato.
* A chave fica presa à máquina (`install_id`) por projeto: o QuasarACS e um NetQuasar no mesmo servidor não se atrapalham.

### 7.2 Regras de decisão (Central)
* Liberado ⇔ cliente `active` **e** servidor `active`. Bloquear cliente ou servidor na Central bloqueia o QuasarACS.
* Chave usada em outra máquina → "Esta chave de licença já está em uso em outro servidor".
* Faturas vencidas → só aviso (`notice`) no topo do painel.

### 7.3 O que acontece quando bloqueia (D10)
| Parte | Com licença | Bloqueado |
|---|---|---|
| `cwmp` (Informs das CPEs) | normal | **continua respondendo** (`InformResponse` e encerra), sem tarefas novas. O assinante não sente nada |
| Coleta de métricas | normal | **para de gravar** histórico novo (só atualiza "último contato") |
| Painel / API | normal | `403 {"error":"license_blocked","reason":"…"}` em tudo, menos `GET /api/v1/health`, `GET /api/v1/setup/status`, `GET /api/v1/license/status`, `POST /api/v1/license/refresh` |
| Interface | normal | Tela "Acesso bloqueado" com o motivo e o botão *Verificar novamente* |
| Ações, integrações, alertas | normal | param |
| Pacote oficial sem chave | — | **bloqueado** (`Enforce=true`). Em desenvolvimento, sem `Enforce`, a licença fica desligada |

### 7.4 Métricas no check-in (D13)
Campo extra `metrics` (a Central guarda o último e mostra no servidor):
```json
{"cpes_total": 3120, "cpes_online": 2984, "cpes_offline": 136, "cpes_critical_rx": 41,
 "cpes_unlinked": 12, "informs_per_min": 214, "queue_pending": 3, "workers": 2,
 "drivers_version": "1.2.0", "disk_used_pct": 38, "db_size_bytes": 8123456789,
 "oldest_metric_day": "2026-11-16"}
```
Uso na Central: tela do servidor (cartão "QuasarACS"), futuro plano por faixa de CPEs. **Por enquanto sem limite (D33):** a Central só mostra os números; nada é bloqueado nem avisado por quantidade.

---

## 8. Backups

| O quê | Para onde | Quando | Retenção |
|---|---|---|---|
| **Configuração** (usuários e perfis, configurações, credenciais ACS cifradas, redes das CPEs, vínculos manuais, alertas, drivers enviados) | **Central** (`POST /agent/v1/config-backup`, mesmo formato do NetQuasar, cifrado com chave derivada da licença) | diário + antes de desinstalar + botão "Enviar agora" | 30 na Central |
| **Banco completo** (`pg_dump -Fc`) | local `/opt/quasaracs/backups/` | antes de toda atualização + diário 02:30 | 10 manuais + 7 diários |
| **Banco completo** | **B2 / S3 / R2** configurado pelo provedor (tela Configurações → Backup) | diário, depois do local | 30 dias (ciclo de vida no bucket) |

* Redis **não** entra no backup (é volátil; §4.3).
* O histórico de métricas é grande (§18.3): o provedor pode marcar "backup externo sem histórico de métricas" para economizar.
* Restaurar: configuração pela Central (Importar no painel, como no NetQuasar); banco completo pelo comando `quasaracs backups` / `rollback`.

---

## 9. Usuários, acesso e permissões

### 9.1 Primeiro acesso (D19)
* Depois da instalação, o painel abre o **assistente**: nome do provedor, criar o administrador (nome, e-mail, senha forte), fuso horário, redes das CPEs, usuário/senha ACS padrão (o que as CPEs usam), número previsto de CPEs.
* Enquanto o assistente não termina, a API só responde `GET /api/v1/setup/status` e `POST /api/v1/setup`.
* Senha esquecida: `quasaracs reset-password <email>` no servidor (pela Central: Terminal/Ferramentas).

### 9.2 Login (D15)
* Usuários próprios (e-mail + senha, bcrypt), sessão por cookie HttpOnly, expira em 12 h sem uso.
* **2FA TOTP** opcional por usuário; o admin pode **obrigar** 2FA para perfis escolhidos. Lembrar o navegador por 24 h (como a Central).
* Proteção: limite de tentativas por IP e por usuário, bloqueio temporário, log de login (IP real, navegador).

### 9.3 Perfis prontos + permissões por ação (D16)
| Permissão | Admin | Engenharia (N2) | Suporte (N1) | Técnico de campo | Somente leitura |
|---|:-:|:-:|:-:|:-:|:-:|
| `cpes.view` (inventário, detalhes, histórico) | ✔ | ✔ | ✔ | só pela busca do Modo Campo | ✔ |
| `cpes.sync` (Sincronizar agora) | ✔ | ✔ | ✔ | ✔ | — |
| `cpes.diagnostics` (Ping/Traceroute) | ✔ | ✔ | ✔ | ✔ | — |
| `cpes.reboot` (Reiniciar) | ✔ | ✔ | ✔ | — | — |
| `cpes.link` (vincular/desvincular assinante) | ✔ | ✔ | ✔ | ✔ | — |
| `cpes.secrets.view` (ver senha Wi-Fi/PPPoE lida) | ✔ | ✔ | — | — | — |
| `cpes.tree` (árvore TR-069 crua, leitura) | ✔ | ✔ | — | — | — |
| `cpes.delete` (apagar CPE do inventário) | ✔ | ✔ | — | — | — |
| `drivers.manage` | ✔ | ✔ | — | — | — |
| `alerts.manage` | ✔ | ✔ | — | — | — |
| `field.use` (Modo Campo) | ✔ | ✔ | ✔ | ✔ | — |
| `users.manage` | ✔ | — | — | — | — |
| `settings.manage` (redes, credenciais ACS, HTTPS, integrações) | ✔ | — | — | — | — |
| `backups.manage` | ✔ | — | — | — | — |
| `audit.view` | ✔ | ✔ | — | — | — |

* O admin pode criar perfis novos copiando um pronto e marcando/desmarcando permissões.
* Fase 2 acrescenta: `cpes.wifi.write`, `cpes.pppoe.write`, `cpes.tree.write` (SuperAdmin + confirmação dupla), `firmware.manage`, `ztp.manage`.

### 9.4 Modo Campo (D17)
* Rota `/campo`, tela feita para celular. Login com usuário perfil **Técnico de campo** (2FA opcional; sessão de 12 h).
* O técnico digita ou lê (câmera, código de barras/QR da etiqueta) o **serial** ou digita o **login PPPoE** e vê: se a CPE já chegou ao ACS, último contato, sinal óptico RX/TX (com semáforo), PPPoE conectado e IP, Wi-Fi (SSIDs e canal) e o botão **Testar conexão** (Sincronizar agora + Ping 8.8.8.8). Pode vincular a CPE ao assinante se estiver "Sem vínculo".
* Tudo que o técnico faz vai para a auditoria com o nome dele.

### 9.5 Acesso ao painel (D18)
* Padrão: `http://<ip-interno>:8090` (rede do provedor).
* Com domínio: o instalador liga o Caddy com Let's Encrypt (`https://acs.provedor.com.br`), necessário para o Modo Campo funcionar no celular na rua sem VPN.
* Lista de IPs permitidos no painel (opcional) em Configurações.

### 9.6 Auditoria
* Toda ação de usuário (login, ações nas CPEs, vínculos, mudanças de configuração e de usuários) vai para `audit_logs` com quem, quando, IP, antes/depois. Retenção **30 dias** (configurável, D32).
* Ver senha lida da CPE também é auditado.

---

## 10. Coleta de métricas (núcleo da v1)

### 10.1 Como a coleta acontece
1. **Inform** traz alguns parâmetros sempre (fabricante, modelo, firmware, IP de conexão, ConnectionRequestURL…).
2. Na mesma sessão o ACS manda **`GetParameterValues`** com a lista do **driver** do modelo (§14), dividida em lotes (padrão 50 parâmetros por RPC; alguns modelos travam com listas grandes).
3. Partes pesadas (tabela de hosts, árvore inteira) só a cada **N** Informs (padrão: hosts a cada 2, árvore completa só no BOOTSTRAP/BOOT ou quando o usuário pede).
4. O `worker` normaliza (transformações do driver), grava o **estado atual** em `cpes` e uma linha no **histórico** `cpe_metrics` (§13).

### 10.2 Métricas coletadas (conjunto completo, D21)
| Grupo | Métricas | Observação |
|---|---|---|
| Identificação | fabricante, OUI, modelo (ProductClass), serial, MAC WAN, versão de hardware e firmware, modelo de dados (TR-098/TR-181) | |
| Disponibilidade | último Inform, online/offline, uptime da CPE, motivo do último boot (EventCode), nº de reinícios em 24 h | Offline = sem Inform há mais de 1,1 × intervalo + 60 s |
| Óptico (ONU/ONT) | RX, TX (dBm), temperatura (°C), tensão, corrente do laser | Só em ONT; normalizado para dBm (§14.3) |
| PPPoE / WAN | login PPPoE, status, uptime PPPoE, IPv4 (CGNAT), gateway, DNS, MTU, IPv6 (endereço e prefixo PD), nº de quedas PPPoE em 24 h | O login PPPoE identifica o assinante (§12) |
| Wi-Fi (2,4 e 5 GHz) | SSID, canal, largura, padrão (n/ac/ax), potência, segurança, nº de clientes, ruído quando houver | Senha lida e cifrada; ver só com `cpes.secrets.view` |
| Hosts conectados | nome, MAC, IP, interface (cabo / 2,4 / 5), RSSI, ativo | Tabela atual + contagem no histórico |
| Recursos | CPU %, memória %, tráfego WAN (bytes in/out, para taxa média) | Quando o modelo expõe |
| LAN | IP da LAN, faixa DHCP, nº de leases | |

### 10.3 Intervalo de coleta
* **O ACS grava o intervalo (D30).** É uma das **duas** escritas de configuração da v1 (a outra são as credenciais de Connection Request, §2.3): `PeriodicInformEnable=1` e `PeriodicInformInterval` (TR-098: `InternetGatewayDevice.ManagementServer.*`; TR-181: `Device.ManagementServer.*`).
* Valor pela faixa (§18.2): 900 s até 10.000 CPEs, 1.200–1.800 s até 25.000, 1.800 s até 50.000; editável em Configurações → Coleta.
* **Jitter por CPE:** cada CPE recebe o valor base ± 7 % (ex.: 840–960 s para 900 s), sorteado uma vez e guardado, para as CPEs não sincronizarem entre si.
* Quando grava: no primeiro contato (`0 BOOTSTRAP`/`1 BOOT`) e sempre que o valor lido for diferente do desejado. Pode ser desligado ("respeitar o intervalo da CPE").
* Auditoria: `actor_type=system`, ação `set_inform_interval`, valor antigo e novo.
* Se a CPE recusar (SOAP Fault), o ACS não insiste no mesmo dia e marca "intervalo não aceito" no driver/modelo.

### 10.4 Alertas (v1)
| Alerta | Regra padrão (editável) |
|---|---|
| Sinal crítico | RX < −27 dBm (ou > −8 dBm, saturação) |
| Degradação de sinal | RX caiu mais de 3 dB em 24 h |
| CPE reiniciando | ≥ 3 boots em 1 h |
| PPPoE instável | ≥ 5 quedas em 1 h |
| Queda em massa | > 30 CPEs (ou > 20 % de uma OLT/PON, se houver NetQuasar) sem Inform em 5 min → **um** alerta agrupado, não um por CPE |
| Temperatura alta | > 70 °C |

Alertas aparecem no painel (sino + tela Alertas) e, com NetQuasar integrado, no NetQuasar (§17.2).

### 10.5 Retenção (D22)
* `cpe_metrics`: **30 dias com todas as leituras**, partição por dia; a partição de 31 dias atrás é apagada (`DROP`, instantâneo).
* `cpe_events` (boots, quedas, mudanças): 30 dias.
* Hosts: só o estado atual + primeira/última vez visto (30 dias, D32).
* XML cru de Inform **não** é guardado (só para depuração ligada por CPE, 24 h).

---

## 11. Ações leves da v1

| Ação | Como | Permissão | TTL na fila |
|---|---|---|---|
| **Sincronizar agora** | Connection Request → sessão → coleta completa | `cpes.sync` | 5 min |
| **Ping** a partir da CPE | `SetParameterValues` em `IPPingDiagnostics` (`Host`, `NumberOfRepetitions`, `DiagnosticsState=Requested`) → espera `8 DIAGNOSTICS COMPLETE` → `GetParameterValues` do resultado (mín/méd/máx, perdas) | `cpes.diagnostics` | 120 s |
| **Traceroute** | `TraceRouteDiagnostics` (TR-098) / `Device.IP.Diagnostics.TraceRoute` (TR-181), mesmo fluxo | `cpes.diagnostics` | 120 s |
| **Reiniciar** | RPC `Reboot` (com confirmação na tela) → confirma com evento `M Reboot` + `1 BOOT` | `cpes.reboot` | 30 min |

* Se o Connection Request falhar (CPE offline, sem rota, 401), a ação **fica na fila** até o próximo Inform ou até o TTL; a tela mostra "na fila" com contagem regressiva.
* **Deduplicação:** pedir "Sincronizar agora" 5 vezes = 1 tarefa. Ping novo substitui ping pendente.
* Trava por CPE no Redis (30 s): dois workers nunca cutucam a mesma CPE ao mesmo tempo.
* Ação em massa na v1: só "Sincronizar agora" para uma lista filtrada (máx. 500 por vez, ritmo limitado).

---

## 12. Vínculo CPE ↔ assinante

* **Automático pelo login PPPoE lido da CPE (D23):** o login (`WANPPPConnection.Username` / `Device.PPP.Interface.{i}.Username`) vira o identificador do assinante. Domínio (`@provedor`) é ignorado para comparar (mesma regra do NetQuasar).
* Mesmo login em duas CPEs ao mesmo tempo → as duas aparecem no assinante com aviso "login em mais de um aparelho".
* Troca de aparelho: a CPE nova com o mesmo login passa a ser a "atual" do assinante; a antiga fica como "anterior" (histórico preservado). Fase 2: herdar Wi-Fi (§19.3).
* **Sem PPPoE** (CPE em bridge, IPoE, IP fixo): fica **"Sem vínculo"**. Suporte ou técnico vincula à mão (login ou nome/código do cliente).
* Nome do cliente: v1 só o que for digitado à mão ou vier do NetQuasar (que já conhece o login no BNG e, se tiver, o HubSoft). Com ERP (fase 2), nome e contrato vêm do ERP.

---

## 13. Banco de dados (PostgreSQL) e filas (Redis)

### 13.1 Tabelas principais
* **`cpes`** (estado atual): `id` UUID PK, `serial_number` UNIQUE, `oui`, `manufacturer`, `product_class`, `hardware_version`, `software_version`, `data_model` (`tr098`/`tr181`), `driver_id` FK, `mac_wan`, `pppoe_username` (index, sem domínio em `pppoe_base`), `subscriber_id` FK nulo, `link_source` (`pppoe_auto`/`manual`/`erp`), `cgnat_ip` INET, `ipv6_prefix` CIDR, `connection_request_url`, `conn_req_user`, `conn_req_pass_enc`, `rx_power`, `tx_power`, `temperature`, `uptime_s`, `pppoe_uptime_s`, `wifi` JSONB (por banda, senha cifrada), `lan` JSONB, `resources` JSONB, `last_inform_at`, `last_boot_at`, `inform_interval_s`, `status` (`online`/`offline`/`critical_signal`/`unlinked`), `first_seen_at`, `updated_at`.
* **`subscribers`**: `id`, `pppoe_base` UNIQUE, `name`, `code` (contrato), `source` (`manual`/`netquasar`/`erp`), `notes`, `current_cpe_id`.
* **`cpe_metrics`** (histórico, **particionada por dia**, 30 dias): `cpe_id`, `ts`, `rx_power`, `tx_power`, `temperature`, `uptime_s`, `pppoe_up` BOOL, `wifi_clients_24`, `wifi_clients_5`, `hosts_total`, `cpu_pct`, `mem_pct`, `wan_rx_bytes`, `wan_tx_bytes`. Colunas numéricas compactas (`real`/`smallint`), sem JSON, para caber 50.000 CPEs (§18.3). Índice `(cpe_id, ts)` por partição (BRIN em `ts`).
* **`cpe_events`** (30 dias): `cpe_id`, `ts`, `type` (`boot`/`bootstrap`/`offline`/`online`/`pppoe_down`/`pppoe_up`/`value_change`/`reboot_requested`…), `detail` JSONB.
* **`cpe_hosts`**: `cpe_id`, `mac`, `hostname`, `ip`, `interface` (`ethernet`/`wifi_24`/`wifi_5`), `rssi_dbm`, `active`, `first_seen_at`, `last_seen_at`.
* **`cpe_tasks`** (espelho durável da fila): `id`, `cpe_id`, `type` (`sync`/`ping`/`traceroute`/`reboot`), `params` JSONB, `status` (`queued`/`running`/`done`/`failed`/`expired`), `result` JSONB, `error_code`, `requested_by`, `expires_at`, `created_at`, `finished_at`.
* **`device_drivers`**: `id`, `manufacturer`, `product_class` (padrão com curinga), `data_model`, `parameter_map` JSONB, `transforms` JSONB, `version`, `source` (`builtin`/`upload`).
* **`alerts`** / **`alert_rules`**: regras editáveis e ocorrências (abertura, fechamento, agrupamento).
* **`users`**, **`roles`**, **`role_permissions`**, **`sessions`**, **`totp`**: login e permissões (§9).
* **`settings`**: chave/valor (redes das CPEs, credenciais ACS cifradas, HTTPS, integrações, retenções).
* **`audit_logs`** (30 dias): `id` BIGSERIAL, `actor_type` (`user`/`system`/`central`/`netquasar`), `actor_name`, `ip`, `action`, `cpe_id` nulo, `old_value` JSONB, `new_value` JSONB, `status`, `error_detail`, `created_at`.
* Fase 2: `firmwares`, `presets`, `ztp_rules`, `erp_links`.

Migrações numeradas embutidas no binário (rodam no início do `api`, com trava).

### 13.2 Redis
| Chave | Tipo | Uso | TTL |
|---|---|---|---|
| `qacs:inform` | Stream | Informs crus vindos do `cwmp` para o `worker` (grupo de consumidores) | trim em 100.000 |
| `qacs:tasks:{serial}` | Sorted set | tarefas pendentes da CPE (prioridade: 1 diagnóstico, 2 sync, 3 reboot) | o da tarefa |
| `qacs:lock:{serial}` | String | trava de Connection Request/sessão | 30 s |
| `qacs:sess:{sid}` | Hash | estado da sessão CWMP | 60 s |
| `qacs:rate:{ip}` | Contador | limite de Informs/falhas por IP | 60 s |
| `qacs:cr:{serial}` | String | último Connection Request (evita cutucar de novo em < 10 s) | 10 s |

Se o Redis reiniciar vazio: o `worker` recria `qacs:tasks:*` a partir de `cpe_tasks` com `status=queued`.

### 13.3 Estimativa de disco do histórico (30 dias, todas as leituras)
Linha de `cpe_metrics` ≈ 120 bytes + índice ≈ 160 bytes.

| CPEs | Intervalo | Linhas/dia | 30 dias (aprox.) |
|---|---|---|---|
| 3.000 | 15 min | 288 mil | ~1,4 GB |
| 10.000 | 15 min | 960 mil | ~4,6 GB |
| 50.000 | 15 min | 4,8 milhões | ~23 GB |
| 50.000 | 30 min | 2,4 milhões | ~12 GB |

Guarda de disco (igual QuasarLogs/NetQuasar): acima de 85 % de uso o ACS para de gravar histórico novo (o estado atual continua), alerta no painel e no check-in, e volta sozinho abaixo de 80 %.

---

## 14. Drivers de equipamentos (TR-098 × TR-181)

### 14.1 Modelos de dados
* **TR-098 (`InternetGatewayDevice.`):** maioria das ONTs GPON (ZTE F660/F670L, VSOL, Huawei, FiberHome, muitas Unee).
* **TR-181 (`Device.`):** roteadores Wi-Fi 5/6 (TP-Link, Mercusys, Intelbras, Tenda, D-Link…) e ONTs novas.
* O ACS detecta pelo nome raiz no Inform e escolhe o driver por `manufacturer` + `product_class` (com curinga e por versão de firmware quando necessário).

### 14.2 Driver = arquivo JSON
Traduz caminhos do fabricante em chaves padronizadas (`rx_power`, `tx_power`, `temperature`, `pppoe_user`, `pppoe_status`, `pppoe_uptime`, `external_ip`, `ipv6_prefix`, `wifi_24_ssid`, `wifi_24_channel`, `wifi_24_clients`, `wifi_5_*`, `hosts_table`, `cpu`, `memory`, `wan_bytes_rx/tx`, `ping_*`, `traceroute_*`). Exemplo de caminho específico: `InternetGatewayDevice.WANDevice.1.X_ZTE-COM_WANPONInterfaceConfig.RXPower`.

* **Embutidos** no binário (versão `DRIVERS_VERSION` própria) + **enviados** pelo provedor na tela Drivers (validados antes de aplicar). Driver novo vale no próximo Inform, sem reiniciar nada.
* **Driver genérico** para modelos sem driver: lê só o padrão TR-098/TR-181 (uptime, firmware, WAN, PPPoE, Wi-Fi básico) e marca "modelo não homologado".
* Ferramenta de homologação (Engenharia): botão "Ler árvore completa" + "Sugerir driver" que procura na árvore os nomes conhecidos (RXPower, OpticalSignalLevel, Username…) e monta um rascunho.

### 14.3 Normalização (`transforms`)
* Óptico em 0,01 dBm (`-1950` → `-19,50 dBm`), em 0,1 dBm, em µW / mW (`10·log10(mW)`), ou string com unidade.
* Temperatura em 1/256 °C em alguns modelos.
* Valores impossíveis (ex.: RX = 0 ou −40 sem link) viram "sem leitura", não "sinal ótimo".

### 14.4 Cobertura ampla de modelos (D29)
O QuasarACS vai para provedores com parques diferentes, então **não pode depender dos modelos de uma rede só**. Estratégia em três camadas:

1. **Driver genérico por modelo de dados** (TR-098 e TR-181): lê tudo o que é padrão (identificação, uptime, WAN, PPPoE, Wi-Fi, hosts, diagnósticos). Qualquer CPE com TR-069 já aparece com dados úteis, mesmo sem driver próprio.
2. **Drivers por família**, escolhidos por fabricante + padrão de `ProductClass` (curinga/regex) + faixa de firmware. Uma família cobre vários modelos parecidos (ex.: toda a linha AC1200/AX1500/AX1800/AX3000 de um fabricante costuma usar a mesma árvore, mudando só as extensões `X_<fabricante>_…`).
3. **Overrides por modelo/firmware** só onde a família não basta (ex.: caminho do RX óptico diferente numa versão).

**Biblioteca embutida desde a v1** — roteadores e ONTs de **2015 em diante**, das marcas mais comuns em provedores brasileiros:

| Tipo | Marcas / famílias (lista inicial, crescer com o tempo) |
|---|---|
| Roteadores Wi-Fi (TR-181 / TR-098) | TP-Link (Archer, EC, EX, XX, Deco), Mercusys (MR, MB, Halo), Intelbras (linhas W4/W5/W6, RF/RX/Action, Twibi), Tenda, D-Link, Multilaser/Elsys, Huawei (WS/AX), Xiaomi (onde houver TR-069) |
| ONUs/ONTs GPON/EPON (TR-098 na maioria) | ZTE (F6xx, F66xx, F67xx), Huawei (HG8xxx, EG8xxx), Nokia/Alcatel (G-xxx), FiberHome (AN5506, HG6xxx), VSOL (V2801, HG32x…), Unee, Intelbras (ONT/ONU 110/121/142, WiFiber), Parks (Fiberlink), Datacom (DM985), TP-Link (XC/XZ), Multilaser/Elsys |
| Equipamentos Wi-Fi 6 / AX | AX1500, AX1800, AX3000 e superiores das marcas acima (TR-181) |

* Cada driver traz: `manufacturer`/`oui`, padrão de `ProductClass`, faixa de firmware, modelo de dados, mapa de parâmetros, `transforms`, limites conhecidos (máx. parâmetros por RPC, Digest × Basic, suporta Ping/Traceroute?, aceita mudar intervalo?) e **status**: `homologado` (testado em bancada), `comunidade` (montado por documentação/árvore real de terceiros) ou `genérico`.
* **Importação de drivers:** tela Drivers aceita **pacote** (`.zip` com vários JSON) e arquivo avulso; valida contra o esquema, mostra o que muda e aplica sem reiniciar. Exportar um driver ou o pacote inteiro (para levar a outro provedor ou enviar à Origem).
* **Pacote de drivers versionado** (`DRIVERS_VERSION`) atualizado junto com o sistema pela Central; drivers enviados pelo provedor têm prioridade e não são apagados na atualização.
* **Aprender com a rede:** quando aparece um modelo sem driver, o ACS guarda a árvore (uma vez por modelo/firmware), lista em "Modelos não homologados" com a quantidade de CPEs e oferece **"Sugerir driver"** (procura RXPower, OpticalSignalLevel, Username, SSID, AssociatedDevice… e monta um rascunho para a Engenharia revisar).
* **Telemetria de cobertura** no check-in da Central (opcional): quais `manufacturer/ProductClass/firmware` aparecem sem driver em cada cliente, para a Origem priorizar novos drivers.

### 14.5 Bancada
Antes de lançar, testar pelo menos **um roteador e uma ONT de cada marca principal da biblioteca** (§20.2): Inform completo, árvore (`GetParameterNames` raiz), Ping/Traceroute, Reboot e gravação do intervalo; cada resposta real vira caso de teste no repositório. Drivers montados só por documentação ficam marcados `comunidade` até passar pela bancada.
---

## 15. Telas e UI/UX

Interface no mesmo estilo visual do NetQuasar/QuasarLogs (kit visual: cabeçalho com ícone, abas, KPIs), PT-BR, tema claro/escuro, busca universal `Ctrl+K`.

### 15.1 Assistente de primeiro acesso
Ver §9.1.

### 15.2 Painel inicial (Dashboard)
KPIs: Total de CPEs, Online, Offline, Sinal crítico, Sem vínculo, Informs/min, Tarefas na fila. Gráficos: online × tempo (24 h), distribuição de RX, top 10 CPEs que mais reiniciam, modelos/firmwares. Alertas abertos.

### 15.3 Inventário de CPEs
* **Busca unificada:** nome do cliente, login PPPoE, serial, MAC, IP CGNAT.
* Filtros: status, fabricante/modelo, firmware, sinal (faixas), sem vínculo, não homologado, última vez visto.
* Tabela paginada: status, cliente/PPPoE, fabricante/modelo, RX (semáforo), uptime, último contato, botão **Abrir**.
* Exportar CSV.

### 15.4 Detalhes da CPE / assinante
* **Cabeçalho fixo:** cliente, login PPPoE, modelo/serial, status, último contato e botões **Sincronizar agora**, **Reiniciar** (confirmação), **Vincular** (se sem vínculo).
* **Aba Visão geral:** medidores RX/TX e temperatura; uptime da CPE × uptime PPPoE; WAN (IPv4 CGNAT, IPv6/PD, gateway, DNS); Wi-Fi por banda (SSID, canal, largura, clientes; senha oculta com "revelar" se tiver permissão); recursos.
* **Aba Dispositivos conectados:** host, MAC, IP, interface (cabo / 2,4 / 5), RSSI.
* **Aba Gráficos (30 dias):** RX/TX, temperatura, clientes Wi-Fi, hosts, tráfego WAN, reinícios e quedas PPPoE marcados na linha do tempo.
* **Aba Testes:** Ping e Traceroute a partir da CPE (destino, repetições), resultado com mín/méd/máx e perda; histórico dos testes.
* **Aba Histórico:** eventos TR-069 (boots, quedas, mudanças) e ações feitas por usuários.
* **Aba Árvore TR-069 (Engenharia):** explorador hierárquico com busca, **só leitura** na v1.

### 15.5 Sem vínculo
Lista das CPEs "Sem vínculo" com modelo, serial, IP, primeiro contato e botão **Vincular** (busca login/cliente).

### 15.6 Alertas
Abertos/fechados, filtro por tipo, regras editáveis (§10.4).

### 15.7 Drivers e modelos (Engenharia)
Modelos vistos na rede (quantidade, homologado/comunidade/genérico), drivers embutidos e enviados, versão do pacote de drivers, **importar/exportar pacote de drivers**, ferramenta "Sugerir driver", lista "Modelos não homologados".

### 15.8 Modo Campo (`/campo`)
Ver §9.4.

### 15.9 Usuários e perfis
Usuários (criar, desativar, forçar 2FA, redefinir senha), perfis com a grade de permissões (§9.3), sessões ativas.

### 15.10 Configurações
* **Rede:** redes das CPEs (filtro da 7547), porta CWMP, HTTPS da 7547 (certificado), domínio/HTTPS do painel, IPs permitidos no painel.
* **Credenciais ACS:** pares usuário/senha que as CPEs usam; credencial padrão de Connection Request.
* **Coleta:** lote de parâmetros por RPC, frequência da tabela de hosts, limites de sessão.
* **Retenção:** histórico de métricas, hosts e auditoria (30 dias cada).
* **Backup:** destino B2/S3/R2, "enviar à Central agora", lista de backups.
* **Integrações:** NetQuasar (§17.2). Fase 2: ERP, WhatsApp.

### 15.11 Sistema
Versão e commit, licença (cliente, plano, válida até, último check-in, *Verificar agora*), saúde dos serviços (cwmp, api, workers, Postgres, Redis), Informs/min, fila, disco, guarda de disco, log recente.

### 15.12 Auditoria
Filtro por usuário, ação, CPE e período.

### 15.13 Acesso bloqueado
Tela única quando a licença bloqueia (§7.3).

### 15.14 Adoção das CPEs
* Valores para configurar as CPEs (URL do ACS HTTP/HTTPS, usuário/senha ACS, intervalo, usuário/senha de Connection Request), com botão copiar e QR Code.
* Guia passo a passo por marca (com imagens opcionais enviadas pelo provedor).
* Progresso: CPEs adotadas × esperadas, gráfico por dia, últimas CPEs que chegaram, logins PPPoE ativos ainda sem CPE no ACS (com NetQuasar).

---

## 16. Catálogo de erros e mensagens

| Código | Causa técnica | Mensagem na tela | Ação automática |
|---|---|---|---|
| `ERR_CPE_UNREACHABLE` | Timeout no Connection Request (CPE desligada, sem fibra, sem rota CGNAT) | **"Roteador sem resposta agora. O pedido ficou na fila e será feito quando ele se conectar de novo."** | Tarefa fica até o TTL; roda no próximo Inform |
| `ERR_CONN_REQ_AUTH` | `401` no Connection Request (credencial diferente da cadastrada) | **"O roteador recusou a autenticação do ACS. O pedido será feito no próximo contato automático (até N min)."** | Marca a CPE "credencial de CR divergente" para a Engenharia |
| `ERR_CONN_REQ_NO_URL` | CPE nunca informou `ConnectionRequestURL` ou é IP privado inalcançável | **"Este roteador não aceita chamada imediata. O pedido será feito no próximo contato automático."** | Só fila |
| `ERR_CWMP_9002` | Internal error na CPE | **"O roteador teve um erro interno ao executar. Tente de novo em alguns minutos."** | Uma nova tentativa automática |
| `ERR_CWMP_9003` | Invalid arguments | **"O roteador recusou os parâmetros do teste. Confira o destino do Ping/Traceroute."** | — |
| `ERR_CWMP_9005` | Invalid parameter name (caminho não existe no firmware) | **"Este recurso não existe na versão de firmware deste roteador."** | Registra para ajuste do driver |
| `ERR_DRIVER_NOT_FOUND` | Modelo sem driver | **"Modelo ainda não homologado. Mostrando só os dados básicos."** | Driver genérico; aparece em Drivers como não homologado |
| `ERR_DIAG_TIMEOUT` | Sem `8 DIAGNOSTICS COMPLETE` em 120 s | **"O roteador não devolveu o resultado do teste a tempo."** | Tarefa `expired` |
| `ERR_QUEUE_FULL` | Fila acima do limite da faixa | **"Muitos pedidos ao mesmo tempo. Aguarde alguns segundos."** | Recusa ação em massa nova |
| `ERR_DISK_GUARD` | Disco > 85 % | **"Histórico pausado por falta de espaço em disco."** (aviso no topo) | Para histórico; alerta; volta < 80 % |
| `license_blocked` | Licença bloqueada | **"Acesso bloqueado: <motivo>"** | §7.3 |

Fase 2 acrescenta `ERR_ERP_SYNC_FAIL` (retry 1 m, 3 m, 5 m), erros de escrita de Wi-Fi (validação de senha 8–63 caracteres sem acento antes da fila) e de firmware.

---

## 17. Integrações (Central, NetQuasar, ERP, WhatsApp)

### 17.1 Central NQ
| O quê | Como |
|---|---|
| Instalar / atualizar / desinstalar / status / check | SSH + scripts (§6), D12 |
| Licença + métricas | Check-in `/agent/v1/check` (§7) |
| Backup de configuração | `/agent/v1/config-backup` (§8) |
| Logs | ação `status` (últimas linhas) e Terminal da Central |

Não existe API de sistema no ACS (nada de `/api/v1/system/update` com token, como estava no roteiro antigo).

### 17.2 NetQuasar (opcional, nos dois sentidos, D25)
Configurada em Configurações → Integrações → NetQuasar (URL + segredo compartilhado, HMAC, igual ao webhook de equipamentos).

**ACS → NetQuasar**
* **Dados da CPE na tela da ONU / PPPoE do NetQuasar:** o NetQuasar consulta `GET /api/v1/integrations/netquasar/cpe?pppoe=…|serial=…` (assinado) e mostra RX/TX do ponto de vista da CPE, Wi-Fi, hosts, uptime e o botão **Abrir no QuasarACS** (link profundo `…/cpe/redirect?pppoe=<login>`).
* **Alertas:** sinal crítico, degradação de 3 dB/24 h, CPE reiniciando e queda em massa são enviados ao NetQuasar (`POST` webhook assinado) e aparecem nos Alertas dele.

**NetQuasar → ACS**
* **Status das OLTs/PONs:** o ACS consulta o NetQuasar quando muitas CPEs somem ao mesmo tempo; se a OLT/PON caiu, abre **um** alerta "Queda na PON X" e suprime os alertas individuais.
* **Nome do assinante:** pelo login PPPoE, o NetQuasar devolve o nome que ele já conhece (BNG/HubSoft), preenchendo `subscribers.name` com `source=netquasar`.

Sem NetQuasar configurado, o ACS funciona igual, só sem esses extras.

### 17.3 ERP (Fase 2, D24)
* Adaptador por ERP (interface única): **HubSoft** primeiro (é o da Origem), **IXC Soft** depois.
* Busca do contrato pelo serial GPON e pelo login PPPoE; nome, contrato e plano do cliente.
* Webhooks `/api/v1/webhooks/erp`: `contract.activated`, `contract.equipment_changed` (troca de aparelho), `contract.suspended`.
* Botão na ficha do cliente do ERP abrindo `https://acs.provedor/cpe/redirect?pppoe={login}`.

### 17.4 WhatsApp (Fase 2, D26)
Envio da nova senha do Wi-Fi com SSID, senha e imagem PNG do QR Code (`WIFI:T:WPA;S:<rede>;P:<senha>;;`) por API configurável (WAHA ou outra) ou pelo WhatsApp do NetQuasar.

---

## 18. Escala e desempenho (500 a 50.000 CPEs)

### 18.1 Números de referência
* 50.000 CPEs com Inform a cada 15 min ≈ **55 Informs/s** em média.
* Pico real: energia volta num bairro/cidade → milhares de `1 BOOT` em poucos segundos.

### 18.2 Como o ACS aguenta
* `cwmp` responde o `InformResponse` sem tocar no Postgres (só Redis) → sessões curtas.
* Limite de sessões simultâneas por faixa (ex.: 2.000 na faixa 50.000). Acima disso responde **`503` com `Retry-After`** aleatório (30–300 s): a CPE tenta de novo depois, nada cai.
* `worker` grava métricas em lote (`COPY`/insert múltiplo a cada 1 s ou 500 linhas).
* Intervalo recomendado ao provedor: até 10.000 CPEs → 15 min; até 25.000 → 20–30 min; até 50.000 → 30 min.
* Acima de 50.000: desenho permite Postgres em outra VM (`QACS_DATABASE_URL` externo) e mais workers.

### 18.3 Postgres por faixa
`shared_buffers`, `work_mem`, `max_connections` e autovacuum ajustados pelo instalador conforme a faixa (arquivo de configuração no volume). Histórico particionado por dia (§13.1), apagado por `DROP` de partição (sem `DELETE` em massa).

---

## 19. Fase 2: gestão das CPEs

Tudo abaixo estava no roteiro original e **continua planejado**, só não entra na v1.

### 19.1 Presets e ZTP no `0 BOOTSTRAP`
1. Técnico liga a CPE; ela sobe a PON/PPPoE (ou só a PON) e manda `0 BOOTSTRAP`.
2. O ACS identifica o assinante: ERP pelo serial; se não achar, **"Aguardando vínculo"** e o técnico vincula no Modo Campo.
3. Aplica o **preset** do assinante: Residencial, Corporativo, Bridge, IP Público. **Cada preset diz se o ACS injeta PPPoE/VLAN ou se isso vem da OLT** (D28); o ACS sempre aplica Wi-Fi, DNS (Unbound do provedor), credenciais de Connection Request únicas (24 caracteres) e `PeriodicInformInterval` com *jitter* (ex.: 840–960 s).
4. Grava o `config_hash` (SHA-256 dos parâmetros críticos).

### 19.2 Wi-Fi pelo painel
Cards 2,4/5 GHz: SSID, senha (revelar/gerar, validação 8–63 caracteres sem acento antes de ir para a fila), canal, largura, band steering; LAN/DHCP. Envio por WhatsApp com QR Code (§17.4).

### 19.3 Troca de equipamento (RMA)
A identidade do assinante é o **contrato/login PPPoE**, nunca o hardware. Na troca, o ACS desvincula o serial antigo, associa o novo e **herda SSID e senha do Wi-Fi**.

### 19.4 Auto-cura após reset
Reset físico → CPE volta de fábrica (mantendo a URL do ACS) → `0 BOOTSTRAP` → o ACS reconhece o serial, vê `config_hash` diferente e reaplica PPPoE (se o preset mandar), DNS e Wi-Fi em menos de 30 s.

### 19.5 Proteções de fila e anti-brick
* Deduplicação: nova alteração de Wi-Fi substitui a pendente.
* TTL: diagnóstico 120 s; configuração e firmware 24 h.
* Lista negra de escrita: `ManagementServer.URL` e WAN de gerência só com SuperAdmin + confirmação dupla.
* Escrita na árvore crua só para Engenharia/SuperAdmin.

### 19.6 Firmware OTA em lote (D27)
Upload `.bin` com SHA-256, por modelo/OLT, janela noturna (02:00–04:30), **circuit breaker** (pausa se falha > 5 %), servido pelo ACS só para as redes das CPEs (`/firmwares/*`), evento `7 TRANSFER COMPLETE` confirma.

### 19.7 WireGuard / ACS fora da rede
Instalador sobe `wg0` até a borda, roteia `100.64.0.0/10`, e a 7547 escuta no IP do túnel.

---

## 20. Plano de testes e homologação

### 20.1 Testes automáticos (no repositório)
* Parser SOAP com os XMLs reais capturados na bancada (um arquivo por modelo/firmware/evento).
* Digest (MD5, `qop=auth`), sessão por cookie, CPE sem cookie, corpo vazio × `Content-Length: 0`.
* Normalização dos drivers (dBm, µW, temperatura).
* Licença: resposta válida, assinatura errada, nonce errado, projeto errado, 72 h sem contato, bloqueio → API 403 mas `cwmp` responde.
* Retenção: criação e `DROP` de partições.

### 20.2 Bancada (v1)
1. **Ciclo CWMP:** um roteador e uma ONT de cada marca principal da biblioteca (§14.4): `BOOTSTRAP` → `InformResponse` → POST vazio → `GetParameterValues` → gravação do intervalo → `204`.
2. **HTTP + Digest** e **HTTPS TLS 1.2** com uma ONT antiga e uma nova.
3. **Connection Request em CGNAT:** "Sincronizar agora" com a CPE atrás de `100.64.x.x` (meta **< 5 s** até os dados novos na tela).
4. **Ping/Traceroute** em TR-098 e TR-181.
5. **Reiniciar** e ver `M Reboot` + `1 BOOT`.
6. **Vínculo automático** pelo PPPoE; CPE em bridge cai em "Sem vínculo".
7. **Deduplicação e TTL:** CPE desligada, 4 "Sincronizar" + 1 Ping → ao religar, 1 sync; Ping expirado se passou de 2 min.
8. **Licença bloqueada na Central** → painel bloqueia em até 5 min, CPEs continuam sendo atendidas, liberar → volta.

### 20.3 Carga
* **Thundering herd:** simulador de CPEs (ferramenta própria em Go no repositório) disparando **5.000 Informs em 10 s** (faixa 10.000) e **20.000 em 30 s** (faixa 50.000): sem `502/504`, `503 + Retry-After` só acima do limite, fila drenada sem perder dados.
* 30 dias de histórico sintético de 50.000 CPEs: tela de gráficos < 1 s, disco dentro da estimativa (§13.3).

### 20.4 Atualização e rollback
Forçar falha no `/health` durante `update` → volta para a imagem anterior + restaura o banco se a migração já rodou.

### 20.5 Piloto em produção
Servidor no ar → **1 CPE de teste** → um pequeno grupo (ex.: ~50 CPEs) por 7 dias → adoção gradual do resto (§2.5), acompanhando Informs/min, fila, disco, erros e o contador de adoção.

---

## 21. Roadmap de implementação

### v1 — Coleta de métricas
| Etapa | Entregas |
|---|---|
| 1. Base e entrega | Repositório `ServerACS` (produto QuasarACS), `VERSION`, `nq-project.json`, Dockerfile, workflow (imagem ghcr + pacote do instalador), `install.sh`/`uninstall.sh` no padrão da Central, compose, comando `quasaracs`, health, migrations iniciais. Cadastro na tela Projetos e primeira instalação pela Central numa VM de teste |
| 2. Licença | Check-in §12 + métricas, gate 403, tela "Acesso bloqueado", card Sistema |
| 3. Núcleo CWMP | `cwmp` (SOAP, Digest, sessão, Redis), `worker` (stream de Informs, gravação em lote), Connection Request, trava por CPE |
| 4. Drivers e bancada | Driver genérico TR-098/TR-181, biblioteca ampla por família (§14.4), importação/exportação de pacotes, "Sugerir driver", gravação do intervalo de Inform, testes com XMLs reais |
| 5. Métricas e histórico | `cpes`, `cpe_metrics` particionada (30 dias), eventos, hosts, alertas, guarda de disco ✔ |
| 6. Usuários | Assistente de 1.º acesso, login, 2FA, perfis/permissões, auditoria, `reset-password` |
| 7. Telas | Dashboard, Inventário, Detalhes (6 abas), Sem vínculo, Alertas, Drivers, Adoção das CPEs, Configurações, Sistema, Auditoria, Modo Campo ✔ |
| 8. Ações leves | Sincronizar agora, Ping, Traceroute, Reiniciar, ação em massa de sync |
| 9. Backup | Configuração → Central, banco local + B2/S3/R2 ✔ |
| 10. NetQuasar | Endpoint de consulta da CPE, alertas para o NetQuasar, correlação com OLT/PON, nome do assinante (lado do ACS ✔) |
| 11. Homologação | Testes §20, carga; servidor no ar → 1 CPE de teste → adoção gradual do parque (§2.5) |

**Andamento (17/12/2026, v0.1.0, código em `PROJETOS\ServerACS`, commit 36f9e08):**
- Etapas 1, 2, 3, 6 feitas; 5 feita sem alertas e sem guarda de disco; 8 feita sem a ação em massa.
- Etapa 4: drivers genéricos TR-098/TR-181, importação/exportação e gravação do intervalo feitos; **drivers de
  família e "Sugerir driver" ficam para a bancada com CPEs reais** (não foram inventados caminhos de fabricante).
- Etapa 7: telas em versão simples (Painel, CPEs, Detalhes com 5 abas, Adoção, Drivers, Usuários, Auditoria,
  Sistema, Minha conta, Modo Campo). Falta: Sem vínculo como tela própria, Alertas, Configurações completas.
- Etapas 9, 10 e 11: não começadas.

**Andamento (21/12/2026, v0.2.0):**
- Etapa 5 completa: **alertas** (migração `002_alertas.sql`, tabelas `alert_rules` e `alerts`) e **guarda de disco**.
  Regras editáveis: sinal crítico (limite de baixo da Adoção + saturação acima de −8 dBm), degradação de sinal
  (queda ≥ 3 dB comparando a última hora com a mesma hora 24 h antes, a cada 15 min), CPE reiniciando (≥ 3 boots
  em 60 min), queda em massa (≥ 30 CPEs offline na janela → **um** alerta agrupado) e temperatura alta (> 70 °C).
  Cada alerta abre quando a condição aparece e **fecha sozinho** quando some (com folga; sinal e temperatura não
  fecham enquanto a CPE está offline). "Reconhecer" só registra quem viu. Avaliação a cada minuto, um worker por
  vez (trava no banco); alertas fechados apagados depois de 30 dias.
  Guarda de disco: acima de 85 % de uso o worker para de gravar `cpe_metrics` (o estado atual continua), abre o
  alerta `disk_guard` e mostra aviso no topo do painel; abaixo de 80 % volta sozinho.
- Diferenças em relação ao §10.4: **PPPoE instável fica de fora** (com informe a cada 5–15 min não dá para contar
  5 quedas em 1 h; precisa de notificação de mudança de valor — `SetParameterAttributes` —, fica para depois da
  bancada). Janela padrão da queda em massa é **10 min** (não 5): a marcação de offline se espalha pelo intervalo de
  informe das CPEs. Correlação com OLT/PON depende do NetQuasar (etapa 10).
- Etapa 7: telas **Alertas** (abertos/fechados, filtro, reconhecer, regras) e **Sem vínculo** (vincular na linha);
  alertas no Painel e contador no menu.
- Etapa 8 completa: **Sincronizar a lista** em CPEs (mesmo filtro da busca, máx. 500, deduplicado; Connection
  Request em segundo plano, 5 ao mesmo tempo, ~10/s).
- Check-in da Central ganhou `cpes_unlinked`, `alerts_open` e `disk_guard`.
- O binário agora compila também no Windows (leitura de disco separada por sistema), para testar no PC.
- Testado no PC (Docker com PostgreSQL 16 e Redis 7): testes antigos + novos de alertas, guarda de disco, API de
  alertas e sincronização em massa; painel aberto no navegador com 40 CPEs fictícias.
- Testado na nuvem: testes de unidade + CPE simulada de ponta a ponta (Digest, coleta, gravações, recusa
  parcial, reboot, offline) com PostgreSQL 16 e Redis; painel (assistente, login, permissões, CSRF); binário com
  licença obrigatória sem chave → painel bloqueado e porta CWMP respondendo. A imagem Docker e o instalador
  ainda não rodaram numa VM de verdade.
- **Itens 6–9 da lista de pendências (21/12/2026, v0.2.0):**
  - Etapa 7 completa: tela **Configurações** com abas Rede (redes das CPEs editáveis e aplicadas em até 30 s sem
    reiniciar; IPs que podem abrir o painel, com trava contra se trancar; HTTPS só leitura), Retenção (7–90 dias por
    tipo, aplicada na limpeza), Backup e NetQuasar.
  - Etapa 9 completa: backup de configuração cifrado para a Central (contrato §12.4.1 da Central, igual ao do
    QuasarLogs; diário + quando a Central pede; `config_backup` no check-in), baixar/importar arquivo (sem apagar
    nada); banco no S3 por SigV4 próprio, sem biblioteca (envio no `quasaracs backup diario`, 30 dias, opção sem
    histórico de métricas). Testado com Central falsa e com S3 real local (SeaweedFS); assinatura conferida com o
    exemplo oficial da AWS.
  - Etapa 10, lado do ACS: webhook de alertas assinado como o de equipamentos do NetQuasar (com as CPEs da queda em
    massa para cruzar com OLT/PON), consulta assinada da CPE, envio de nomes de assinantes pelo NetQuasar, link
    `/abrir?pppoe=`. Decisão: o ACS **não chama API do NetQuasar**; quem tem OLT/PON e o cadastro é o NetQuasar, que
    cruza e manda os nomes. Falta o lado do NetQuasar (§22).
  - Etapa 11 (parte de carga): simulador `cmd/qacs-sim` e gerador de histórico `cmd/qacs-seedhist`; resultados no
    README §18 (20 mil CPEs em regime a 300 s: p95 65 ms, sem fila; 30 dias × 20 mil CPEs: 8,2 GB, histórico de
    30 dias de uma CPE p95 23 ms). Limite de pedidos simultâneos na porta CWMP com 503 + `Retry-After` 30–300 s
    (§18.2). O teste achou um defeito real, corrigido: mensagens da mesma CPE fora de ordem no worker faziam ~9% das
    CPEs novas perderem as credenciais de Connection Request; agora o worker processa em pistas por CPE.
  - Falta: repetir a carga na VM Linux com 50 mil CPEs (no Windows a fila de conexões do sistema limita o teste).

**Andamento (28/12/2026, v0.3.N):**
- Versão por commit, `/api/health`, atualização pelo painel (com ou sem token), novo visual, favoritas, instalação só
  com o repositório (`instalar.sh`, `atualizar.sh`, `desinstalar.sh`) e `.env.example`.
- Testado num Debian 12 com systemd em container, com o lançador real da Central: instalar, reinstalar, atualizar pela
  Central e pelo painel, volta automática de uma versão defeituosa, desinstalar, restaurar o banco e apagar tudo. O teste
  achou e corrigiu: o instalador escondia as mensagens de erro do Docker.
- Falta: repetir na VM de verdade, pela Central, e adotar a primeira CPE real.

### Fase 2 — Gestão
Presets e ZTP, Wi-Fi pelo painel, troca de aparelho, auto-cura, ERP (HubSoft → IXC), WhatsApp com QR Code, firmware OTA, escrita na árvore (SuperAdmin), WireGuard/VPS.

---

## 22. O que precisa mudar na Central e no NetQuasar

| Onde | Mudança | Por quê | Situação |
|---|---|---|---|
| Central | **D-06:** enviar token de leitura do registro (`NQ_REG_TOKEN`) a projetos com imagem privada | Instalar a imagem privada do QuasarACS (§6.4) | **Feito 17/12** (sem commit): campo *Imagem Docker privada* no projeto (imagem, usuário, token cifrado; sem token usa o token do GitHub do projeto) e `image` no `nq-project.json`; a Central manda `NQ_IMAGE`, `NQ_IMAGE_TAG`, `NQ_REG_HOST/USER/TOKEN` em instalar/atualizar (migration 037) |
| Central | Aceitar e guardar `metrics` do check-in de projetos; cartão no servidor; aviso de faixa de CPEs no plano | D13 | **Feito** o guardar (≤ 8 KB) e o card «Contato dos projetos» no servidor; o aviso de faixa no plano fica para quando a regra de plano for decidida |
| Central | Aceitar `/agent/v1/config-backup` de projetos (hoje é do NetQuasar), separado por projeto | D14 | **Já existe na Central** (conferido no código em 21/12: `config_backups.go` aceita servidor de projeto, espera `quasaracs_configuration`; `config_backup_requested` no check-in). O QuasarACS envia desde 21/12 |
| Central | Campo "CPEs previstas" no cadastro do servidor/projeto → `NQ_TIER` ao instalador | Faixa de tamanho (§5.1) | a fazer; por enquanto o instalador escolhe a faixa pela memória da VM ou por `QACS_TIER` no `.env` |
| Central | (Depois) Plano com limite de CPEs | Venda por faixa; por enquanto liberado (D33) | depois |
| NetQuasar | Tela da ONU/PPPoE: bloco "QuasarACS" (dados da CPE + Abrir no ACS) | §17.2 | a fazer |
| NetQuasar | Receber alertas do ACS e expor status de OLT/PON e nome por login PPPoE | §17.2 | **Lado do ACS feito 21/12** (contrato no README §5.9.1): webhook `acs.alert.opened/closed` assinado como o de equipamentos, com a lista de CPEs da queda em massa (PPPoE, serial, IP) para o NetQuasar cruzar com OLT/PON; consulta `GET …/integrations/netquasar/cpe`; o nome do assinante vem do NetQuasar por `PUT …/subscribers` (o ACS não depende de API do NetQuasar). **No NetQuasar, a fazer:** receber o webhook, enviar os assinantes, mostrar o bloco da CPE e o link `/abrir?pppoe=` |

---

## 23. Pendências e perguntas em aberto

Respondido em 16/12/2026 e já incorporado: cobertura ampla de modelos (§14.4), CPEs começam sem TR-069 e a adoção é gradual (§2.5), o ACS grava o intervalo de Inform (§10.3).

Também respondido: auditoria e hosts por 30 dias (D32), sem limite de CPEs no plano por enquanto (D33), o ACS grava as credenciais de Connection Request (D30).

Ainda em aberto:
1. **Regra de plano por faixa de CPEs** na Central (quantas CPEs em cada plano e o que fazer ao passar) — decidir depois.
2. ~~Apagar os 2 arquivos antigos~~ — apagados em 17/12/2026 (conteúdo incorporado aqui).

Decisões da instalação de cada provedor (domínio, IP da VM, rota para `100.64.0.0/10`, HTTPS desde o início) ficam fora deste roteiro: são preenchidas no assistente de primeiro acesso e no cadastro da Central.
