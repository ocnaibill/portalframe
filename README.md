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
cp config.example.yaml config.yaml
docker compose up -d --build
```

O [compose.yaml](compose.yaml) usa `network_mode: host`, para o proxy enxergar o IP real dos jogadores.
Recarregar a config: `docker kill -s HUP portalframe`.

### Binário num LXC (sem Docker)

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o portalframe ./cmd/portalframe
```

Copie o binário para o LXC e use a unit em [deploy/portalframe.service](deploy/portalframe.service).
Recarregar a config: `systemctl reload portalframe`.

## Desenvolvimento

```bash
go test ./...
go run ./cmd/portalframe -config config.example.yaml
```

## Próximos passos

1. Painel web: editar rotas e aplicar na hora, ver jogadores conectados por servidor.
2. Integração com o Crafty Controller: importar servidores, ligar ao entrar, desligar quando vazio.
3. Métricas Prometheus, histórico de sessões, ban por IP e por nick.
