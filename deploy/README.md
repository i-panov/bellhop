# Деплой Bellhop на Raspberry Pi

Bellhop — один Go-бинарник под systemd; TLS и доступ снаружи делает Caddy.
В этой папке:

| Файл | Что это |
|---|---|
| `bellhop.service` | unit systemd (`/etc/systemd/system/bellhop.service`) |
| `config.yaml.example` | пример YAML-конфига (`/etc/bellhop/config.yaml`, 0600) |
| `Caddyfile` | сайт с TLS, HSTS и SSE-проксированием |
| `install.sh` | установка/обновление/удаление |

## Требования

- Raspberry Pi OS (Bookworm, 64-bit), root/sudo.
- Go 1.27+ только для сборки; на самом Pi хватает готового бинарника.
- Caddy 2.x, Docker — по желанию (без него раздел Docker просто пустой).

## Сборка

На Pi:

```bash
make build            # bin/bellhop, arm64
sudo ./deploy/install.sh
```

Кросс-сборка на x86-машине:

```bash
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -o bin/bellhop ./cmd/bellhop
```

Без cgo бинарник статический — зависит только от libc-независимых вещей,
поэтому переносится на Pi как есть.

## Установка

```bash
sudo ./deploy/install.sh            # бинарник ./bin/bellhop
sudo ./deploy/install.sh /path/to/bellhop
```

Скрипт ставит `/usr/local/bin/bellhop` (0755), создаёт `/etc/bellhop` (0755) и
`/var/lib/bellhop` (0700), копирует `config.yaml.example` в
`/etc/bellhop/config.yaml` (0600, только если файла ещё нет), ставит unit и
делает `systemctl daemon-reload`. Первый запуск сервис не включает специально:
сначала нужно вписать домен.

```bash
sudo nano /etc/bellhop/config.yaml   # public_url и scripts_dir
sudo systemctl enable --now bellhop
sudo systemctl status bellhop --no-pager
```

Пейринг (QR содержит одноразовый токен в URL-фрагменте, поэтому не попадает
в логи прокси):

```bash
sudo bellhop pair
```

## Caddy

```bash
sudo apt install caddy
sudo cp deploy/Caddyfile /etc/caddy/Caddyfile
sudo nano /etc/caddy/Caddyfile       # заменить bellhop.example.com
sudo caddy validate --config /etc/caddy/Caddyfile
sudo systemctl reload caddy
```

Caddy сам получит сертификат Let's Encrypt, если домен уже указывает на этот
хост и снаружи открыт порт 80/tcp (HTTP-01). Панель при этом слушает только
`127.0.0.1:8080` — порт 8080 наружу не публикуйте ни на роутере, ни в
`docker run -p`, ни в firewall.

`flush_interval -1` в Caddyfile обязателен: без него Caddy буферизует SSE и
живые логи/метрики «залипают».

## DNS и порт-форвардинг

1. A-запись `bellhop.example.com` → публичный IP (или AAAA для IPv6).
2. На роутере: 80/tcp (ACME) и 443/tcp → Pi. Порт 8080 — нет.
3. Если Pi за двойным NAT/CGNAT — нужен туннель (Cloudflare Tunnel и т. п.);
   HSTS и WebAuthn требуют настоящего HTTPS-домена.

## Проверка

```bash
systemctl status bellhop --no-pager
journalctl -u bellhop -f
curl -fsS https://bellhop.example.com/api/health
ss -ltnp | grep 8080          # только 127.0.0.1:8080
```

## Обновление

```bash
make build
sudo ./deploy/install.sh       # заменит бинарник и перезапустит сервис
```

Если сервис был активен, `install.sh` перезапустит его сам; иначе:

```bash
sudo install -Dm755 bin/bellhop /usr/local/bin/bellhop
sudo systemctl restart bellhop
```

`--no-restart` заменяет бинарник и unit, но не перезапускает активный сервис —
это нужно для self-deploy из самой панели, где рестарт планируется отдельно
после успешного завершения скрипта.

`/etc/bellhop/config.yaml` и `/var/lib/bellhop` при обновлении не трогаются.

## Удаление

```bash
sudo ./deploy/install.sh --uninstall           # unit и бинарник, конфиг и данные целы
sudo ./deploy/install.sh --uninstall --purge   # плюс /etc/bellhop и /var/lib/bellhop
```

## Безопасность

- **Сервис работает от root.** Он управляет хостом: docker.sock, запуск
  скриптов, apt/systemctl. Поэтому в unit нет `ProtectSystem` и
  `NoNewPrivileges` — они запретили бы ровно эти действия. Периметр держится
  на сети, а не на sandbox: loopback-порт + Caddy + HSTS.
- **Доступ только по QR-пейрингу.** Токен одноразовый и живёт
  `auth.pair_ttl` (10m по умолчанию); не показывайте QR на стриме/скриншоте.
- **HTTPS обязателен.** `public_url` принимается только со схемой
  https, WebAuthn/passkeys вне secure context не работают. Не отключайте HSTS.
- `/var/lib/bellhop` — 0700: там SQLite с сессиями и токенами, плюс логи
  запусков; бэкап делайте от root.
- **Управление процессами выключено по умолчанию.** `processes.killable`
  перечисляет имена или точные пути executable, которым разрешены
  SIGTERM/SIGKILL; у остальных кнопок нет, и API их отклоняет. PID 1 и потоки
  ядра запрещены всегда. Не добавляйте sshd, caddy и сетевые демоны.
- После установки Caddy проверьте, что панель недоступна по
  `http://IP:8080` снаружи.
