# portalframe

Proxy de Minecraft **Java** que roteia conexões pelo **endereço digitado pelo jogador**.
Uma única porta pública (25565) atende vários servidores:

```
jogador digita server1.example.com
        │  DNS: CNAME → ipv4.example.com → IP público
        ▼
roteador :25565 ──► portalframe ──► lê o hostname do Handshake
                                    ├─ server1.example.com → 192.168.0.10:25567
                                    └─ server2.example.com → 192.168.0.10:25568
```

Ele lê só o primeiro pacote da conexão (Handshake, que traz o hostname) e, a partir daí,
repassa os bytes sem mexer em nada. Por isso:

- não precisa de plugin nem de mod nos servidores;
- `online-mode` continua funcionando (a autenticação e a criptografia acontecem entre o jogador e o servidor);
- cada servidor pode ter sua própria versão, loader e configuração.

## O que ele faz hoje

- Roteamento por hostname (vários hosts por servidor, aceita os sufixos do Forge `\0FML\0`).
- MOTD e mensagem de kick próprios para endereço desconhecido e para servidor offline.
- Limite por IP: conexões novas por minuto e conexões simultâneas.
- Log de quem entrou e saiu: nick, IP real, servidor, duração e bytes trafegados.
- PROXY protocol v2 opcional por servidor (para o servidor ver o IP real do jogador).
- Recarregar a configuração sem derrubar ninguém (`SIGHUP`).
- **Painel web**: adicionar, editar e remover servidores, aplicar na hora, ver status
  (versão, jogadores, latência, MOTD colorido) e quem está jogando, com botão para desconectar.
- **Login no painel** com vários usuários, 2FA opcional e bloqueio contra força bruta.
- **Ao vivo**: o painel atualiza na hora em que alguém entra ou sai, com a carinha da skin
  de cada jogador.
- **Métricas**: jogadores online, entradas, tráfego, conexões recusadas, latência e
  disponibilidade de cada servidor, em 1 hora, 24 horas e 7 dias.
- **Histórico**: quem entrou, quando, por quanto tempo e de qual IP, e quem foi barrado
  (servidor offline, ban, endereço desconhecido). Últimos 90 dias.
- **Bans** por nick ou por IP (endereço ou faixa, ex.: `203.0.113.0/24`), com motivo e
  duração. Valem na hora e derrubam quem já estiver jogando.

## Painel web

Ligue em `admin.listen` (ex.: `0.0.0.0:8080`) e abra `http://ip-do-proxy:8080`.

- As alterações ficam num rascunho até você clicar em **Aplicar**. Ao aplicar, o
  `config.yaml` é regravado e as rotas novas já valem, sem derrubar quem está jogando.
- O botão **Testar** no editor faz um ping no servidor de destino antes de salvar.
- **Desconectar** fecha a conexão do jogador (ele vê "conexão perdida": depois do
  login a conexão é criptografada e o proxy não consegue mandar mensagem).
- O painel regrava o YAML, então comentários feitos à mão no arquivo se perdem.
- A seção `admin` não é editável pelo painel.
- O painel recebe as atualizações ao vivo por Server-Sent Events (`/api/events`). Atrás de
  um proxy reverso, desligue o buffer para essa rota (o portalframe já manda
  `X-Accel-Buffering: no`, que o nginx respeita).
- As carinhas vêm da API da Mojang, buscadas pelo próprio portalframe (só o nick sai da sua
  rede) e guardadas em cache por 6 horas. Sem internet ou para nicks sem conta, aparece uma
  carinha gerada a partir do nick.
- **Métricas**: uma amostra a cada 10 s, guardada em três resoluções (10 s por 1 hora, 5 min
  por 24 horas, 1 hora por 7 dias). As de 24 horas e 7 dias são salvas em `metrics.json`, na
  pasta do `users.json`, a cada 5 minutos e ao desligar.
- **Bans** valem na hora, sem passar pelo **Aplicar**, e ficam em `bans.json`. Quem tem
  ban de nick vê a mensagem com o motivo (e até quando) ao tentar entrar; IP banido nem
  vê o servidor na lista. O botão **Banir** também aparece na aba Jogadores e no Histórico.
- **Histórico** fica em `history.jsonl` (uma linha por entrada), com os últimos 90 dias e
  no máximo 50 mil entradas. Bans e histórico funcionam mesmo com o painel desligado.
- **Não exponha a porta do painel na internet.** Deixe-a acessível só na sua rede (ou via VPN).

### Login e segurança

- **Primeiro acesso:** sem nenhum usuário, o painel pede um **código de configuração**
  que aparece no log do portalframe (`docker logs portalframe`). Só quem tem acesso
  ao servidor consegue criar a primeira conta. O código muda a cada reinício.
- **Usuários:** cada pessoa tem seu usuário e senha (mínimo de 10 caracteres). As senhas
  são guardadas com bcrypt em `users.json` (permissão 0600), na pasta da configuração.
- **2FA:** na aba **Conta**, dá para ligar a verificação em duas etapas com qualquer app
  autenticador (TOTP). Um código não pode ser usado duas vezes.
- **Força bruta:** depois de 5 erros seguidos (por IP e por usuário), o login fica
  bloqueado por 30 s, e o tempo dobra a cada erro novo (até 15 min).
- **Sessões:** cookie `HttpOnly` e `SameSite=Strict`, que expira depois de 12 h sem uso
  ou 7 dias no total. Na aba **Conta** você vê suas sessões abertas e pode encerrá-las.
  Trocar a senha encerra as outras sessões. Reiniciar o portalframe desloga todo mundo.
- Todo login, erro de senha e mudança de conta fica registrado no log, com o IP.

### Recuperar o acesso

Se esquecer a senha ou perder o celular do 2FA, use o terminal da máquina:

```bash
docker exec -it portalframe /portalframe users list
docker exec -it portalframe /portalframe users passwd <usuário>
docker exec -it portalframe /portalframe users reset-2fa <usuário>
```

Fora do Docker: `portalframe users -config /caminho/config.yaml <comando>`. Os comandos
são `list`, `add`, `passwd`, `reset-2fa` e `remove`. O portalframe em execução percebe a
mudança sozinho.

## DNS (Cloudflare)

1. O DDNS mantém `ipv4.example.com` (registro A) com o IP público.
2. Cada servidor é um **CNAME** → `ipv4.example.com`, com a **nuvem cinza (DNS only)**.
3. No roteador, encaminhe só a **25565/TCP** para a máquina do portalframe.

## Configuração

Copie [config.example.yaml](config.example.yaml) para `config.yaml` e ajuste as rotas.
Para validar sem subir o proxy:

```bash
portalframe -config config.yaml -check
```

## Rodando

### Docker

```bash
mkdir data && cp config.example.yaml data/config.yaml
sudo chown -R 65534:65534 data   # o container roda como usuário sem privilégios e grava aqui
docker compose up -d --build
docker logs portalframe | grep codigo   # código para criar o primeiro usuário do painel
```

O [compose.yaml](compose.yaml) usa `network_mode: host`, para o proxy enxergar o IP real dos jogadores.
A pasta `data/` é montada com escrita porque o painel grava nela o `config.yaml`, o `users.json`, o `metrics.json`, o `bans.json` e o `history.jsonl`.
Recarregar a config editada à mão: `docker kill -s HUP portalframe`.

### Binário num LXC (sem Docker)

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o portalframe ./cmd/portalframe
```

Copie o binário para o LXC e use a unit em [deploy/portalframe.service](deploy/portalframe.service)
(os passos de instalação estão no topo do arquivo). A config e os usuários ficam em `/var/lib/portalframe/`.
Recarregar a config editada à mão: `systemctl reload portalframe`.

## Desenvolvimento

```bash
go test ./...
go run ./cmd/portalframe -config config.example.yaml
```

## Próximos passos

1. Integração com o Crafty Controller: importar servidores, ligar ao entrar, desligar quando vazio.
2. Endpoint Prometheus.
