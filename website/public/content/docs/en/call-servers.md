# Voice / Video call server setup

How to deploy the **TURN** (voice relay) and **SFU** (video forwarding) servers, and which ports must be opened. The main server only issues TURN credentials and SFU room tokens; media never passes through it.

> After deployment, fill in the addresses under **Admin → System settings → Voice / Video call configuration** and **open the ports on the call servers**, otherwise clients cannot relay/connect.

## 1. Ports at a glance

| Purpose | Protocol | Port | Notes |
|---|---|---|---|
| TURN / STUN | TCP + UDP | `3478` | Voice relay (coturn listening port) |
| TURN relay | UDP | `49152:49200` | Relay port range (`min-port` / `max-port`) |
| TURN over TLS (optional) | TCP | `5349` | Enable when a TLS certificate is available |
| SFU signalling | TCP | `8080` | Video SFU WebSocket port (example, configurable) |
| SFU ICE media | UDP | `50200-50300` | SFU ICE candidate port range (must match the startup flag) |
| Voice gateway | TCP | `8099` | Issues short-lived TURN credentials (can be internal / behind a reverse proxy) |
| HTTPS reverse proxy (optional) | TCP | `443` | Proxy `voice.example.com` → 8099, `video.example.com` → 8080 |

> With DNS / reverse proxy you can configure `https://voice.example.com` and `wss://video.example.com/websocket` in the admin panel.

## 2. Deploying TURN (coturn, voice calls)

```bash
apt-get update && apt-get install -y coturn
systemctl enable --now coturn
```

`/etc/turnserver.conf`:

```ini
listening-port=3478
min-port=49152
max-port=49200
external-ip=<your public IP>
listed-ip=<your public IP>
fingerprint
lt-cred-mech
realm=<your domain or public IP>
use-auth-secret
static-auth-secret=<same secret as the gateway TURN_SECRET>
no-cli
no-tlsv1
no-tlsv1_1
log-file=/var/log/turnserver.log
simple-log
```

- `static-auth-secret` must equal the gateway's `TURN_SECRET`; `use-auth-secret` issues per-user credentials dynamically (no per-user accounts needed).
- Username format `<expiry>:<username>`, credential `base64(HMAC-SHA1(TURN_SECRET, username))`.

Open the ports:

```bash
ufw allow 3478/tcp
ufw allow 3478/udp
ufw allow 49152:49200/udp
systemctl status coturn
ss -lntup | grep 3478
```

## 3. Voice credential gateway (voice-gw, optional)

Skip if you configure static TURN credentials in the admin panel (TURN URL / user / pass). Recommended: issue short-lived credentials per logged-in user.

- Listens on `8099`, exposes `GET /health` and `POST /issue`.
- `POST /issue` requires `X-Voice-Sign` (`HMAC-SHA256(API_SECRET, body)` hex) and returns `username` / `credential` / `expiresAt` / `urls` / `stunUrls`.
- Admin "voice gateway URL" = `https://voice.example.com` (or `http://IP:8099`), "shared secret" = `API_SECRET`.
- Open `8099/tcp` (or `443/tcp` when proxied).

## 4. Deploying SFU (Pion sfu-ws, video calls)

The SFU listens on `:8080` and speaks WebSocket:

1. Client connects to `wss://video.example.com/websocket?token=<room token>`;
2. The server verifies the token (HMAC signature + expiry) and rejects invalid ones with `401`;
3. Connections are isolated by `room`;
4. The SFU offers, the client answers, ICE candidates are exchanged both ways.

ICE ports must be fixed and opened: `SetEphemeralUDPPortRange(50200, 50300)`, and `SetNAT1To1IPs([]string{publicIP}, ICECandidateTypeHost)` so candidates advertise the public address. Include `stun:<your public IP>:3478` in ICEServers.

```bash
ufw allow 8080/tcp
ufw allow 50200:50300/udp
```

> When reverse-proxying WebSocket with Nginx, set `proxy_http_version 1.1`, `Upgrade` / `Connection "upgrade"` headers and a long `proxy_read_timeout` (≥ 300s). Only signalling is proxied; media still uses the UDP port range.

The SFU server and the main server must share the signing secret (`JWT_SECRET` on the main server). The main server issues the short-lived `call.sfu` token and the client appends it as `?token=`.

Admin: "video SFU URL" = `wss://video.example.com/websocket`; "STUN servers" = `stun:<your public IP>:3478`; enable "force relay" only when needed.

## 5. Firewall and troubleshooting

Open **all** ports in the OS firewall (ufw / firewalld / cloud security group).

```bash
ufw allow 3478/tcp && ufw allow 3478/udp
ufw allow 49152:49200/udp
ufw allow 50200:50300/udp
ufw allow 8080/tcp
ufw allow 8099/tcp
ufw reload
```

```bash
firewall-cmd --permanent --add-port=3478/tcp --add-port=3478/udp
firewall-cmd --permanent --add-port=49152:49200/udp
firewall-cmd --permanent --add-port=50200-50300/udp
firewall-cmd --permanent --add-port=8080/tcp --add-port=8099/tcp
firewall-cmd --reload
```

| Symptom | Check |
|---|---|
| Voice call stuck on "connecting" | 3478 TCP/UDP and 49152:49200/udp open; `static-auth-secret` equals gateway `TURN_SECRET`; coturn active |
| Video call fails right after start | SFU `50200-50300/udp` open and matches the startup flag; `wss://` proxy WebSocket headers |
| Voice gateway rejects | `X-Voice-Sign` matches `API_SECRET` |
| Cannot connect from mobile / outside LAN | `external-ip` and `SetNAT1To1IPs` use the public IP |
